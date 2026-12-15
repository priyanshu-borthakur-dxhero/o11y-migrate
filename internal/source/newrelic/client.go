// Package newrelic reads a New Relic account through NerdGraph (GraphQL).
// It is strictly read-only: the client refuses any document that is not a
// query (see CheckReadOnly), and the API key is held in a masked secrets.Secret
// that is only revealed when the request header is set.
package newrelic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"o11y-migrate/internal/secrets"
)

const (
	EndpointUS = "https://api.newrelic.com/graphql"
	EndpointEU = "https://api.eu.newrelic.com/graphql"

	maxResponseBytes = 128 << 20
	maxRetryAfter    = 5 * time.Minute
)

// Client posts GraphQL requests to NerdGraph.
type Client struct {
	BaseURL string       // injectable for tests
	HTTP    *http.Client // injectable for tests; nil means a client with a 60s timeout
	Key     secrets.Secret
	Region  string // "US" or "EU", recorded in the inventory

	// MaxRetries is the number of retries after the first attempt for 429, 5xx
	// and transport errors. Zero means no retries; New sets 5.
	MaxRetries int
	// Backoff returns the wait before retry number attempt (0-based) when the
	// server gave no Retry-After. Nil means exponential 500ms..30s with jitter.
	Backoff func(attempt int) time.Duration
	// Sleep waits for d or until ctx ends. Nil means a real timer. Tests inject
	// a recorder here.
	Sleep func(ctx context.Context, d time.Duration) error
	// Now is the clock used for CapturedAt. Nil means time.Now.
	Now func() time.Time
	// Logf receives non-fatal warnings. It never receives the API key. Nil
	// discards them.
	Logf func(format string, args ...any)
}

// New returns a Client for region ("US" or "EU", case-insensitive).
func New(region string, key secrets.Secret) (*Client, error) {
	var base string
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "", "US":
		base, region = EndpointUS, "US"
	case "EU":
		base, region = EndpointEU, "EU"
	default:
		return nil, fmt.Errorf("newrelic: unknown region %q (want US or EU)", region)
	}
	if key.IsEmpty() {
		return nil, errors.New("newrelic: empty API key")
	}
	return &Client{BaseURL: base, Key: key, Region: strings.ToUpper(region), MaxRetries: 5}, nil
}

// Response is one NerdGraph reply.
type Response struct {
	Raw  []byte          // the complete response body, exactly as received
	Data json.RawMessage // the "data" member
}

// Decode unmarshals Data into out.
func (r *Response) Decode(out any) error {
	if err := json.Unmarshal(r.Data, out); err != nil {
		return fmt.Errorf("newrelic: decode response: %w", err)
	}
	return nil
}

// GraphQLError is returned when the reply carries an "errors" member.
type GraphQLError struct {
	Messages []string
	Codes    []string // extensions.errorCode where present
}

func (e *GraphQLError) Error() string {
	return "newrelic: graphql errors: " + strings.Join(e.Messages, "; ")
}

// HTTPError is returned for a non-retryable (or retries-exhausted) HTTP status.
type HTTPError struct {
	Status int
	Body   string // truncated
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("newrelic: HTTP %d: %s", e.Status, e.Body)
}

type gqlRequest struct {
	Query     string         `json:"query"`
	Variables map[string]any `json:"variables,omitempty"`
}

type gqlResponse struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message    string `json:"message"`
		Extensions struct {
			ErrorCode string `json:"errorCode"`
		} `json:"extensions"`
	} `json:"errors"`
}

// Query sends one read-only GraphQL document. It returns the raw body even
// when the error is a *GraphQLError (the Response is nil only for transport or
// HTTP errors), so callers can still snapshot what the API said.
func (c *Client) Query(ctx context.Context, query string, vars map[string]any) (*Response, error) {
	if err := CheckReadOnly(query); err != nil {
		return nil, err
	}
	body, err := json.Marshal(gqlRequest{Query: query, Variables: vars})
	if err != nil {
		return nil, fmt.Errorf("newrelic: encode request: %w", err)
	}
	raw, err := c.post(ctx, body)
	if err != nil {
		return nil, err
	}
	var g gqlResponse
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil, fmt.Errorf("newrelic: response is not JSON: %w", err)
	}
	resp := &Response{Raw: raw, Data: g.Data}
	if len(g.Errors) > 0 {
		ge := &GraphQLError{}
		for _, e := range g.Errors {
			ge.Messages = append(ge.Messages, e.Message)
			if e.Extensions.ErrorCode != "" {
				ge.Codes = append(ge.Codes, e.Extensions.ErrorCode)
			}
		}
		return resp, ge
	}
	if len(g.Data) == 0 || string(g.Data) == "null" {
		return resp, errors.New("newrelic: response has no data")
	}
	return resp, nil
}

func (c *Client) post(ctx context.Context, body []byte) ([]byte, error) {
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	var lastErr error
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("newrelic: build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "o11y-migrate")
		req.Header.Set("API-Key", c.Key.Reveal())

		var wait time.Duration
		resp, err := hc.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			lastErr = fmt.Errorf("newrelic: request failed: %w", err)
		} else {
			b, rerr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
			resp.Body.Close()
			switch {
			case rerr != nil:
				lastErr = fmt.Errorf("newrelic: read response: %w", rerr)
			case resp.StatusCode >= 200 && resp.StatusCode < 300:
				return b, nil
			case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
				lastErr = &HTTPError{Status: resp.StatusCode, Body: truncate(string(b), 300)}
				wait = parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			default:
				return nil, &HTTPError{Status: resp.StatusCode, Body: truncate(string(b), 300)}
			}
		}
		if attempt >= c.MaxRetries {
			return nil, fmt.Errorf("%w (gave up after %d attempts)", lastErr, attempt+1)
		}
		if wait <= 0 {
			wait = c.backoff(attempt)
		}
		if err := c.sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

func (c *Client) backoff(attempt int) time.Duration {
	if c.Backoff != nil {
		return c.Backoff(attempt)
	}
	d := 500 * time.Millisecond << min(attempt, 6)
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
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

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

// parseRetryAfter understands delta-seconds and HTTP-date. Zero means absent.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	var d time.Duration
	if secs, err := strconv.Atoi(v); err == nil {
		d = time.Duration(secs) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = t.Sub(now)
	}
	if d < 0 {
		d = 0
	}
	if d > maxRetryAfter {
		d = maxRetryAfter
	}
	return d
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
