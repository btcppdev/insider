package insider

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClosureNoticeReplacesSignupAndPurchasePrompts(t *testing.T) {
	for _, state := range []string{"open", "scheduled", "closed"} {
		t.Run(state, func(t *testing.T) {
			publication := testPublication()
			publication.Access = AccessMembers
			store := NewMemoryStore(publication)
			now := time.Now().UTC().Truncate(time.Second)
			cutoff := now.Add(time.Hour)
			if state == "closed" {
				cutoff = now
			}
			if state != "open" {
				if err := store.SaveServiceClosure(context.Background(), ServiceClosure{Service: "insider", AsOf: now, ClosesAt: &cutoff}, now); err != nil {
					t.Fatal(err)
				}
			}
			server := NewServer(ServerConfig{BaseURL: "https://insider.example", BitcoinPlusPlus: "https://btcpp.dev", DemoMode: true}, store, log.New(io.Discard, "", 0))
			cookies := httptest.NewRecorder()
			server.sessions.Create(cookies, &User{Author: Author{PersonID: "closure-reader", Name: "Reader"}})
			for _, path := range []string{"/", "/p/" + publication.Slug, "/account"} {
				r := httptest.NewRequest("GET", path, nil)
				r.AddCookie(cookies.Result().Cookies()[0])
				w := httptest.NewRecorder()
				server.Routes().ServeHTTP(w, r)
				body := w.Body.String()
				if w.Code != 200 || !strings.Contains(body, "</html>") {
					t.Fatal(path, w.Code, "incomplete page")
				}
				if strings.Contains(body, `aria-label="Service closure"`) != (state != "open") {
					t.Fatal(path, "incorrect notice")
				}
				if state == "scheduled" && !strings.Contains(body, cutoff.Format("January 2, 2006 at 15:04 UTC")) {
					t.Fatal(path, "missing closure time")
				}
				if state == "closed" {
					for _, prompt := range []string{`action="/subscribe"`, `action="/account/membership/checkout"`, `class="paywall-purchase"`, "Become a member", "Become an Insider", "awaiting the shared bitcoin++ commerce connection"} {
						if strings.Contains(body, prompt) {
							t.Fatal(path, "closed purchase prompt", prompt)
						}
					}
					if !strings.Contains(body, "mailto:inbox@btcpp.dev") || !strings.Contains(body, "Insider Edition has closed.") {
						t.Fatal(path, "missing explanation")
					}
				}
			}
		})
	}
}
