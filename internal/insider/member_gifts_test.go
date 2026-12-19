package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func memberGiftMembership(t *testing.T, store Store, person, product string, start, end time.Time) MembershipCommerceEvent {
	t.Helper()
	amount := AnnualMembershipCents
	if product == monthlyMembershipProduct {
		amount = MonthlyMembershipCents
	}
	event := MembershipCommerceEvent{EventID: "member-gift-" + randomID(), Kind: OpenAccessSettled, ProductCode: product,
		SourceReference: "member-gift-" + randomID(), PersonID: person, AmountCents: amount, OccurredAt: start, AccessStartsAt: start, AccessEndsAt: end}
	if err := store.ApplyMembershipEvent(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	return event
}

func TestMemberGiftsSharedLimitConcurrentClaimsAndPurchasedFallback(t *testing.T) {
	giftStoreCases(t, func(t *testing.T, store Store, p *Publication) {
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Microsecond)
		memberGiftMembership(t, store, "owner", openAccessAnnualProduct, now.Add(-time.Minute), now.AddDate(1, 0, 0))
		other := testPublication()
		other.ID, other.Slug, other.Access, other.PublicAt = "", "other-"+randomID(), AccessMembers, nil
		if err := store.Save(ctx, other); err != nil {
			t.Fatal(err)
		}
		one, err := store.EnsureGiftLink(ctx, p.ID, "owner")
		if err != nil {
			t.Fatal(err)
		}
		two, err := store.EnsureGiftLink(ctx, other.ID, "owner")
		if err != nil {
			t.Fatal(err)
		}
		campaign, _ := NewOpenAccessCampaign(p.ID, 210, 0)
		if err = store.ConfigureOpenAccessCampaign(ctx, p.ID, campaign); err != nil {
			t.Fatal(err)
		}
		// Creating links and reading balances never spends the allowance.
		for i := 0; i < 3; i++ {
			a, err := store.MemberGiftAllowance(ctx, "owner", now)
			if err != nil || a.Remaining != 21 || a.Used != 0 {
				t.Fatal(a, err)
			}
		}
		var claimed atomic.Int64
		var wg sync.WaitGroup
		for i := 0; i < 40; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				id := one.ID
				if i%2 == 0 {
					id = two.ID
				}
				ok, err := store.ClaimGiftRead(ctx, id, fmt.Sprintf("recipient-%d", i), now)
				if err != nil && !errors.Is(err, ErrGiftExhausted) {
					t.Error(err)
				}
				if ok {
					claimed.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if claimed.Load() != 21 {
			t.Fatalf("shared budget allowed %d claims", claimed.Load())
		}
		a, err := store.MemberGiftAllowance(ctx, "owner", now)
		if err != nil || a.Used != 21 || a.Remaining != 0 {
			t.Fatal(a, err)
		}
		first, _ := store.GiftLink(ctx, one.ID)
		second, _ := store.GiftLink(ctx, two.ID)
		if first.MemberClaimed+second.MemberClaimed != 21 || first.Purchased != 0 || first.Claimed != 0 {
			t.Fatal(first, second)
		}
		funding, err := store.OpenAccessCampaign(ctx, p.ID)
		if err != nil || funding.FundedCents != 0 {
			t.Fatal("included gifts changed funding", funding, err)
		}
		// A paid top-up uses the same link and is tracked separately.
		paid, _ := settleGift(t, store, p, "owner", 2, false)
		if paid.ID != one.ID {
			t.Fatal("top-up replaced link")
		}
		if ok, err := store.ClaimGiftRead(ctx, one.ID, "paid-recipient", now); err != nil || !ok {
			t.Fatal(ok, err)
		}
		current, _ := store.GiftLink(ctx, one.ID)
		if current.Remaining != 1 || current.Claimed != 1 {
			t.Fatal(current)
		}
		if ok, err := store.ClaimGiftRead(ctx, one.ID, "paid-recipient", now); err != nil || ok {
			t.Fatal("repeat consumed a read", ok, err)
		}
	})
}

func TestMemberGiftCalendarResetExpiryAndIncludedFirst(t *testing.T) {
	giftStoreCases(t, func(t *testing.T, store Store, p *Publication) {
		ctx := context.Background()
		start := time.Date(2031, 12, 31, 23, 59, 58, 0, time.UTC)
		for _, product := range []string{monthlyMembershipProduct, openAccessAnnualProduct} {
			owner := product
			end := start.AddDate(0, 1, 0)
			if product == openAccessAnnualProduct {
				end = start.AddDate(1, 0, 0)
			}
			memberGiftMembership(t, store, owner, product, start, end)
			link, _ := settleGift(t, store, p, owner, 2, false)
			if ok, err := store.ClaimGiftRead(ctx, link.ID, owner+"-one", start); err != nil || !ok {
				t.Fatal(ok, err)
			}
			current, _ := store.GiftLink(ctx, link.ID)
			if current.Remaining != 2 || current.Claimed != 0 || current.MemberClaimed != 1 {
				t.Fatal("included read did not take priority", current)
			}
			a, _ := store.MemberGiftAllowance(ctx, owner, start)
			if a.Used != 1 || a.Remaining != 20 {
				t.Fatal(a)
			}
			next := start.Add(3 * time.Second)
			a, _ = store.MemberGiftAllowance(ctx, owner, next)
			if a.Remaining != 21 || a.Used != 0 || a.ResetsAt.Month() != time.February {
				t.Fatal("month/year reset", a)
			}
			if ok, err := store.ClaimGiftRead(ctx, link.ID, owner+"-one", next); err != nil || ok {
				t.Fatal("repeat at reset consumed read", ok, err)
			}
			if ok, err := store.ClaimGiftRead(ctx, link.ID, owner+"-two", next); err != nil || !ok {
				t.Fatal(ok, err)
			}
			a, _ = store.MemberGiftAllowance(ctx, owner, next)
			if a.Used != 1 || a.Remaining != 20 {
				t.Fatal(a)
			}
			a, _ = store.MemberGiftAllowance(ctx, owner, end)
			if a.Eligible || a.Remaining != 0 {
				t.Fatal("expired membership has allowance", a)
			}
			if ok, err := store.ClaimGiftRead(ctx, link.ID, owner+"-three", end); err != nil || !ok {
				t.Fatal("purchased reads unavailable after expiry", ok, err)
			}
			if access, err := store.HasPaidAccess(ctx, owner+"-one", p.ID, end); err != nil || !access {
				t.Fatal("gift expired with donor membership", access, err)
			}
		}
	})
}

func TestMemberGiftEligibilityAndDeletion(t *testing.T) {
	giftStoreCases(t, func(t *testing.T, store Store, p *Publication) {
		ctx := context.Background()
		now := time.Now().UTC().Truncate(time.Microsecond)
		end := now.AddDate(0, 1, 0)
		for _, tc := range []struct {
			person   string
			source   AccessSourceKind
			policy   string
			eligible bool
		}{
			{"trial", AccessSourcePromotion, AccessPolicyTrial, false},
			{"comp", AccessSourceManual, AccessPolicyComplimentary, false},
			{"ticket", AccessSourceBTCPPBenefit, AccessPolicyTicketBundle, false},
			{"contributor", AccessSourceBTCPPBenefit, AccessPolicyContributor, false},
			{"import", AccessSourceLegacyImport, AccessPolicySubstackImport, true},
		} {
			_, err := store.CreatePolicyAccessGrant(ctx, &AccessGrant{PersonID: tc.person, Benefit: BenefitMembership, SourceKind: tc.source, PolicyKey: tc.policy, SourceReference: tc.person, CreatedBy: "test", Reason: "fixture", StartsAt: now, EndsAt: &end})
			if err != nil {
				t.Fatal(err)
			}
			a, err := store.MemberGiftAllowance(ctx, tc.person, now)
			if err != nil || a.Eligible != tc.eligible {
				t.Fatal(tc.person, a, err)
			}
		}
		event := memberGiftMembership(t, store, "owner", monthlyMembershipProduct, now, end)
		link, err := store.EnsureGiftLink(ctx, p.ID, "owner")
		if err != nil {
			t.Fatal(err)
		}
		// Two simultaneous links to the same article still grant only one read.
		other, _ := settleGift(t, store, p, "other-owner", 2, false)
		var wg sync.WaitGroup
		var claims atomic.Int64
		for i := 0; i < 12; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				id := link.ID
				if i%2 == 0 {
					id = other.ID
				}
				ok, err := store.ClaimGiftRead(ctx, id, "same-reader", now)
				if err != nil {
					t.Error(err)
				}
				if ok {
					claims.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if claims.Load() != 1 {
			t.Fatal("duplicate grants", claims.Load())
		}
		if err = store.BeginAccountDeletion(ctx, "deleted-reader", "account-deleted:deleted-reader", now); err != nil {
			t.Fatal(err)
		}
		if _, err = store.ClaimGiftRead(ctx, link.ID, "deleted-reader", now); !errors.Is(err, ErrGiftUnavailable) {
			t.Fatal(err)
		}
		refund := event
		refund.EventID = "refund-" + event.EventID
		refund.Kind = OpenAccessReversed
		refund.ReversesEventID = event.EventID
		refund.AccessAction = "revoke"
		refund.AccessStartsAt = time.Time{}
		refund.AccessEndsAt = time.Time{}
		if err = store.ApplyMembershipEvent(ctx, refund); err != nil {
			t.Fatal(err)
		}
		a, err := store.MemberGiftAllowance(ctx, "owner", now)
		if err != nil || a.Eligible {
			t.Fatal("refunded membership eligible", a, err)
		}
		if _, err = store.ClaimGiftRead(ctx, link.ID, "after-refund", now); !errors.Is(err, ErrGiftExhausted) {
			t.Fatal(err)
		}
		if err = store.BeginAccountDeletion(ctx, "import", "account-deleted:import", now); err != nil {
			t.Fatal(err)
		}
		a, err = store.MemberGiftAllowance(ctx, "import", now)
		if err != nil || a.Eligible {
			t.Fatal("deleted owner eligible", a, err)
		}
	})
}

func TestMemberGiftSharingHTTP(t *testing.T) {
	ctx := context.Background()
	p := testPublication()
	p.Access = AccessMembers
	p.PublicAt = nil
	store := NewMemoryStore(p)
	now := time.Now().UTC()
	memberGiftMembership(t, store, "owner", openAccessAnnualProduct, now.Add(-time.Minute), now.AddDate(1, 0, 0))
	s := NewServer(ServerConfig{DemoMode: true, LegacyCheckoutDisabled: true, BaseURL: "https://insider.example.test", TrackingSecret: []byte("member-gifts-test")}, store, log.New(io.Discard, "", 0))
	owner, csrf := giftSession(t, s, "owner")
	other, otherCSRF := giftSession(t, s, "other")
	for _, path := range []string{"/p/" + p.Slug, "/p/" + p.Slug + "/share", "/account"} {
		w := giftRequest(s, "GET", path, owner, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "21 free reads left this month") {
			t.Fatal(path, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("private balance cached")
		}
	}
	if links, _ := store.GiftLinksByPerson(ctx, "owner"); len(links) != 0 {
		t.Fatal("GET created link")
	}
	path := "/p/" + p.Slug + "/gifts/link"
	for _, test := range []struct {
		cookie *http.Cookie
		values url.Values
		code   int
	}{{nil, nil, 401}, {owner, nil, 400}, {other, url.Values{"csrf": {"wrong"}}, 400}, {other, url.Values{"csrf": {otherCSRF}}, 409}} {
		if w := giftRequest(s, "POST", path, test.cookie, test.values); w.Code != test.code {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	request := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(url.Values{"csrf": {csrf}}.Encode()))
		r.AddCookie(owner)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		return w
	}
	w := request()
	var result struct{ URL string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !strings.Contains(result.URL, "/g/") {
		t.Fatal(w.Code, w.Body.String())
	}
	if again := request(); again.Body.String() != w.Body.String() {
		t.Fatal("copy replaced link")
	}
	a, _ := store.MemberGiftAllowance(ctx, "owner", now)
	if a.Remaining != 21 {
		t.Fatal("copy consumed allowance", a)
	}
	for _, cookie := range []*http.Cookie{nil, other} {
		w := giftRequest(s, "GET", "/p/"+p.Slug, cookie, nil)
		if strings.Contains(w.Body.String(), result.URL) || strings.Contains(w.Body.String(), "21 free reads left") {
			t.Fatal("leaked member balance/link")
		}
	}
	u, _ := url.Parse(result.URL)
	w = giftRequest(s, "GET", u.Path, nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Sign in to claim a free read") {
		t.Fatal(w.Code, w.Body.String())
	}
	recipient, recipientCSRF := giftSession(t, s, "recipient")
	w = giftRequest(s, "POST", u.Path+"/claim", recipient, url.Values{"csrf": {recipientCSRF}})
	if w.Code != 303 || w.Header().Get("Location") != "/p/"+p.Slug {
		t.Fatal(w.Code, w.Body.String())
	}
	a, _ = store.MemberGiftAllowance(ctx, "owner", now)
	if a.Remaining != 20 {
		t.Fatal(a)
	}
	w = giftRequest(s, "GET", "/account", owner, nil)
	if !strings.Contains(w.Body.String(), "20 free reads left this month") || !strings.Contains(w.Body.String(), "1 included read claimed") {
		t.Fatal(w.Body.String())
	}
	links, _ := store.GiftLinksByPerson(ctx, "owner")
	for i := 0; i < 20; i++ {
		if ok, err := store.ClaimGiftRead(ctx, links[0].ID, fmt.Sprintf("exhaust-%d", i), now); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	w = giftRequest(s, "GET", "/p/"+p.Slug, owner, nil)
	if !strings.Contains(w.Body.String(), "0 free reads left this month") || strings.Contains(w.Body.String(), "Copy gift link") {
		t.Fatal("exhausted allowance offered another free read", w.Body.String())
	}
	if w = request(); w.Code != 409 {
		t.Fatal("exhausted allowance created a link", w.Code)
	}
	w = giftRequest(s, "GET", u.Path, other, nil)
	if !strings.Contains(w.Body.String(), "All gift reads have been claimed.") || strings.Contains(w.Body.String(), "Claim a free read →") {
		t.Fatal("exhausted recipient flow", w.Body.String())
	}
}
