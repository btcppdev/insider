package insider

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestArticleTipTotalsExposeOnlyPublishedAggregates(t *testing.T) {
	p := testPublication()
	p.Kind = KindArticle
	draft := testPublication()
	draft.ID = randomUUID()
	draft.Slug = "secret"
	draft.Status = StatusDraft
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/api/internal/insider/tip-totals" || r.Header.Get("Authorization") != "Bearer private-token" || len(r.URL.Query()["publication_id"]) != 1 || r.URL.Query().Get("publication_id") != p.ID {
			t.Error("wrong aggregate request")
		}
		json.NewEncoder(w).Encode(map[string]any{"totals": map[string]tipTotal{p.ID: {AmountSats: 3100, TipCount: 2}}, "invoice": "never-public"})
	}))
	defer upstream.Close()
	s := NewServer(ServerConfig{TipEndpoint: upstream.URL + "/api/internal/insider/tips/", TipToken: "private-token"}, NewMemoryStore(p, draft), log.New(io.Discard, "", 0))
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/tip-totals?slug=relay-policy&slug=relay-policy", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"amount_sats":3100`) || strings.Contains(w.Body.String(), p.ID) || strings.Contains(w.Body.String(), "never-public") {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/tip-totals?slug=secret", "/api/tip-totals?slug=missing"} {
		w = httptest.NewRecorder()
		s.Routes().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 404 {
			t.Fatal(w.Code)
		}
	}
	if calls != 1 {
		t.Fatal("private/unpublished article was queried upstream")
	}
}

func TestArticleTipTotalsNeverInventZeroOnUnavailableData(t *testing.T) {
	for _, payload := range []string{
		`{}`, `{"totals":{}}`,
		`{"totals":{"10000000-0000-4000-8000-000000000001":null}}`,
		`{"totals":{"10000000-0000-4000-8000-000000000001":{}}}`,
		`{"totals":{"10000000-0000-4000-8000-000000000001":{"amount_sats":0}}}`,
		`{"totals":{"10000000-0000-4000-8000-000000000001":{"amount_sats":-1,"tip_count":2}}}`,
	} {
		u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, payload) }))
		s := NewServer(ServerConfig{TipEndpoint: u.URL + "/tips", TipToken: "secret"}, NewMemoryStore(testPublication()), log.New(io.Discard, "", 0))
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/tip-totals?slug=relay-policy", nil))
		u.Close()
		if w.Code != 502 {
			t.Fatal("missing/bad total presented as valid", w.Code, w.Body.String())
		}
	}
}
