package insider

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func checkoutTestSession(s *Server) (*http.Cookie, string, *User) {
	u := &User{Author: Author{PersonID: "reader-1", Name: "Reader"}, Email: "reader@example.test"}
	w := httptest.NewRecorder()
	s.sessions.Create(w, u)
	cookie := w.Result().Cookies()[0]
	r := httptest.NewRequest("GET", "/checkout", nil)
	r.AddCookie(cookie)
	_, csrf := s.sessions.Current(r)
	return cookie, csrf, u
}

func TestMembershipCheckoutReturnsToUnlockedArticle(t *testing.T) {
	for _, provider := range []string{"stripe", "opennode"} {
		for _, term := range []string{"monthly", "annual"} {
			t.Run(provider+"/"+term, func(t *testing.T) {
				p := testPublication()
				p.Access, p.Status = AccessMembers, StatusPublished
				const memberText = "The member-only ending of this article."
				p.Markdown = strings.Repeat("Public opening paragraph.\n\n", 30) + memberText
				store := NewMemoryStore(p)
				campaign, _ := NewOpenAccessCampaign(p.ID, DefaultArticleUnlockCents, 0)
				if err := store.ConfigureOpenAccessCampaign(context.Background(), p.ID, campaign); err != nil {
					t.Fatal(err)
				}
				var purchase openAccessCheckoutRequest
				commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/subscriptions/status" {
						w.WriteHeader(http.StatusNotFound)
						return
					}
					if r.Method == http.MethodPost {
						if err := json.NewDecoder(r.Body).Decode(&purchase); err != nil {
							t.Error(err)
						}
						json.NewEncoder(w).Encode(openAccessCheckoutResponse{CheckoutURL: "https://checkout.stripe.com/test", InlineCheckout: true})
						return
					}
					// Even a paid provider status must wait for the verified local grant.
					json.NewEncoder(w).Encode(readerCheckoutStatus{RequestID: purchase.RequestID, ProductCode: purchase.ProductCode, Status: "paid", Ready: true})
				}))
				defer commerce.Close()
				mailer := testReceiptMailer(t)
				defer mailer.Close()
				s := NewServer(ServerConfig{BaseURL: "https://beta.btcpp.dev", CommerceCheckoutEndpoint: commerce.URL + "/checkouts", CommerceManagementEndpoint: commerce.URL + "/subscriptions", CommerceToken: "checkout-test", CommerceFulfillmentToken: "verified-test", RecurringMembershipEnabled: true, MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com", MailerSecret: "mail-secret", MailerEndpoint: mailer.URL}, store, log.New(io.Discard, "", 0))
				cookie, csrf, user := checkoutTestSession(s)
				get := func(path string) *httptest.ResponseRecorder {
					r := httptest.NewRequest(http.MethodGet, path, nil)
					r.AddCookie(cookie)
					w := httptest.NewRecorder()
					s.Routes().ServeHTTP(w, r)
					return w
				}
				articleURL := "/p/" + p.Slug
				article := get(articleURL)
				link := regexp.MustCompile(`href="([^"]+)">Explore membership`).FindStringSubmatch(article.Body.String())
				if article.Code != 200 || len(link) != 2 || strings.Contains(article.Body.String(), memberText) {
					t.Fatal("article must show a membership link without the paid ending")
				}
				checkout := get(html.UnescapeString(link[1]))
				if checkout.Code != 200 || !strings.Contains(checkout.Body.String(), `name="return_to" value="`+articleURL+`"`) {
					t.Fatal("Explore membership lost the original article", checkout.Code)
				}
				body := url.Values{"csrf": {csrf}, "request_id": {"membership-return-test"}, "checkout_flow": {"focused"}, "payment_provider": {provider}, "term": {term}, "return_to": {articleURL}, "renewal_consent": {"yes"}, "quote_expires_at": {time.Now().Add(commerceQuoteTTL).UTC().Format(time.RFC3339)}}
				r := httptest.NewRequest(http.MethodPost, "/account/membership/checkout", strings.NewReader(body.Encode()))
				r.AddCookie(cookie)
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.Header.Set("Accept", "application/json")
				w := httptest.NewRecorder()
				s.Routes().ServeHTTP(w, r)
				var handoff openAccessCheckoutResponse
				if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &handoff) != nil {
					t.Fatal("membership checkout failed", w.Code, w.Body.String())
				}
				if purchase.ContributionPublicationID != p.ID || purchase.PublicCredit != nil || purchase.ResourceID != "" {
					t.Fatal("membership lost its article attribution or made the buyer public", purchase)
				}
				success, err := url.Parse(purchase.SuccessURL)
				if err != nil || success.Path != "/checkout/complete" || success.Query().Get("return_to") != articleURL || success.Query().Get("article") != "" {
					t.Fatal("membership completion lost the original article", purchase.SuccessURL)
				}
				cancel, err := url.Parse(purchase.CancelURL)
				if err != nil || cancel.Query().Get("return_to") != articleURL || cancel.Query().Get("term") != term {
					t.Fatal("cancel/retry lost the article or membership term", purchase.CancelURL)
				}
				waitingURL := success.RequestURI()
				if provider == "opennode" {
					waitingURL = handoff.CheckoutURL
				} else if handoff.CheckoutURL != "https://checkout.stripe.com/test" {
					t.Fatal("card checkout did not reach the provider")
				}
				waiting := get(waitingURL)
				statusLink := regexp.MustCompile(`data-checkout-status="([^"]+)"`).FindStringSubmatch(waiting.Body.String())
				if waiting.Code != 200 || len(statusLink) != 2 {
					t.Fatal("missing automatic access confirmation", waiting.Code)
				}
				checkStatus := func(ready bool) {
					t.Helper()
					response := get(html.UnescapeString(statusLink[1]))
					var status readerCheckoutStatus
					if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &status) != nil || status.Ready != ready || status.ReturnTo != articleURL {
						t.Fatalf("confirmation ready=%t: %d %s", ready, response.Code, response.Body.String())
					}
				}
				checkStatus(false)
				before, _ := store.OpenAccessCampaign(context.Background(), p.ID)
				if before.FundedCents != 0 {
					t.Fatal("unverified checkout funded the article")
				}
				now := time.Now().UTC()
				tax := int64(0)
				if provider == "stripe" {
					tax = purchase.AmountCents / 10
				}
				event := openAccessFulfillmentPayload{EventID: "verified-membership", EventKind: OpenAccessSettled, ProductCode: purchase.ProductCode, ContributionPublicationID: purchase.ContributionPublicationID, SourceReference: "test-membership", PersonID: user.PersonID, BuyerEmail: user.Email, AmountCents: purchase.AmountCents + tax, TaxCents: tax, Currency: "USD", Provider: provider, ProviderReference: "verified-payment", MerchantName: "bitcoin++", Description: "Insider membership", OrderPublicID: "order-1", QuotedAt: now.Add(-time.Minute), OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0)}
				for i := 0; i < 2; i++ {
					body, _ := json.Marshal(event)
					r := httptest.NewRequest(http.MethodPost, "/api/internal/commerce/open-access", strings.NewReader(string(body)))
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("Authorization", "Bearer verified-test")
					r.Header.Set("Idempotency-Key", event.EventID)
					w := httptest.NewRecorder()
					s.Routes().ServeHTTP(w, r)
					if w.Code != 200 {
						t.Fatal("verified membership fulfillment failed", w.Code, w.Body.String())
					}
				}
				funded, _ := store.OpenAccessCampaign(context.Background(), p.ID)
				if funded.FundedCents != purchase.AmountCents || funded.ContributorCount != 1 || len(funded.NamedContributors) != 0 {
					t.Fatal("membership must credit its subtotal once without public identity", funded)
				}
				checkStatus(true)
				article = get(articleURL)
				if article.Code != 200 || !strings.Contains(article.Body.String(), memberText) || strings.Contains(article.Body.String(), "Explore membership") {
					t.Fatal("confirmed member did not receive the full article")
				}
				checkout = get(html.UnescapeString(link[1]))
				if checkout.Code != http.StatusSeeOther || checkout.Header().Get("Location") != articleURL {
					t.Fatal("existing member should return to the article without another checkout")
				}
			})
		}
	}
}

