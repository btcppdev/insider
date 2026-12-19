package insider

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/btcppdev/insider/internal/emaildirectory"
)

func signupHidden(t *testing.T, body, name string) string {
	t.Helper()
	m := regexp.MustCompile(`name="` + regexp.QuoteMeta(name) + `" value="([^"]*)"`).FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("missing form field %s", name)
	}
	return html.UnescapeString(m[1])
}

func TestCheckoutEmailSignup(t *testing.T) {
	for _, offer := range []string{"annual", "monthly", "article"} {
		for _, provider := range []string{"stripe", "opennode"} {
			t.Run(offer+"/"+provider, func(t *testing.T) {
				giftStoreCases(t, func(t *testing.T, store Store, publication *Publication) {
					ctx := context.Background()
					var verified, payments int
					var purchase openAccessCheckoutRequest
					person := randomUUID()
					unavailable := false
					remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if strings.HasSuffix(r.URL.Path, "/verified-account") {
							verified++
							if unavailable {
								w.WriteHeader(503)
								return
							}
							var input map[string]string
							if json.NewDecoder(r.Body).Decode(&input) != nil || len(input["proof_id"]) != 64 {
								t.Error("missing mailbox proof")
							}
							json.NewEncoder(w).Encode(emaildirectory.Account{PersonID: person, ContactID: randomUUID(), Email: input["email"]})
							return
						}
						if r.Method == "GET" || r.URL.Path == "/subscriptions/status" {
							w.WriteHeader(404)
							return
						}
						payments++
						if err := json.NewDecoder(r.Body).Decode(&purchase); err != nil {
							t.Error(err)
						}
						json.NewEncoder(w).Encode(openAccessCheckoutResponse{CheckoutURL: "https://checkout.stripe.com/test", InlineCheckout: true})
					}))
					defer remote.Close()
					s := NewServer(ServerConfig{BaseURL: "https://insider.example", BitcoinPlusPlus: remote.URL, EmailDirectoryToken: strings.Repeat("d", 32), CommerceCheckoutEndpoint: remote.URL + "/checkouts", CommerceManagementEndpoint: remote.URL + "/subscriptions", CommerceToken: "test", RecurringMembershipEnabled: true, MailerEndpoint: "https://mail.example.test", MailerSecret: "mail-secret", MailerDomain: "example.test", MailerFrom: "Insider <insider@example.test>"}, store, log.New(io.Discard, "", 0))
					call := func(method, path string, values url.Values, cookies []*http.Cookie) *httptest.ResponseRecorder {
						r := httptest.NewRequest(method, path, strings.NewReader(values.Encode()))
						r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
						for _, cookie := range cookies {
							r.AddCookie(cookie)
						}
						w := httptest.NewRecorder()
						s.Routes().ServeHTTP(w, r)
						return w
					}
					// A returning free reader must not be resubscribed by a purchase.
					existingPerson := ""
					if offer == "monthly" {
						existingPerson = person
					}
					sub, err := store.GetOrCreateSubscriber(ctx, "reader@example.test", existingPerson)
					if err != nil {
						t.Fatal(err)
					}
					prefs := sub.Preferences
					prefs[0].Status = SubscriptionUnsubscribed
					if err = store.SaveSubscriberPreferences(ctx, sub.ID, prefs, nil, "test", time.Now()); err != nil {
						t.Fatal(err)
					}
					values := url.Values{"email": {"reader@example.test"}, "term": {offer}, "payment_provider": {provider}, "renewal_consent": {"yes"}, "return_to": {"/p/" + publication.Slug}, "amount_cents": {"1"}, "person_id": {"attacker"}}
					if offer == "article" {
						values.Set("article", publication.Slug)
					}
					w := call("POST", "/checkout/signup", values, nil)
					if w.Code != 200 || !strings.Contains(w.Body.String(), "Check your inbox.") || verified != 0 || payments != 0 {
						t.Fatal("signup", w.Code, w.Body.String())
					}
					if again := call("POST", "/checkout/signup", values, nil); again.Code != 429 {
						t.Fatal("email resend was not limited", again.Code)
					}
					jobs, err := store.ClaimTransactionalEmails(ctx, "test", time.Now().Add(time.Second), time.Minute, 10)
					if err != nil || len(jobs) != 1 || jobs[0].Message.Kind != "insider.checkout_confirmation" {
						t.Fatal("confirmation outbox", len(jobs), err)
					}
					link, err := url.Parse(firstHTTPURL(jobs[0].Message.Text))
					if err != nil {
						t.Fatal(err)
					}
					hash, _ := subscriberTokenDigest(link.Query().Get("token"))
					if bad := call("GET", "/checkout?verified_signup="+link.Query().Get("token"), nil, nil); bad.Code != 410 {
						t.Fatal("unverified checkout resumed")
					}
					w = call("GET", link.RequestURI(), nil, nil)
					if w.Code != 200 || verified != 0 || payments != 0 {
						t.Fatal("email GET changed identity or payment", w.Code)
					}
					proofCookies := w.Result().Cookies()
					confirm := url.Values{"token": {link.Query().Get("token")}, "proof": {signupHidden(t, w.Body.String(), "proof")}, "person_id": {"attacker"}, "term": {"annual"}, "return_to": {"https://evil.example"}}
					if bad := call("POST", "/checkout/confirm", confirm, nil); bad.Code != 400 || verified != 0 {
						t.Fatal("confirmation without browser proof accepted")
					}
					unavailable = true
					if retry := call("POST", "/checkout/confirm", confirm, proofCookies); retry.Code != 503 {
						t.Fatal("directory outage", retry.Code)
					}
					pending, err := store.CheckoutSignup(ctx, hash, time.Now())
					if err != nil || pending.ConsumedAt != nil {
						t.Fatal("outage consumed email link", err)
					}
					unavailable = false
					w = call("POST", "/checkout/confirm", confirm, proofCookies)
					if w.Code != 303 || payments != 0 {
						t.Fatal("confirmation", w.Code, w.Body.String())
					}
					cookies := w.Result().Cookies()
					resume := w.Header().Get("Location")
					if again := call("POST", "/checkout/confirm", confirm, proofCookies); again.Code != 410 {
						t.Fatal("email link replay accepted", again.Code)
					}
					if bad := call("GET", resume, nil, nil); bad.Code != 410 {
						t.Fatal("resumed without the verified reader")
					}
					// URL values cannot replace the offer authenticated by the email.
					w = call("GET", resume+"&term=changed&return_to=https://evil.test&payment_provider=changed", nil, cookies)
					if w.Code != 200 || !strings.Contains(w.Body.String(), `data-signup-provider="`+provider+`"`) {
						t.Fatal("resume", w.Code, w.Body.String())
					}
					fields := url.Values{"checkout_flow": {"focused"}, "payment_provider": {provider}, "renewal_consent": {"yes"}}
					for _, name := range []string{"request_id", "quote_expires_at", "csrf", "return_to"} {
						fields.Set(name, signupHidden(t, w.Body.String(), name))
					}
					path := "/account/membership/checkout"
					if offer == "article" {
						path = "/p/" + publication.Slug + "/purchase"
					} else {
						fields.Set("term", offer)
					}
					w = call("POST", path, fields, cookies)
					if w.Code != 303 || payments != 1 || purchase.PersonID != person || purchase.PaymentProvider != provider || purchase.RequestID != pending.RequestID {
						t.Fatal("payment handoff", w.Code, purchase, w.Body.String())
					}
					want := AnnualMembershipCents
					if offer == "monthly" {
						want = MonthlyMembershipCents
					}
					if offer == "article" {
						want = DefaultArticleUnlockCents
					}
					if purchase.AmountCents != want || !strings.Contains(purchase.SuccessURL, url.QueryEscape("/p/"+publication.Slug)) {
						t.Fatal("price or return destination", purchase)
					}
					sub, err = store.SubscriberByID(ctx, sub.ID)
					if err != nil || sub.Active(time.Now()) {
						t.Fatal("checkout opted the reader into email", err)
					}
					if access, err := store.HasMembershipAccess(ctx, person, time.Now()); err != nil || access {
						t.Fatal("unpaid signup granted membership", err)
					}
					request := httptest.NewRequest("GET", "/account", nil)
					for _, c := range cookies {
						request.AddCookie(c)
					}
					user, _ := s.sessions.Current(request)
					if user == nil || user.PersonID != person || len(user.Roles) != 0 {
						t.Fatal("reader identity or role escalation", user)
					}
				})
			})
		}
	}
}

