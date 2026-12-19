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

func TestArticleCampaignSharesPreviewPaywallAndRespectsReaderAccess(t *testing.T) {
	for _, tc := range []struct {
		name, grant string
		user        *User
		access      AccessLevel
		campaign    bool
		preview     bool
	}{
		{name: "signed out", access: AccessMembers, campaign: true, preview: true},
		{name: "signed in without access", user: &User{}, access: AccessMembers, campaign: true, preview: true},
		{name: "paid subscriber", user: &User{}, grant: "membership", access: AccessMembers, campaign: true},
		{name: "session member", user: &User{Membership: MemberActive}, access: AccessMembers, campaign: true},
		{name: "article buyer", user: &User{}, grant: "article", access: AccessMembers, campaign: true},
		{name: "email subscriber", user: &User{Subscriber: true}, access: AccessSubscribers},
		{name: "no campaign", access: AccessMembers, preview: true},
		{name: "public article", access: AccessPublic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			p := testPublication()
			p.Access, p.PublicAt = tc.access, nil
			p.Markdown = strings.Repeat("Preview opening. ", 100) + "MEMBER_ONLY_ENDING"
			store := NewMemoryStore(p)
			if tc.campaign {
				campaign, _ := NewOpenAccessCampaign(p.ID, 350, 0)
				if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, campaign); err != nil {
					t.Fatal(err)
				}
			}
			if tc.user != nil {
				tc.user.PersonID = "reader-1"
			}
			now := time.Now().UTC()
			if tc.grant == "membership" {
				if err := store.ApplyMembershipEvent(ctx, MembershipCommerceEvent{EventID: "paid-membership", Kind: OpenAccessSettled, ProductCode: openAccessAnnualProduct, SourceReference: "membership-order", PersonID: tc.user.PersonID, AmountCents: AnnualMembershipCents, OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(1, 0, 0)}); err != nil {
					t.Fatal(err)
				}
			} else if tc.grant == "article" {
				if err := store.ApplyArticlePurchaseEvent(ctx, ArticlePurchaseCommerceEvent{EventID: "paid-article", Kind: OpenAccessSettled, ProductCode: openAccessArticleProduct, SourceReference: "article-order", PublicationID: p.ID, PersonID: tc.user.PersonID, AmountCents: DefaultArticleUnlockCents, OccurredAt: now}); err != nil {
					t.Fatal(err)
				}
			}
			s := NewServer(ServerConfig{DemoMode: true}, store, log.New(io.Discard, "", 0))
			r := httptest.NewRequest(http.MethodGet, "/p/"+p.Slug, nil)
			if tc.user != nil {
				login := httptest.NewRecorder()
				s.sessions.Create(login, tc.user)
				r.AddCookie(login.Result().Cookies()[0])
			}
			w := httptest.NewRecorder()
			s.Routes().ServeHTTP(w, r)
			page := w.Body.String()
			if w.Code != http.StatusOK {
				t.Fatalf("article response = %d: %s", w.Code, page)
			}
			if got := strings.Contains(page, `class="member-preview"`); got != tc.preview {
				t.Fatalf("preview = %v, want %v", got, tc.preview)
			}
			if got := strings.Contains(page, "MEMBER_ONLY_ENDING"); got == tc.preview {
				t.Fatalf("full article visible = %v with preview = %v", got, tc.preview)
			}
			if tc.preview && tc.campaign {
				preview := strings.Index(page, `class="prose member-preview__body"`)
				box := strings.Index(page, `<section class="paywall `)
				goal := strings.Index(page, "Help open this reporting to everyone.")
				if box < 0 {
					t.Fatal("preview is missing its paywall")
				}
				end := box + strings.Index(page[box:], "</section>")
				if preview < 0 || box <= preview || goal <= box || goal >= end || strings.Count(page, `<section class="paywall `) != 1 {
					t.Fatal("funding goal must share the single paywall after the preview")
				}
				if !strings.Contains(page[box:end], "Unlock this article · $3.50") || !strings.Contains(page[box:end], "Explore membership") {
					t.Fatal("combined box lost its article purchase or membership choices")
				}
			} else if strings.Contains(page, `id="fund-open-access"`) || strings.Contains(page, "Help open this reporting to everyone.") {
				t.Fatal("funding paywall shown to a reader with access or without a campaign")
			}
			if !tc.preview && strings.Contains(page, "Keep reading.</h2>") {
				t.Fatal("reader with access received a purchase prompt")
			}
		})
	}
}

func TestArticlePurchaseCheckoutCreditsActiveCampaign(t *testing.T) {
	for _, demo := range []bool{false, true} {
		name := "commerce"
		if demo {
			name = "demo"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			p := testPublication()
			p.Access, p.PublicAt = AccessMembers, nil
			store := NewMemoryStore(p)
			campaign, _ := NewOpenAccessCampaign(p.ID, 350, 0)
			if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, campaign); err != nil {
				t.Fatal(err)
			}
			var purchase openAccessCheckoutRequest
			commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&purchase); err != nil {
					t.Error(err)
				}
				json.NewEncoder(w).Encode(openAccessCheckoutResponse{CheckoutURL: "https://checkout.example.test/article"})
			}))
			defer commerce.Close()
			s := NewServer(ServerConfig{BaseURL: "https://beta.btcpp.dev", DemoMode: demo, CommerceCheckoutEndpoint: commerce.URL, CommerceToken: "test"}, store, log.New(io.Discard, "", 0))
			cookie, csrf, user := checkoutTestSession(s)
			for _, signedIn := range []bool{false, true} {
				r := httptest.NewRequest(http.MethodGet, "/checkout?article="+p.Slug, nil)
				if signedIn {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				s.Routes().ServeHTTP(w, r)
				if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `$3.50 <span>once</span>`) {
					t.Fatalf("checkout must display campaign price: %d", w.Code)
				}
			}
			form := url.Values{"csrf": {csrf}, "request_id": {"campaign-article-checkout"}, "payment_provider": {"stripe"}, "checkout_flow": {"focused"}, "amount_cents": {"1"}, "quote_expires_at": {time.Now().Add(commerceQuoteTTL).UTC().Format(time.RFC3339)}}
			for replay := 0; replay < 2; replay++ {
				r := httptest.NewRequest(http.MethodPost, "/p/"+p.Slug+"/purchase", strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.AddCookie(cookie)
				w := httptest.NewRecorder()
				s.Routes().ServeHTTP(w, r)
				if w.Code != http.StatusSeeOther {
					t.Fatalf("checkout = %d: %s", w.Code, w.Body.String())
				}
			}
			current, _ := store.OpenAccessCampaign(ctx, p.ID)
			canRead, _ := store.HasPaidAccess(ctx, user.PersonID, p.ID, time.Now())
			if demo {
				if current.FundedCents != 350 || !canRead {
					t.Fatalf("settled demo must grant access and credit funding exactly once: %#v, access %v", current, canRead)
				}
			} else {
				if purchase.ContributionPublicationID != p.ID || purchase.ResourceID != p.ID || purchase.AmountCents != 350 || purchase.PersonID != user.PersonID || purchase.ProductCode != openAccessArticleProduct {
					t.Fatalf("campaign purchase payload = %#v", purchase)
				}
				if current.FundedCents != 0 || canRead {
					t.Fatal("checkout creation must not count as settlement")
				}
			}
		})
	}
}
