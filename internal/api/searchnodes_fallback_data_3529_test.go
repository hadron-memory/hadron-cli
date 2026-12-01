package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const encryptedLeftOutRefusal3529 = `{"message":"Cannot query field \"encryptedLeftOut\" on type \"FindNodesResult\".","extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}`

const searchPayload3529 = `{"findNodes":{"total":1,"degraded":null,"reason":null,"hits":[]}}`

// searchFallbackServer3529 answers every search with body (HTTP 200) and
// records each request's query.
func searchFallbackServer3529(t *testing.T, body func(query string) string) (*httptest.Server, func() []string, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	var mu sync.Mutex
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("undecodable request body: %v", err)
		}
		n.Add(1)
		mu.Lock()
		queries = append(queries, req.Query)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body(req.Query)))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), queries...)
	}, &n
}

// cli#3529 (a): a response that carried search data beside the exact
// missing-field refusal is not one we can vouch for. Hardening: no retry and
// the original refusal comes back (asserted on its text and the request count;
// the page is nil because the call fails).
func TestSearchFallbackDoesNotRetryAResponseThatCarriedData3529(t *testing.T) {
	srv, _, n := searchFallbackServer3529(t, func(string) string {
		return `{"data":` + searchPayload3529 + `,"errors":[` + encryptedLeftOutRefusal3529 + `]}`
	})
	c, err := NewClient(srv.URL, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := SearchNodes(t.Context(), c, "q", nil, nil, nil, nil, nil, nil, nil, nil)
	if err == nil {
		t.Fatalf("want the original refusal, got page %+v", page)
	}
	if !strings.Contains(err.Error(), "encryptedLeftOut") {
		t.Fatalf("want the original encryptedLeftOut error, got %v", err)
	}
	if got := n.Load(); got != 1 {
		t.Fatalf("made %d requests, want exactly 1 (no retry)", got)
	}
}

// cli#3529 (b) control: the same refusal with no data is the old-server shape;
// exactly one retry, field removed, success.
func TestSearchFallbackStillRetriesARefusalWithNoData3529(t *testing.T) {
	srv, queries, n := searchFallbackServer3529(t, func(q string) string {
		if strings.Contains(q, "encryptedLeftOut") {
			return `{"errors":[` + encryptedLeftOutRefusal3529 + `]}`
		}
		return `{"data":` + searchPayload3529 + `}`
	})
	c, err := NewClient(srv.URL, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	page, err := SearchNodes(t.Context(), c, "q", nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total == nil || *page.Total != 1 {
		t.Fatalf("total = %v, want 1", page.Total)
	}
	if got := n.Load(); got != 2 {
		t.Fatalf("made %d requests, want 2 (original + one retry)", got)
	}
	if qs := queries(); len(qs) != 2 || strings.Contains(qs[1], "encryptedLeftOut") {
		t.Fatal("the retry still selects encryptedLeftOut")
	}
}
