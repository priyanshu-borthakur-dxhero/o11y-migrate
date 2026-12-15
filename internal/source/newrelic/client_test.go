package newrelic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"o11y-migrate/internal/secrets"
)

const testKey = "NRAK-TESTKEY-DO-NOT-LEAK"

type sleepRec struct{ got []time.Duration }

func (s *sleepRec) Sleep(_ context.Context, d time.Duration) error {
	s.got = append(s.got, d)
	return nil
}

func testClient(url string, rec *sleepRec) *Client {
	return &Client{
		BaseURL: url, Key: secrets.New(testKey), Region: "US", MaxRetries: 3,
		Backoff: func(a int) time.Duration { return time.Duration(a+1) * 10 * time.Millisecond },
		Sleep:   rec.Sleep,
	}
}

func TestNewRegions(t *testing.T) {
	c, err := New("eu", secrets.New("k"))
	if err != nil || c.BaseURL != EndpointEU || c.Region != "EU" {
		t.Fatalf("%v %+v", err, c)
	}
	c, err = New("US", secrets.New("k"))
	if err != nil || c.BaseURL != EndpointUS {
		t.Fatalf("%v %+v", err, c)
	}
	if _, err := New("APAC", secrets.New("k")); err == nil {
		t.Fatal("expected region error")
	}
	if _, err := New("US", secrets.New("")); err == nil {
		t.Fatal("expected empty key error")
	}
}

func TestRequestShape(t *testing.T) {
	var gotKey, gotCT, gotMethod string
	var gotBody gqlRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotCT, gotMethod = r.Header.Get("API-Key"), r.Header.Get("Content-Type"), r.Method
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		fmt.Fprint(w, `{"data":{"ok":true}}`)
	}))
	defer srv.Close()
	resp, err := testClient(srv.URL, &sleepRec{}).Query(context.Background(), `query Q($a: Int) { actor { id } }`, map[string]any{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	if gotMethod != "POST" || gotKey != testKey || gotCT != "application/json" {
		t.Fatalf("method=%s key=%q ct=%s", gotMethod, gotKey, gotCT)
	}
	if !strings.Contains(gotBody.Query, "actor") || gotBody.Variables["a"] != float64(1) {
		t.Fatalf("body: %+v", gotBody)
	}
	if string(resp.Data) != `{"ok":true}` || string(resp.Raw) != `{"data":{"ok":true}}` {
		t.Fatalf("resp: %s / %s", resp.Data, resp.Raw)
	}
}

func Test429ThenSuccessHonorsRetryAfter(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch atomic.AddInt32(&n, 1) {
		case 1:
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusBadGateway) // no Retry-After: uses Backoff(1)
		default:
			fmt.Fprint(w, `{"data":{"x":1}}`)
		}
	}))
	defer srv.Close()
	rec := &sleepRec{}
	if _, err := testClient(srv.URL, rec).Query(context.Background(), `{ actor { id } }`, nil); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("requests=%d", n)
	}
	if len(rec.got) != 2 || rec.got[0] != 7*time.Second || rec.got[1] != 20*time.Millisecond {
		t.Fatalf("sleeps=%v", rec.got)
	}
}

func TestRetriesExhausted(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	_, err := testClient(srv.URL, &sleepRec{}).Query(context.Background(), `{ actor { id } }`, nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 503 || n != 4 { // 1 try + 3 retries
		t.Fatalf("err=%v n=%d", err, n)
	}
}

func TestNonRetryableHTTPError(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"bad key"}`)
	}))
	defer srv.Close()
	_, err := testClient(srv.URL, &sleepRec{}).Query(context.Background(), `{ actor { id } }`, nil)
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != 401 || n != 1 {
		t.Fatalf("err=%v n=%d", err, n)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Fatal("error leaks API key")
	}
}

func TestGraphQLErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":null,"errors":[{"message":"Cannot query field \"nope\"","extensions":{"errorCode":"BAD_USER_INPUT"}},{"message":"second"}]}`)
	}))
	defer srv.Close()
	resp, err := testClient(srv.URL, &sleepRec{}).Query(context.Background(), `{ actor { nope } }`, nil)
	var ge *GraphQLError
	if !errors.As(err, &ge) {
		t.Fatalf("want GraphQLError, got %v", err)
	}
	if len(ge.Messages) != 2 || len(ge.Codes) != 1 || ge.Codes[0] != "BAD_USER_INPUT" {
		t.Fatalf("%+v", ge)
	}
	if resp == nil || !strings.Contains(string(resp.Raw), "BAD_USER_INPUT") {
		t.Fatal("raw body should still be returned with a GraphQL error")
	}
}

