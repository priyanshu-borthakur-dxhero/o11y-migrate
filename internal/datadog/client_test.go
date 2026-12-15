package datadog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"o11y-migrate/internal/secrets"
)

const testAPIKey, testAppKey = "api-key-SECRET-1", "app-key-SECRET-2"

func newTest(t *testing.T, h http.HandlerFunc) (*Client, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	var sleeps []time.Duration
	c := &Client{
		BaseURL: srv.URL, APIKey: secrets.New(testAPIKey), AppKey: secrets.New(testAppKey),
		MaxRetries: 3, Budget: 50,
		Backoff: func(int) time.Duration { return 10 * time.Millisecond },
		Sleep:   func(_ context.Context, d time.Duration) error { sleeps = append(sleeps, d); return nil },
	}
	return c, &sleeps
}

func TestNewRejectsBadSiteAndMissingKeys(t *testing.T) {
	k := secrets.New("x")
	if _, err := New("evil.com/path", k, k); err == nil {
		t.Fatal("site with a path must be rejected")
	}
	if _, err := New("datadoghq.com", secrets.Secret{}, k); err == nil {
		t.Fatal("missing api key must be rejected")
	}
	c, err := New("https://api.datadoghq.eu/", k, k)
	if err != nil || c.BaseURL != "https://api.datadoghq.eu" {
		t.Fatalf("site normalisation: %v %v", c, err)
	}
}

func TestSendsKeysAndParsesSeries(t *testing.T) {
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("DD-API-KEY") != testAPIKey || r.Header.Get("DD-APPLICATION-KEY") != testAppKey {
			t.Errorf("keys not sent: %v", r.Header)
		}
		if r.URL.Path != "/api/v1/query" || r.URL.Query().Get("query") != "avg:x{*}" {
			t.Errorf("bad request: %s", r.URL)
		}
		w.Write([]byte(`{"status":"ok","series":[{"expression":"avg:x{*}","scope":"*","pointlist":[[1,2.5],[2,null],[3,3.5]]}]}`))
	})
	s, err := c.QueryTimeseries(context.Background(), time.Unix(0, 0), time.Unix(60, 0), "avg:x{*}")
	if err != nil || len(s) != 1 || len(s[0].Points) != 2 || s[0].Points[0] != 2.5 {
		t.Fatalf("series = %+v err=%v", s, err)
	}
}

func TestRetriesOn429WithRetryAfterThenSucceeds(t *testing.T) {
	var n int32
	c, sleeps := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) < 3 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{}`))
	})
	if err := c.ValidateMonitor(context.Background(), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if n != 3 || len(*sleeps) != 2 || (*sleeps)[0] != 7*time.Second {
		t.Fatalf("calls=%d sleeps=%v", n, *sleeps)
	}
}

func TestDoesNotRetryClientErrors(t *testing.T) {
	var n int32
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"errors":["The value provided for parameter 'query' is invalid"]}`))
	})
	err := c.ValidateMonitor(context.Background(), []byte(`{}`))
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 400 || !strings.Contains(he.Body, "invalid") {
		t.Fatalf("err = %v", err)
	}
	if n != 1 {
		t.Fatalf("a 400 must not be retried, calls=%d", n)
	}
}

func TestGivesUpAfterMaxRetries(t *testing.T) {
	var n int32
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&n, 1); w.WriteHeader(502) })
	if err := c.ValidateMonitor(context.Background(), nil); err == nil {
		t.Fatal("want error")
	}
	if n != 4 { // first attempt + 3 retries
		t.Fatalf("calls = %d", n)
	}
}

func TestBudgetStopsRequests(t *testing.T) {
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	c.Budget = 2
	for i := 0; i < 2; i++ {
		if err := c.ValidateMonitor(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.ValidateMonitor(context.Background(), nil); !errors.Is(err, ErrBudget) {
		t.Fatalf("err = %v, want ErrBudget", err)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var hitOther int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hitOther, 1) }))
	defer other.Close()
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	err := c.ValidateMonitor(context.Background(), nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusFound {
		t.Fatalf("err = %v, want HTTP 302 error", err)
	}
	if hitOther != 0 {
		t.Fatal("the redirect target was contacted; the keys would have leaked")
	}
}

func TestKeysNeverAppearInErrors(t *testing.T) {
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	c.BaseURL = "http://127.0.0.1:1" // refused connection
	c.MaxRetries = 0
	err := c.ValidateMonitor(context.Background(), nil)
	if err == nil || strings.Contains(err.Error(), testAPIKey) || strings.Contains(err.Error(), testAppKey) {
		t.Fatalf("error leaks a key or is nil: %v", err)
	}
}

func TestScalarParsesColumns(t *testing.T) {
	c, _ := newTest(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/query/scalar" || r.Method != http.MethodPost {
			t.Errorf("bad request %s %s", r.Method, r.URL)
		}
		w.Write([]byte(`{"data":{"attributes":{"columns":[{"name":"service","type":"group","values":[["a"],["b"]]},{"name":"query1","type":"number","values":[3,4.5]}]}}}`))
	})
	s, err := c.QueryScalar(context.Background(), time.Unix(0, 0), time.Unix(60, 0), []any{map[string]any{"name": "query1"}}, []any{map[string]any{"formula": "query1"}})
	if err != nil {
		t.Fatal(err)
	}
	if n := s.Numbers(); len(n) != 2 || n[1] != 4.5 {
		t.Fatalf("numbers = %v", n)
	}
}