func TestReaderCheckoutIdentityAndReturn(t *testing.T) {
	p := testPublication()
	p.Access = AccessMembers
	p.Status = StatusPublished
	s := NewServer(ServerConfig{DemoMode: true, BaseURL: "http://example.test"}, NewMemoryStore(p), log.New(io.Discard, "", 0))
	cookie, _, _ := checkoutTestSession(s)
	target := "/checkout?article=" + url.QueryEscape(p.Slug)
	r := httptest.NewRequest("GET", target, nil)
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "$2.10") || !strings.Contains(w.Body.String(), `action="/checkout/signup"`) || strings.Contains(w.Body.String(), p.Markdown) {
		t.Fatal("anonymous checkout should show the offer without protected content", w.Code)
	}
	r = httptest.NewRequest("GET", target, nil)
	r.AddCookie(cookie)
	w = httptest.NewRecorder()
	s.Routes().ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), p.Title) || !strings.Contains(w.Body.String(), "$2.10") || strings.Contains(w.Body.String(), p.Markdown) {
		t.Fatal("invalid article checkout", w.Code)
	}
	if w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("checkout cached")
	}
	for _, raw := range []string{"https://evil.test/p/x", "//evil.test", "/auth/logout", "/p/../account", "/p/x?next=https://evil.test", "/p/x#fragment", "/p/%2f%2fevil.test", "/p/\\evil.test"} {
		if checkoutReturn(raw) != "/account" {
			t.Fatal("unsafe return accepted", raw)
		}
	}
}

