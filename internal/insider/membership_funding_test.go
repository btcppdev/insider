package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestMembershipFundingUnlockAndReviewedRefund(t *testing.T) {
	for _, product := range []string{openAccessAnnualProduct, monthlyMembershipProduct} {
		t.Run(product, func(t *testing.T) {
			giftStoreCases(t, func(t *testing.T, store Store, p *Publication) {
				ctx := context.Background()
				price := AnnualMembershipCents
				if product == monthlyMembershipProduct {
					price = MonthlyMembershipCents
				}
				campaign, _ := NewOpenAccessCampaign(p.ID, DefaultArticleUnlockCents, 0)
				if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, campaign); err != nil {
					t.Fatal(err)
				}
				now := time.Now().UTC().Truncate(time.Microsecond)
				if _, _, err := store.ApplyOpenAccessEvent(ctx, OpenAccessContributionEvent{EventID: randomUUID(), PublicationID: p.ID, Kind: OpenAccessSettled, Source: OpenAccessDirectFunding, SourceReference: randomUUID(), PersonID: "previous-reader", AmountCents: campaign.TargetCents - price, OccurredAt: now}); err != nil {
					t.Fatal(err)
				}
				mailer := testReceiptMailer(t)
				defer mailer.Close()
				s := NewServer(ServerConfig{CommerceFulfillmentToken: "membership-test", MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com", MailerSecret: "mail-secret", MailerEndpoint: mailer.URL}, store, log.New(io.Discard, "", 0))
				post := func(e openAccessFulfillmentPayload) *httptest.ResponseRecorder {
					b, _ := json.Marshal(e)
					r := httptest.NewRequest("POST", "/api/internal/commerce/open-access", strings.NewReader(string(b)))
					r.Header.Set("Authorization", "Bearer membership-test")
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("Idempotency-Key", e.EventID)
					w := httptest.NewRecorder()
					s.Routes().ServeHTTP(w, r)
					return w
				}
				event := openAccessFulfillmentPayload{EventID: randomUUID(), EventKind: OpenAccessSettled, ProductCode: product, ContributionPublicationID: p.ID, SourceReference: randomUUID(), PersonID: randomUUID(), BuyerEmail: "reader@example.test", AmountCents: price + price/10, TaxCents: price / 10, Currency: "USD", Provider: "stripe", ProviderReference: randomUUID(), MerchantName: "bitcoin++", Description: "Insider membership", OrderPublicID: randomUUID(), QuotedAt: now.Add(-time.Minute), OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0)}
				bad := event
				bad.AmountCents++
				if w := post(bad); w.Code != 400 {
					t.Fatal("wrong membership amount accepted", w.Code, w.Body.String())
				}
				for i := 0; i < 2; i++ {
					if w := post(event); w.Code != 200 {
						t.Fatal("settlement", w.Code, w.Body.String())
					}
				}
				funded, _ := store.OpenAccessCampaign(ctx, p.ID)
				if funded.FundedCents != campaign.TargetCents || funded.State != OpenAccessUnlocked {
					t.Fatal("membership did not cross goal exactly once", funded)
				}
				if ready, err := store.HasMembershipAccess(ctx, event.PersonID, now); err != nil || !ready {
					t.Fatal("funding did not grant membership", ready, err)
				}
				refund := event
				refund.EventID, refund.EventKind, refund.ReversesEventID = randomUUID(), OpenAccessReversed, event.EventID
				refund.AccessStartsAt, refund.AccessEndsAt = time.Time{}, time.Time{}
				refund.AccessAction, refund.AdjustmentReference = "retain", randomUUID()
				refund.AdjustmentAmountCents = event.AmountCents / 2
				for i := 0; i < 2; i++ {
					if w := post(refund); w.Code != 200 {
						t.Fatal("partial refund attempt", i, w.Code, w.Body.String())
					}
				}
				funded, _ = store.OpenAccessCampaign(ctx, p.ID)
				if funded.FundedCents != campaign.TargetCents-price/2 || funded.State != OpenAccessUnlocked {
					t.Fatal("refund counted tax, duplicated, or relocked article", funded)
				}
				if ready, err := store.HasMembershipAccess(ctx, event.PersonID, now); err != nil || !ready {
					t.Fatal("reviewed retain decision was ignored", ready, err)
				}
				refund.EventID, refund.AdjustmentReference, refund.AccessAction = randomUUID(), randomUUID(), "revoke"
				if w := post(refund); w.Code != 200 {
					t.Fatal("second refund", w.Code, w.Body.String())
				}
				funded, _ = store.OpenAccessCampaign(ctx, p.ID)
				if funded.FundedCents != campaign.TargetCents-price || funded.State != OpenAccessUnlocked {
					t.Fatal("second refund total", funded)
				}
				if ready, err := store.HasMembershipAccess(ctx, event.PersonID, now); err != nil || ready {
					t.Fatal("reviewed revoke decision was ignored", ready, err)
				}
			})
		})
	}
}

func TestMembershipCheckoutDerivesFundingFromPublishedArticle(t *testing.T) {
	for _, scenario := range []string{"active", "no campaign", "draft", "account", "external", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			p := testPublication()
			p.Access, p.Status = AccessMembers, StatusPublished
			if scenario == "draft" {
				p.Status = StatusDraft
			}
			store := NewMemoryStore(p)
			if scenario != "no campaign" {
				campaign, _ := NewOpenAccessCampaign(p.ID, DefaultArticleUnlockCents, 0)
				if err := store.ConfigureOpenAccessCampaign(context.Background(), p.ID, campaign); err != nil {
					t.Fatal(err)
				}
			}
			var got openAccessCheckoutRequest
			commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewDecoder(r.Body).Decode(&got)
				json.NewEncoder(w).Encode(openAccessCheckoutResponse{CheckoutURL: "https://checkout.stripe.com/test"})
			}))
			defer commerce.Close()
			s := NewServer(ServerConfig{CommerceCheckoutEndpoint: commerce.URL, CommerceToken: "test"}, store, log.New(io.Discard, "", 0))
			cookie, csrf, user := checkoutTestSession(s)
			returnTo := "/p/" + p.Slug
			switch scenario {
			case "account":
				returnTo = "/account"
			case "external":
				returnTo = "https://evil.test/p/" + p.Slug
			case "missing":
				returnTo = "/p/missing"
			}
			form := url.Values{"csrf": {csrf}, "request_id": {randomUUID()}, "checkout_flow": {"focused"}, "term": {"annual"}, "payment_provider": {"opennode"}, "return_to": {returnTo}, "quote_expires_at": {time.Now().Add(commerceQuoteTTL).Format(time.RFC3339)}, "contribution_publication_id": {"attacker-chosen"}, "amount_cents": {"1"}, "person_id": {"attacker"}}
			r := httptest.NewRequest("POST", "/account/membership/checkout", strings.NewReader(form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.AddCookie(cookie)
			w := httptest.NewRecorder()
			s.Routes().ServeHTTP(w, r)
			want := ""
			if scenario == "active" {
				want = p.ID
			}
			if w.Code != 303 || got.ContributionPublicationID != want || got.AmountCents != AnnualMembershipCents || got.PersonID != user.PersonID {
				t.Fatal("incorrect trusted attribution", w.Code, w.Body.String(), got)
			}
		})
	}
}