func TestCheckoutSignupSingleUseExpiryAndDeletion(t *testing.T) {
	giftStoreCases(t, func(t *testing.T, store Store, _ *Publication) {
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Microsecond)
		person := randomUUID()
		sub, err := store.GetOrCreateSubscriber(ctx, "signup@example.test", person)
		if err != nil {
			t.Fatal(err)
		}
		hash, _ := subscriberTokenDigest(secureRandom(32))
		signup := &CheckoutSignup{TokenHash: hash, SubscriberID: sub.ID, RequestID: randomUUID(), ReturnTo: "/account", Term: "annual", Provider: "stripe", AmountCents: AnnualMembershipCents, CreatedAt: now, ExpiresAt: now.Add(checkoutSignupLifetime)}
		if err = store.SaveCheckoutSignup(ctx, signup); err != nil {
			t.Fatal(err)
		}
		if _, err = store.CheckoutSignup(ctx, hash, signup.ExpiresAt); !errors.Is(err, ErrNotFound) {
			t.Fatal("expired link accepted", err)
		}
		var successes atomic.Int32
		var wait sync.WaitGroup
		for i := 0; i < 8; i++ {
			wait.Add(1)
			go func() {
				defer wait.Done()
				if err := store.ConsumeCheckoutSignup(ctx, hash, now.Add(time.Second)); err == nil {
					successes.Add(1)
				} else if !errors.Is(err, ErrNotFound) {
					t.Error(err)
				}
			}()
		}
		wait.Wait()
		if successes.Load() != 1 {
			t.Fatal("confirmation raced", successes.Load())
		}
		if err = store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, now.Add(2*time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err = store.CheckoutSignup(ctx, hash, now.Add(3*time.Second)); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrAccountDeleted) {
			t.Fatal("deleted reader's link survived", err)
		}
	})
}