func TestMutationRefused(t *testing.T) {
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		fmt.Fprint(w, `{"data":{}}`)
	}))
	defer srv.Close()
	c := testClient(srv.URL, &sleepRec{})
	for _, doc := range []string{
		`mutation { dashboardDelete(guid: "x") { status } }`,
		`mutation Del($g: EntityGuid!) { dashboardDelete(guid: $g) { status } }`,
		"# harmless comment\n  mutation { a }",
		`query Q { actor { id } } mutation M { b }`,
		`subscription S { x }`,
	} {
		resp, err := c.Query(context.Background(), doc, nil)
		if !errors.Is(err, ErrNotReadOnly) || resp != nil {
			t.Fatalf("doc %q: want ErrNotReadOnly, got resp=%v err=%v", doc, resp, err)
		}
	}
	if n != 0 {
		t.Fatalf("%d requests reached the server", n)
	}
}

func TestCheckReadOnly(t *testing.T) {
	ok := []string{
		`{ actor { id } }`,
		`query { actor { id } }`,
		`query Q($a: Int!, $b: String = "mutation") @dir(x: {y: 1}) { actor { id } }`,
		"# mutation in a comment\nquery Q { a }",
		`query Q { a(s: "mutation { x }") }`,
		`query Q { a(s: """mutation \""" { x }""") }`,
		`query Q { mutation { id } }`,         // field called mutation
		`query mutation { a }`,                // operation named mutation
		`query A { a } fragment F on T { b }`, // multiple read-only definitions
		qEntitySearch, qDashboard, qPolicies, qConditions, qWorkflows, qDestinations, qChannels,
	}
	for _, d := range ok {
		if err := CheckReadOnly(d); err != nil {
			t.Errorf("CheckReadOnly(%q) = %v", d, err)
		}
	}
	bad := []string{
		`mutation { a }`, `MUTATION { a }` /* unknown keyword, still refused */, `subscription { a }`,
		`query A { a } mutation B { b }`, `{ a } mutation { b }`,
		`extend schema { query: Q }`, ``, `   # only a comment`, `query { a`,
	}
	for _, d := range bad {
		if err := CheckReadOnly(d); err == nil {
			t.Errorf("CheckReadOnly(%q) = nil, want error", d)
		}
	}
}

func TestPaginateBuildsNextRequestFromResponse(t *testing.T) {
	var seen []any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req gqlRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		c, has := req.Variables["cursor"]
		if !has {
			c = nil
		}
		seen = append(seen, c)
		next := map[any]string{nil: "c1", "c1": "c2", "c2": ""}[c]
		if next == "" {
			fmt.Fprint(w, `{"data":{"nextCursor":null}}`)
		} else {
			fmt.Fprintf(w, `{"data":{"nextCursor":%q}}`, next)
		}
		if req.Variables["fixed"] != "yes" {
			t.Errorf("fixed variable lost: %v", req.Variables)
		}
	}))
	defer srv.Close()
	pages := 0
	err := testClient(srv.URL, &sleepRec{}).Paginate(context.Background(), `query Q($cursor: String) { a }`,
		map[string]any{"fixed": "yes"}, "cursor",
		func(page int, resp *Response, qerr error) (string, error) {
			pages++
			var d struct {
				NextCursor *string `json:"nextCursor"`
			}
			if err := resp.Decode(&d); err != nil {
				return "", err
			}
			return deref(d.NextCursor), nil
		})
	if err != nil || pages != 3 {
		t.Fatalf("err=%v pages=%d", err, pages)
	}
	if fmt.Sprint(seen) != "[<nil> c1 c2]" {
		t.Fatalf("cursors seen: %v", seen)
	}
}

func TestPaginateStopsOnRepeatedCursor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"nextCursor":"same"}}`)
	}))
	defer srv.Close()
	err := testClient(srv.URL, &sleepRec{}).Paginate(context.Background(), `{ a }`, nil, "cursor",
		func(page int, resp *Response, qerr error) (string, error) { return "same", nil })
	if err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("err=%v", err)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if d := parseRetryAfter("3", now); d != 3*time.Second {
		t.Fatal(d)
	}
	if d := parseRetryAfter(now.Add(9*time.Second).Format(http.TimeFormat), now); d != 9*time.Second {
		t.Fatal(d)
	}
	if d := parseRetryAfter("99999", now); d != maxRetryAfter {
		t.Fatal(d)
	}
	if d := parseRetryAfter("junk", now); d != 0 {
		t.Fatal(d)
	}
}

func TestKeyNeverFormatted(t *testing.T) {
	c := testClient("http://x", &sleepRec{})
	for _, s := range []string{fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", *c)} {
		if strings.Contains(s, testKey) {
			t.Fatalf("client formatting leaks key: %s", s)
		}
	}
}
