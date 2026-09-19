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

func TestComposerPreviewRendersUnsavedMarkdownWithoutSaving(t *testing.T) {
	store := NewMemoryStore(testPublication())
	server := NewServer(ServerConfig{BaseURL: "http://example.test", TrackingSecret: []byte("secret")}, store, log.New(io.Discard, "", 0))
	cookie := httptest.NewRecorder()
	server.sessions.Create(cookie, &User{Author: Author{PersonID: "writer", Name: "Writer"}, Roles: []string{"insider-editor"}})
	source := "## Unsaved heading\n\n**Bold** and [link](https://example.com).\n\n<script>alert(1)</script>"
	payload, _ := json.Marshal(map[string]string{"markdown": source})
	for _, tc := range []struct {
		name                string
		authenticated, csrf bool
		status              int
	}{{"anonymous", false, false, 303}, {"missing CSRF", true, false, 400}, {"preview", true, true, 200}} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/studio/markdown/preview", strings.NewReader(string(payload)))
			if tc.authenticated {
				for _, c := range cookie.Result().Cookies() {
					r.AddCookie(c)
				}
			}
			if tc.csrf {
				_, csrf := server.sessions.Current(r)
				r.Header.Set("X-CSRF-Token", csrf)
			}
			w := httptest.NewRecorder()
			server.Routes().ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if w.Code == 200 {
				var result struct {
					HTML string `json:"html"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.HTML != string(RenderMarkdown(source)) || !strings.Contains(result.HTML, "<strong>Bold</strong>") || strings.Contains(result.HTML, "<script>") {
					t.Fatalf("rendered=%s", result.HTML)
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("preview can be cached")
				}
			}
		})
	}
	items, err := store.List(httptest.NewRequest("GET", "/", nil).Context(), true)
	if err != nil || len(items) != 1 {
		t.Fatalf("preview changed publications: %d %v", len(items), err)
	}
}