func TestReaderCheckoutPaymentHandoffAndConfirmation(t *testing.T) {
	p := testPublication()
	p.Access = AccessMembers
	p.Status = StatusPublished
	store := NewMemoryStore(p)
	var payloads []openAccessCheckoutRequest
	inline := true
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer checkout-test" {
			t.Error("missing service authentication")
		}
		if r.URL.Path == "/subscriptions/status" {
			w.WriteHeader(404)
			return
		}
		if r.Method == "GET" {
			if r.URL.Query().Get("person_id") != "reader-1" {
				t.Error("browser chose buyer")
			}
			json.NewEncoder(w).Encode(readerCheckoutStatus{RequestID: "checkout-request-123", ProductCode: openAccessArticleProduct, ResourceID: p.ID, Status: "paid", Ready: true, ReturnTo: "https://evil.test"})
			return
		}
		var in openAccessCheckoutRequest
		json.NewDecoder(r.Body).Decode(&in)
		payloads = append(payloads, in)
		json.NewEncoder(w).Encode(openAccessCheckoutResponse{CheckoutURL: "https://checkout.stripe.com/test", InlineCheckout: inline})
	}))
	defer commerce.Close()
	s := NewServer(ServerConfig{BaseURL: "https://beta.btcpp.dev", CommerceCheckoutEndpoint: commerce.URL + "/checkouts", CommerceManagementEndpoint: commerce.URL + "/subscriptions", CommerceToken: "checkout-test", RecurringMembershipEnabled: true}, store, log.New(io.Discard, "", 0))
	cookie, csrf, u := checkoutTestSession(s)
	accept := "application/json"
	post := func(path, provider, term string) *httptest.ResponseRecorder {
		body := url.Values{"csrf": {csrf}, "request_id": {"checkout-request-123"}, "checkout_flow": {"focused"}, "payment_provider": {provider}, "term": {term}, "return_to": {"/p/" + p.Slug}, "renewal_consent": {"yes"}, "quote_expires_at": {time.Now().Add(commerceQuoteTTL).UTC().Format(time.RFC3339)}, "amount_cents": {"1"}, "person_id": {"attacker"}}
		r := httptest.NewRequest("POST", path, strings.NewReader(body.Encode()))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		return w
	}
	// Recovering OAuth must not start a payment until the new session's CSRF
	// token is used. The original quote can then continue without a new key.
	oldCookie, oldCSRF := cookie, csrf
	if err := s.sessions.deleteSession(context.Background(), cookie.Value); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/account/membership/checkout", "/p/" + p.Slug + "/purchase"} {
		if w := post(path, "stripe", "monthly"); w.Code != http.StatusUnauthorized || len(payloads) != 0 {
			t.Fatal("expired session started checkout", w.Code)
		}
	}
	cookie, _, _ = checkoutTestSession(s)
	if cookie.Value == oldCookie.Value {
		t.Fatal("sign-in did not replace session")
	}
	for _, path := range []string{"/account/membership/checkout", "/p/" + p.Slug + "/purchase"} {
		if w := post(path, "stripe", "monthly"); w.Code != http.StatusBadRequest || len(payloads) != 0 {
			t.Fatal("stale CSRF started checkout", w.Code)
		}
	}
	r := httptest.NewRequest("GET", "/checkout", nil)
	r.AddCookie(cookie)
	_, csrf = s.sessions.Current(r)
	if csrf == "" || csrf == oldCSRF {
		t.Fatal("sign-in did not refresh CSRF")
	}
	for _, provider := range []string{"stripe", "opennode"} {
		w := post("/p/"+p.Slug+"/purchase", provider, "")
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if provider == "opennode" && !strings.Contains(w.Body.String(), "/checkout/pay/checkout-request-123") {
			t.Fatal("Lightning left Insider", w.Body.String())
		}
		in := payloads[len(payloads)-1]
		if in.RequestID != "checkout-request-123" || in.AmountCents != 210 || in.PersonID != u.PersonID || !strings.Contains(in.SuccessURL, "/checkout/complete?") || !strings.Contains(in.SuccessURL, "article="+p.Slug) {
			t.Fatal("untrusted quote or lost article", in)
		}
	}
	w := post("/account/membership/checkout", "stripe", "monthly")
	if w.Code != 200 || payloads[len(payloads)-1].BillingMode != "recurring" || payloads[len(payloads)-1].AmountCents != 2100 {
		t.Fatal("wrong card membership", w.Code, w.Body.String())
	}
	w = post("/account/membership/checkout", "opennode", "annual")
	if w.Code != 200 || payloads[len(payloads)-1].BillingMode != "fixed_term" || payloads[len(payloads)-1].AmountCents != 21000 {
		t.Fatal("Lightning advertised as recurring", w.Code, w.Body.String())
	}
	inline = false
	w = post("/p/"+p.Slug+"/purchase", "opennode", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "https://checkout.stripe.com/test") {
		t.Fatal("older commerce lost hosted fallback", w.Code, w.Body.String())
	}
	inline = true
	accept = "text/html"
	w = post("/p/"+p.Slug+"/purchase", "opennode", "")
	if w.Code != 303 || w.Header().Get("Location") != "https://checkout.stripe.com/test" {
		t.Fatal("JavaScript-free hosted fallback failed", w.Code, w.Body.String())
	}
	accept = "application/json"
	read := func(path string) readerCheckoutStatus {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		var out readerCheckoutStatus
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return out
	}
	for _, path := range []string{"/checkout/pay/checkout-request-123/status?person_id=attacker", "/checkout/access?article=" + p.Slug + "&paid=true"} {
		if status := read(path); status.Ready {
			t.Fatal("unverified redirect or commerce flag granted access")
		}
	}
	if err := store.ApplyArticlePurchaseEvent(context.Background(), ArticlePurchaseCommerceEvent{EventID: "verified-test", Kind: OpenAccessSettled, ProductCode: openAccessArticleProduct, PublicationID: p.ID, PersonID: u.PersonID, SourceReference: "test-order", AmountCents: 210, OccurredAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if status := read("/checkout/pay/checkout-request-123/status"); !status.Ready || status.ReturnTo != "/p/"+p.Slug {
		t.Fatal("verified access did not open the article", status)
	}
	count := len(payloads)
	w = post("/p/"+p.Slug+"/purchase", "stripe", "")
	if w.Code != 200 || len(payloads) != count {
		t.Fatal("already-owned article created another checkout")
	}
}
