package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTipFundingSettlementUnlockAndRefund(t *testing.T) {
	giftStoreCases(t, func(t *testing.T, store Store, p *Publication) {
		ctx := context.Background()
		campaign, _ := NewOpenAccessCampaign(p.ID, DefaultArticleUnlockCents, 0)
		if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, campaign); err != nil {
			t.Fatal(err)
		}
		server := NewServer(ServerConfig{CommerceFulfillmentToken: "funding-test"}, store, log.New(io.Discard, "", 0))
		post := func(event openAccessFulfillmentPayload, auth string) *httptest.ResponseRecorder {
			body, _ := json.Marshal(event)
			r := httptest.NewRequest(http.MethodPost, "/api/internal/commerce/open-access", strings.NewReader(string(body)))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", auth)
			r.Header.Set("Idempotency-Key", event.EventID)
			w := httptest.NewRecorder()
			server.Routes().ServeHTTP(w, r)
			return w
		}
		event := func(cents int64) openAccessFulfillmentPayload {
			id := randomUUID()
			now := time.Now().UTC().Truncate(time.Microsecond)
			return openAccessFulfillmentPayload{EventID: "opennode:tip:" + id + ":settled", EventKind: OpenAccessSettled, ProductCode: tipFundingProduct, ResourceID: p.ID, ContributionPublicationID: p.ID, SourceReference: "insider-tip:" + id, Provider: "opennode", ProviderReference: randomUUID(), AmountCents: cents, SettledSats: 2100, Currency: "USD", QuotedAt: now.Add(-time.Minute), OccurredAt: now}
		}
		small := event(210)
		small.PersonID = randomUUID()
		if w := post(small, ""); w.Code != http.StatusUnauthorized {
			t.Fatal("unauthenticated funding", w.Code)
		}
		for _, change := range []func(*openAccessFulfillmentPayload){
			func(e *openAccessFulfillmentPayload) { e.Provider = "stripe" },
			func(e *openAccessFulfillmentPayload) { e.AmountCents = -1 },
			func(e *openAccessFulfillmentPayload) { e.ResourceID = randomUUID() },
			func(e *openAccessFulfillmentPayload) { e.AccessAction = "grant" },
			func(e *openAccessFulfillmentPayload) { e.BuyerEmail = "private@example.test" },
			func(e *openAccessFulfillmentPayload) { e.QuotedAt = e.OccurredAt.Add(time.Minute) },
		} {
			bad := small
			change(&bad)
			if w := post(bad, "Bearer funding-test"); w.Code != 400 {
				t.Fatal("invalid tip accepted", w.Code, w.Body.String())
			}
		}
		for i := 0; i < 2; i++ {
			if w := post(small, "Bearer funding-test"); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
		}
		got, _ := store.OpenAccessCampaign(ctx, p.ID)
		if got.FundedCents != 210 || got.State != "funding" {
			t.Fatal("small tip double counted/unlocked", got)
		}
		if access, err := store.HasPaidAccess(ctx, small.PersonID, p.ID, time.Now()); err != nil || access {
			t.Fatal("tip granted personal access", access, err)
		}
		// A sub-cent anonymous tip remains a valid ledger event without inventing cents.
		zero := event(0)
		if w := post(zero, "Bearer funding-test"); w.Code != 200 {
			t.Fatal("zero-cent tip", w.Code, w.Body.String())
		}
		conflict := small
		conflict.AmountCents++
		if w := post(conflict, "Bearer funding-test"); w.Code != 409 {
			t.Fatal("conflicting replay accepted", w.Code)
		}
		remaining := event(campaign.TargetCents - 210)
		if w := post(remaining, "Bearer funding-test"); w.Code != 200 || !strings.Contains(w.Body.String(), `"unlocked":true`) {
			t.Fatal("anonymous tip did not unlock", w.Code, w.Body.String())
		}
		opened, _ := store.GetByID(ctx, p.ID)
		if opened.Access != AccessPublic {
			t.Fatal("goal did not open article")
		}
		late := event(500)
		if w := post(late, "Bearer funding-test"); w.Code != 200 {
			t.Fatal("late contribution rejected", w.Code, w.Body.String())
		}
		got, _ = store.OpenAccessCampaign(ctx, p.ID)
		if got.FundedCents != campaign.TargetCents+500 || got.ProgressPercent() != 100 {
			t.Fatal("overfunding not recorded/capped", got)
		}
		reversal := remaining
		reversal.EventID = strings.TrimSuffix(remaining.EventID, "settled") + "reversed"
		reversal.EventKind = OpenAccessReversed
		reversal.ReversesEventID = remaining.EventID
		reversal.OccurredAt = time.Now().UTC().Truncate(time.Microsecond)
		for i := 0; i < 2; i++ {
			if w := post(reversal, "Bearer funding-test"); w.Code != 200 {
				t.Fatal("reversal", w.Code, w.Body.String())
			}
		}
		got, _ = store.OpenAccessCampaign(ctx, p.ID)
		opened, _ = store.GetByID(ctx, p.ID)
		if got.FundedCents != 710 || got.State != "unlocked" || opened.Access != AccessPublic {
			t.Fatal("refund double applied/relocked article", got, opened.Access)
		}
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/articles/"+p.Slug+"/funding", nil))
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), `"funded_cents":710`) || strings.Contains(w.Body.String(), small.PersonID) {
			t.Fatal("public progress response", w.Code, w.Body.String())
		}
	})
}

