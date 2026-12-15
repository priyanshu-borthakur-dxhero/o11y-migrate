// Package datadog is a small HTTP client for the Datadog API calls validate
// needs: monitor validation and metric / scalar queries.
//
// It retries 429 and 5xx with backoff (honouring Retry-After), enforces a
// request budget so a bug cannot hammer the API, never follows redirects (a
// redirect would carry the API keys to another host) and never prints a key.
package datadog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"o11y-migrate/internal/secrets"
)

const (
	maxResponseBytes = 32 << 20
	maxRetryAfter    = 2 * time.Minute
)

// ErrBudget is returned when the request budget is used up.
var ErrBudget = errors.New("datadog: request budget exhausted")

// HTTPError is a non-2xx answer. Body is truncated and never contains a key.
type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("datadog: HTTP %d: %s", e.Status, e.Body) }

// Client talks to one Datadog site.
type Client struct {
	BaseURL string // for example https://api.datadoghq.com; injectable for tests
	APIKey  secrets.Secret
	AppKey  secrets.Secret
	HTTP    *http.Client // nil means a 60s-timeout client

	// MaxRetries is the number of retries after the first attempt (429, 5xx and
	// transport errors). Zero means none; New sets 4.
	MaxRetries int
	// Budget is the most requests (first attempts and retries) this client will
	// send; zero means unlimited. New sets 500.
	Budget int
	// Backoff returns the wait before retry number attempt (0-based) when the
	// server gave no Retry-After. Nil means exponential 500ms..20s with jitter.
	Backoff func(attempt int) time.Duration
	// Sleep waits for d or until ctx ends. Nil means a real timer.
	Sleep func(ctx context.Context, d time.Duration) error

	used int
}

// New returns a Client for a site such as "datadoghq.com" or "datadoghq.eu".
func New(site string, apiKey, appKey secrets.Secret) (*Client, error) {
	site = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(site, "https://"), "api."))
	site = strings.Trim(site, "/")
	if site == "" {
		site = "datadoghq.com"
	}
	if strings.ContainsAny(site, "/ :@?#") {
		return nil, fmt.Errorf("datadog: bad site %q (want for example datadoghq.com)", site)
	}
	if apiKey.IsEmpty() || appKey.IsEmpty() {
		return nil, errors.New("datadog: DD_API_KEY and DD_APP_KEY are both required")
	}
	return &Client{BaseURL: "https://api." + site, APIKey: apiKey, AppKey: appKey, MaxRetries: 4, Budget: 500}, nil
}

// Used is the number of requests sent so far.
func (c *Client) Used() int { return c.used }

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		hc := *c.HTTP
		hc.CheckRedirect = noRedirect
		return &hc
	}
	return &http.Client{Timeout: 60 * time.Second, CheckRedirect: noRedirect}
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// do sends one request with retries and returns the body of a 2xx answer.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body []byte) ([]byte, error) {
	u := c.BaseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var lastErr error
	for attempt := 0; attempt <= c.MaxRetries; attempt++ {
		if c.Budget > 0 && c.used >= c.Budget {
			return nil, ErrBudget
		}
		c.used++
		req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("DD-API-KEY", c.APIKey.Reveal())
		req.Header.Set("DD-APPLICATION-KEY", c.AppKey.Reveal())
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.httpClient().Do(req)
		var wait time.Duration
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = fmt.Errorf("datadog: %s %s: %w", method, path, scrub(err, c))
			wait = c.backoff(attempt)
		default:
			raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
			resp.Body.Close()
			if rerr != nil {
				lastErr = fmt.Errorf("datadog: read response: %w", rerr)
				wait = c.backoff(attempt)
				break
			}
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return raw, nil
			}
			he := &HTTPError{Status: resp.StatusCode, Body: truncate(string(raw), 400)}
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
				lastErr = he
				wait = c.backoff(attempt)
				if ra := parseRetryAfter(resp.Header.Get("Retry-After")); ra > 0 {
					wait = ra
				} else if reset, err := strconv.Atoi(resp.Header.Get("X-RateLimit-Reset")); err == nil && reset > 0 {
					wait = time.Duration(reset) * time.Second
				}
				break
			}
			return nil, he // 3xx (not followed), 4xx: retrying will not help
		}
		if attempt == c.MaxRetries {
			break
		}
		if wait > maxRetryAfter {
			wait = maxRetryAfter
		}
		if err := c.sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func scrub(err error, c *Client) error {
	msg := err.Error()
	for _, s := range []string{c.APIKey.Reveal(), c.AppKey.Reveal()} {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	return errors.New(msg)
}

func (c *Client) backoff(attempt int) time.Duration {
	if c.Backoff != nil {
		return c.Backoff(attempt)
	}
	d := 500 * time.Millisecond << uint(attempt)
	if d > 20*time.Second {
		d = 20 * time.Second
	}
	return d/2 + time.Duration(rand.Int63n(int64(d/2)+1))
}

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func parseRetryAfter(v string) time.Duration {
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 0
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// ValidateMonitor sends a monitor definition to POST /api/v1/monitor/validate.
// A nil error means Datadog accepts the definition.
func (c *Client) ValidateMonitor(ctx context.Context, monitorJSON []byte) error {
	_, err := c.do(ctx, http.MethodPost, "/api/v1/monitor/validate", nil, monitorJSON)
	return err
}

// Series is one metric time series with its non-null points.
type Series struct {
	Expression string
	Scope      string
	Points     []float64
}

// QueryTimeseries runs a v1 metric query (GET /api/v1/query) between from and to.
func (c *Client) QueryTimeseries(ctx context.Context, from, to time.Time, query string) ([]Series, error) {
	q := url.Values{}
	q.Set("from", strconv.FormatInt(from.Unix(), 10))
	q.Set("to", strconv.FormatInt(to.Unix(), 10))
	q.Set("query", query)
	raw, err := c.do(ctx, http.MethodGet, "/api/v1/query", q, nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Series []struct {
			Expression string       `json:"expression"`
			Scope      string       `json:"scope"`
			Pointlist  [][]*float64 `json:"pointlist"`
		} `json:"series"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("datadog: query response: %w", err)
	}
	if out.Error != "" {
		return nil, fmt.Errorf("datadog: query: %s", truncate(out.Error, 300))
	}
	var res []Series
	for _, s := range out.Series {
		ser := Series{Expression: s.Expression, Scope: s.Scope}
		for _, p := range s.Pointlist {
			if len(p) == 2 && p[1] != nil {
				ser.Points = append(ser.Points, *p[1])
			}
		}
		res = append(res, ser)
	}
	return res, nil
}

// ScalarColumn is one column of a scalar query: group labels or numbers.
type ScalarColumn struct {
	Name   string
	Type   string // "group" or "number"
	Values []any
}

// Scalar is the answer of POST /api/v2/query/scalar.
type Scalar struct{ Columns []ScalarColumn }

// Numbers returns every number in the number columns, row by row.
func (s *Scalar) Numbers() []float64 {
	var out []float64
	for _, col := range s.Columns {
		if col.Type != "number" {
			continue
		}
		for _, v := range col.Values {
			if f, ok := v.(float64); ok {
				out = append(out, f)
			}
		}
	}
	return out
}

// QueryScalar runs the queries and formulas of a widget through
// POST /api/v2/query/scalar (metrics, logs, spans, rum and events sources).
func (c *Client) QueryScalar(ctx context.Context, from, to time.Time, queries, formulas []any) (*Scalar, error) {
	body, err := json.Marshal(map[string]any{"data": map[string]any{
		"type": "scalar_request",
		"attributes": map[string]any{
			"from": from.UnixMilli(), "to": to.UnixMilli(),
			"queries": queries, "formulas": formulas,
		},
	}})
	if err != nil {
		return nil, err
	}
	raw, err := c.do(ctx, http.MethodPost, "/api/v2/query/scalar", nil, body)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data struct {
			Attributes struct {
				Columns []struct {
					Name   string `json:"name"`
					Type   string `json:"type"`
					Values []any  `json:"values"`
				} `json:"columns"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("datadog: scalar response: %w", err)
	}
	sc := &Scalar{}
	for _, c := range out.Data.Attributes.Columns {
		sc.Columns = append(sc.Columns, ScalarColumn{Name: c.Name, Type: c.Type, Values: c.Values})
	}
	return sc, nil
}