func TestTipFundingMergedArticleControls(t *testing.T) {
	for _, reached := range []bool{false, true} {
		for _, signedIn := range []bool{false, true} {
			p := testPublication()
			p.Access, p.PublicAt = AccessMembers, nil
			p.Authors = []Author{{PersonID: randomUUID(), Name: "Test author"}}
			store := NewMemoryStore(p)
			ctx := context.Background()
			campaign, _ := NewOpenAccessCampaign(p.ID, DefaultArticleUnlockCents, 0)
			if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, campaign); err != nil {
				t.Fatal(err)
			}
			if reached {
				_, _, err := store.ApplyOpenAccessEvent(ctx, OpenAccessContributionEvent{EventID: "tip", PublicationID: p.ID, Kind: OpenAccessSettled, Source: OpenAccessLightningTip, SourceReference: "test-tip", AmountCents: campaign.TargetCents, OccurredAt: time.Now()})
				if err != nil {
					t.Fatal(err)
				}
			}
			server := NewServer(ServerConfig{DemoMode: true, TipEndpoint: "https://unused.example.test", TipToken: "test"}, store, log.New(io.Discard, "", 0))
			w := httptest.NewRecorder()
			request := httptest.NewRequest("GET", "/p/"+p.Slug, nil)
			if signedIn {
				login := httptest.NewRecorder()
				server.sessions.Create(login, &User{Author: Author{PersonID: randomUUID()}})
				request.AddCookie(login.Result().Cookies()[0])
			}
			server.Routes().ServeHTTP(w, request)
			html := w.Body.String()
			if !reached && !signedIn {
				if w.Code != 200 || strings.Contains(html, `data-testid="article-tip-widget"`) || strings.Contains(html, `data-tip-open`) || strings.Contains(html, "Or contribute toward opening") {
					t.Fatal("signed-out preview exposes contribution controls", w.Code)
				}
				if !strings.Contains(html, "Unlock this article") || !strings.Contains(html, "Sign in to read") || !strings.Contains(html, "Explore membership") || !strings.Contains(html, "Public access funding") {
					t.Fatal("signed-out preview lost its reading options or funding progress")
				}
				continue
			}
			if w.Code != 200 || strings.Count(html, `data-testid="article-tip-widget"`) != 1 || strings.Count(html, `id="tip-dialog"`) != 1 || strings.Contains(html, `class="article-support"`) {
				t.Fatal("campaign has duplicate/missing support controls", w.Code)
			}
			if !strings.Contains(html, `data-tip-funding="/api/articles/`+p.Slug+`/funding"`) {
				t.Fatal("campaign support not connected to progress")
			}
			if reached && !strings.Contains(html, "⚡ Pay your part") {
				t.Fatal("completed campaign lacks contribution action")
			}
			if !reached && (!strings.Contains(html, "Unlock this article") || !strings.Contains(html, "Contribute with Lightning")) {
				t.Fatal("personal access and public contribution choices missing")
			}
		}
	}
}

func TestTipFundingRequestUsesCampaignAndSession(t *testing.T) {
	for _, signedIn := range []bool{false, true} {
		var received upstreamTipRequest
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
				t.Error(err)
			}
			cents := int64(210)
			json.NewEncoder(w).Encode(TipInvoice{ID: randomUUID(), AmountSats: 2100, Status: "unpaid", PaymentRequest: "lnbc2100n1testinvoice", ExpiresAt: time.Now().Add(20 * time.Minute), FundingAmountCents: &cents, FundingStatus: "pending"})
		}))
		server := tipTestServer(backend.URL)
		p := testPublication()
		p.Access, p.PublicAt = AccessMembers, nil
		server.store = NewMemoryStore(p)
		campaign, _ := NewOpenAccessCampaign(p.ID, DefaultArticleUnlockCents, 0)
		if err := server.store.ConfigureOpenAccessCampaign(context.Background(), p.ID, campaign); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/api/articles/"+p.Slug+"/tips", strings.NewReader(`{"amount_sats":2100}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", randomUUID())
		person := ""
		if signedIn {
			person = randomUUID()
			login := httptest.NewRecorder()
			server.sessions.Create(login, &User{Author: Author{PersonID: person}})
			r.AddCookie(login.Result().Cookies()[0])
		}
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, r)
		backend.Close()
		if w.Code != 201 || !received.Funding || received.ContributorID != person || received.PublicationID != p.ID {
			t.Fatal("campaign/session not forwarded", w.Code, w.Body.String(), received)
		}
		if !strings.Contains(w.Body.String(), `"funding_amount_cents":210`) || !strings.Contains(w.Body.String(), `"funding_status":"pending"`) {
			t.Fatal("funding metadata missing", w.Body.String())
		}
	}
}
