package insider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestOpenAccessTargetUsesTenAnnualsOrOneThousandArticleUnlocks(t *testing.T) {
	tests := []struct {
		name          string
		article, cost int64
		want          int64
	}{
		{name: "launch prices", article: 210, want: 210_000},
		{name: "higher article price", article: 500, want: 500_000},
		{name: "production cost plus 25 percent", article: 210, cost: 200_000, want: 250_000},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := CalculateOpenAccessTarget(test.article, test.cost)
			if err != nil || got != test.want {
				t.Fatalf("target = %d, %v; want %d", got, err, test.want)
			}
		})
	}
	if DefaultArticleUnlockCents != 210 || OpenAccessArticleMultiplier != 1_000 {
		t.Fatalf("launch article contribution = %d x %d", DefaultArticleUnlockCents, OpenAccessArticleMultiplier)
	}
}

func TestOpenAccessCampaignUnlocksAtomicallyAndNeverRelocks(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	publication.PublicAt = nil
	store := NewMemoryStore(publication)
	campaign, err := NewOpenAccessCampaign(publication.ID, DefaultArticleUnlockCents, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigureOpenAccessCampaign(context.Background(), publication.ID, campaign); err != nil {
		t.Fatal(err)
	}
	var first OpenAccessContributionEvent
	for index := 1; index <= 10; index++ {
		personID := "reader-" + FormatUSD(int64(index))
		startsAt := time.Now().UTC()
		event := OpenAccessContributionEvent{
			EventID: "membership-event-" + personID, PublicationID: publication.ID,
			Kind: OpenAccessSettled, Source: OpenAccessAnnualMembership,
			SourceReference: "order-" + personID, PersonID: personID,
			AmountCents: AnnualMembershipCents, OccurredAt: startsAt,
			AccessStartsAt: startsAt, AccessEndsAt: startsAt.AddDate(1, 0, 0),
		}
		if index <= 2 {
			event.PublicCredit = &PublicAccessCredit{PersonID: personID, Name: "Reader " + FormatUSD(int64(index)), ProfileURL: "https://btcpp.dev/whois/" + personID}
		}
		if index == 1 {
			first = event
		}
		current, unlocked, applyErr := store.ApplyOpenAccessEvent(context.Background(), event)
		if applyErr != nil {
			t.Fatal(applyErr)
		}
		if unlocked != (index == 10) {
			t.Fatalf("contribution %d unlocked = %v", index, unlocked)
		}
		if current.FundedCents != int64(index)*AnnualMembershipCents {
			t.Fatalf("contribution %d funded = %d", index, current.FundedCents)
		}
	}

	opened, err := store.GetByID(context.Background(), publication.ID)
	if err != nil || opened.Access != AccessPublic || opened.PublicAccessContributorCount != 10 || len(opened.PublicAccessCredits) != 2 {
		t.Fatalf("opened publication = %#v, %v", opened, err)
	}
	if opened.AccessLabel(time.Now().UTC()) != "Open access · Funded by 10 readers" {
		t.Fatalf("access label = %q", opened.AccessLabel(time.Now().UTC()))
	}

	// A provider replay is a no-op, while a conflicting reuse of the event ID
	// is rejected without changing the campaign.
	if _, unlocked, err := store.ApplyOpenAccessEvent(context.Background(), first); err != nil || unlocked {
		t.Fatalf("idempotent replay = unlocked %v, %v", unlocked, err)
	}
	conflict := first
	conflict.SourceReference = "another-order"
	if _, _, err := store.ApplyOpenAccessEvent(context.Background(), conflict); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("conflicting replay = %v", err)
	}

	// Reversals preserve the public URL and the contributor snapshot used at
	// the moment of release.
	_, _, err = store.ApplyOpenAccessEvent(context.Background(), OpenAccessContributionEvent{
		EventID: "reversal-1", PublicationID: publication.ID, Kind: OpenAccessReversed,
		Source: first.Source, SourceReference: first.SourceReference, PersonID: first.PersonID,
		AmountCents: first.AmountCents, ReversesEventID: first.EventID, OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	opened, _ = store.GetByID(context.Background(), publication.ID)
	if opened.Access != AccessPublic || opened.PublicAccessContributorCount != 10 {
		t.Fatalf("reversal re-locked or rewrote the public release: %#v", opened)
	}

	// A late settlement extends the historical contributor roll without
	// erasing the contributor whose refund happened after public release.
	lateCredit := &PublicAccessCredit{PersonID: "reader-late", Name: "Late Reader"}
	current, unlocked, err := store.ApplyOpenAccessEvent(context.Background(), OpenAccessContributionEvent{
		EventID: "late-after-reversal", PublicationID: publication.ID, Kind: OpenAccessSettled,
		Source: OpenAccessArticleUnlock, SourceReference: "late-after-reversal-order", PersonID: lateCredit.PersonID,
		AmountCents: DefaultArticleUnlockCents, PublicCredit: lateCredit, OccurredAt: time.Now().UTC(),
	})
	if err != nil || unlocked || current.ContributorCount != 11 || len(current.NamedContributors) != 3 {
		t.Fatalf("late settlement after reversal = %#v, unlocked %v, %v", current, unlocked, err)
	}
	opened, _ = store.GetByID(context.Background(), publication.ID)
	if opened.PublicAccessContributorCount != 11 || len(opened.PublicAccessCredits) != 3 {
		t.Fatalf("late settlement rewrote historical contributor roll: %#v", opened)
	}
}

func TestOpenAccessAcceptsSettlementAlreadyInFlightAfterUnlock(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	store := NewMemoryStore(publication)
	campaign, _ := NewOpenAccessCampaign(publication.ID, DefaultArticleUnlockCents, 0)
	if err := store.ConfigureOpenAccessCampaign(context.Background(), publication.ID, campaign); err != nil {
		t.Fatal(err)
	}
	_, unlocked, err := store.ApplyOpenAccessEvent(context.Background(), OpenAccessContributionEvent{
		EventID: "full-release", PublicationID: publication.ID, Kind: OpenAccessSettled,
		Source: OpenAccessDirectFunding, SourceReference: "full-order", PersonID: "reader-one",
		AmountCents: campaign.TargetCents, OccurredAt: time.Now().UTC(),
	})
	if err != nil || !unlocked {
		t.Fatalf("full release = %v, %v", unlocked, err)
	}
	credit := &PublicAccessCredit{PersonID: "reader-two", Name: "Late Reader"}
	current, unlocked, err := store.ApplyOpenAccessEvent(context.Background(), OpenAccessContributionEvent{
		EventID: "late-article", PublicationID: publication.ID, Kind: OpenAccessSettled,
		Source: OpenAccessArticleUnlock, SourceReference: "late-order", PersonID: credit.PersonID,
		AmountCents: DefaultArticleUnlockCents, PublicCredit: credit, OccurredAt: time.Now().UTC(),
	})
	if err != nil || unlocked || current.FundedCents != campaign.TargetCents+DefaultArticleUnlockCents || current.ContributorCount != 2 {
		t.Fatalf("late settlement = %#v, unlocked %v, %v", current, unlocked, err)
	}
}

func TestOpenAccessCheckoutUsesServerSelectedArticlePriceAndIdentity(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	store := NewMemoryStore(publication)
	campaign, _ := NewOpenAccessCampaign(publication.ID, DefaultArticleUnlockCents, 0)
	if err := store.ConfigureOpenAccessCampaign(context.Background(), publication.ID, campaign); err != nil {
		t.Fatal(err)
	}
	var received openAccessCheckoutRequest
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer commerce-secret" || r.Header.Get("Idempotency-Key") != "request-21" {
			t.Errorf("commerce headers = %#v", r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"checkout_url":"https://btcpp.dev/checkout/order-21"}`)
	}))
	defer commerce.Close()
	server := NewServer(ServerConfig{
		BaseURL: "https://insider.btcpp.dev", BitcoinPlusPlus: "https://btcpp.dev",
		CommerceCheckoutEndpoint: commerce.URL, CommerceToken: "commerce-secret",
	}, store, log.New(io.Discard, "", 0))
	user := &User{Author: Author{PersonID: "person-21", PublicID: "alice", Name: "Alice", ProfileURL: "https://btcpp.dev/whois/alice"}}
	cookieRecorder := httptest.NewRecorder()
	server.sessions.Create(cookieRecorder, user)
	cookie := cookieRecorder.Result().Cookies()[0]
	csrfRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	csrfRequest.AddCookie(cookie)
	_, csrf := server.sessions.Current(csrfRequest)
	form := url.Values{
		"csrf": {csrf}, "request_id": {"request-21"}, "kind": {"article_unlock"},
		"public_attribution": {"yes"}, "amount_cents": {"1"}, "payment_provider": {"stripe"},
		"quote_expires_at": {time.Now().UTC().Add(commerceQuoteTTL).Format(time.RFC3339)},
	}
	request := httptest.NewRequest(http.MethodPost, "/p/"+publication.Slug+"/open-access/checkout", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "https://btcpp.dev/checkout/order-21" {
		t.Fatalf("checkout response = %d %q: %s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	if received.AmountCents != 210 || received.ProductCode != openAccessArticleProduct || received.ResourceID != publication.ID || received.PersonID != user.PersonID {
		t.Fatalf("checkout payload = %#v", received)
	}
	if received.PaymentProvider != "stripe" || received.QuoteExpiresAt.IsZero() {
		t.Fatalf("payment selection = %#v", received)
	}
	if received.PublicCredit == nil || received.PublicCredit.Name != "Alice" || received.PublicCredit.PersonID != user.PersonID {
		t.Fatalf("public credit = %#v", received.PublicCredit)
	}
}

func TestStandaloneArticleCheckoutDoesNotRequireReleaseCampaign(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	store := NewMemoryStore(publication)
	var received openAccessCheckoutRequest
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, `{"checkout_url":"https://checkout.example.test/article"}`)
	}))
	defer commerce.Close()
	server := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev", CommerceCheckoutEndpoint: commerce.URL, CommerceToken: "secret"}, store, log.New(io.Discard, "", 0))
	user := &User{Author: Author{PersonID: "reader-one", Name: "Reader"}}
	cookieRecorder := httptest.NewRecorder()
	server.sessions.Create(cookieRecorder, user)
	cookie := cookieRecorder.Result().Cookies()[0]
	csrfRequest := httptest.NewRequest(http.MethodGet, "/", nil)
	csrfRequest.AddCookie(cookie)
	_, csrf := server.sessions.Current(csrfRequest)
	form := url.Values{
		"csrf": {csrf}, "request_id": {"article-purchase-request-one"}, "payment_provider": {"opennode"},
		"quote_expires_at": {time.Now().UTC().Add(commerceQuoteTTL).Format(time.RFC3339)},
	}
	request := httptest.NewRequest(http.MethodPost, "/p/"+publication.Slug+"/purchase", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "https://checkout.example.test/article" {
		t.Fatalf("article checkout = %d %q: %s", response.Code, response.Header().Get("Location"), response.Body.String())
	}
	if received.ProductCode != openAccessArticleProduct || received.ResourceID != publication.ID || received.ContributionPublicationID != "" || received.AmountCents != DefaultArticleUnlockCents || received.PaymentProvider != "opennode" {
		t.Fatalf("standalone article request = %#v", received)
	}
}

func TestOpenAccessFulfillmentRequiresServiceAuthAndOpensPublication(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	store := NewMemoryStore(publication)
	campaign, _ := NewOpenAccessCampaign(publication.ID, DefaultArticleUnlockCents, 0)
	if err := store.ConfigureOpenAccessCampaign(context.Background(), publication.ID, campaign); err != nil {
		t.Fatal(err)
	}
	mailer := testReceiptMailer(t)
	defer mailer.Close()
	server := NewServer(ServerConfig{CommerceFulfillmentToken: "fulfillment-secret", MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com", MailerSecret: "mail-secret", MailerEndpoint: mailer.URL}, store, log.New(io.Discard, "", 0))
	payload := openAccessFulfillmentPayload{
		EventID: "settlement-1", EventKind: OpenAccessSettled, ProductCode: openAccessReleaseProduct,
		ResourceID: publication.ID, ContributionPublicationID: publication.ID, SourceReference: "order-item-1",
		OrderPublicID: "order-public-1", PersonID: "reader-1", BuyerEmail: "reader@example.test",
		Description: "Open this article for everyone", Provider: "stripe", ProviderReference: "cs_1",
		MerchantName: "bitcoin++ Test Merchant", AmountCents: campaign.TargetCents, Currency: "USD",
		QuotedAt: time.Now().UTC().Add(-time.Minute), OccurredAt: time.Now().UTC(),
	}
	body, _ := json.Marshal(payload)
	unauthorized := httptest.NewRecorder()
	unauthorizedRequest := httptest.NewRequest(http.MethodPost, "/api/internal/commerce/open-access", strings.NewReader(string(body)))
	unauthorizedRequest.Header.Set("Content-Type", "application/json")
	server.Routes().ServeHTTP(unauthorized, unauthorizedRequest)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized fulfillment = %d", unauthorized.Code)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/internal/commerce/open-access", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer fulfillment-secret")
	request.Header.Set("Idempotency-Key", payload.EventID)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"unlocked":true`) {
		t.Fatalf("fulfillment = %d: %s", response.Code, response.Body.String())
	}
	server.processTransactionalEmails(context.Background(), 10)
	opened, _ := store.GetByID(context.Background(), publication.ID)
	if opened.Access != AccessPublic {
		t.Fatalf("settled release access = %q", opened.Access)
	}
}

func TestArticleSettlementCreatesLocalReaderGrant(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	publication.Markdown = "## Preview\n\n" + strings.Repeat("opening-word ", 100) + "purchased-secret"
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	store := NewMemoryStore(publication)
	campaign, _ := NewOpenAccessCampaign(publication.ID, DefaultArticleUnlockCents, 0)
	if err := store.ConfigureOpenAccessCampaign(context.Background(), publication.ID, campaign); err != nil {
		t.Fatal(err)
	}
	mailer := testReceiptMailer(t)
	defer mailer.Close()
	server := NewServer(ServerConfig{
		BaseURL: "https://insider.btcpp.dev", BitcoinPlusPlus: "https://btcpp.dev",
		CommerceFulfillmentToken: "fulfillment-secret", MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com", MailerSecret: "mail-secret", MailerEndpoint: mailer.URL,
	}, store, log.New(io.Discard, "", 0))
	user := &User{Author: Author{PersonID: "reader-21", Name: "Reader"}}
	cookieRecorder := httptest.NewRecorder()
	server.sessions.Create(cookieRecorder, user)
	cookie := cookieRecorder.Result().Cookies()[0]

	beforeRequest := httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug, nil)
	beforeRequest.AddCookie(cookie)
	before := httptest.NewRecorder()
	server.Routes().ServeHTTP(before, beforeRequest)
	if strings.Contains(before.Body.String(), "purchased-secret") {
		t.Fatal("article was readable before its grant")
	}

	payload := openAccessFulfillmentPayload{
		EventID: "article-settlement-1", EventKind: OpenAccessSettled, ProductCode: openAccessArticleProduct,
		ResourceID: publication.ID, ContributionPublicationID: publication.ID, SourceReference: "article-order-item-1",
		OrderPublicID: "order-public-2", PersonID: user.PersonID, BuyerEmail: "reader@example.test",
		Description: "bitcoin++ Insider article unlock", Provider: "opennode", ProviderReference: "charge-2",
		MerchantName: "bitcoin++ Test Merchant", AmountCents: DefaultArticleUnlockCents, SettledSats: 210,
		Currency: "USD", QuotedAt: time.Now().UTC().Add(-time.Minute), OccurredAt: time.Now().UTC(),
	}
	body, _ := json.Marshal(payload)
	fulfillmentRequest := httptest.NewRequest(http.MethodPost, "/api/internal/commerce/open-access", strings.NewReader(string(body)))
	fulfillmentRequest.Header.Set("Content-Type", "application/json")
	fulfillmentRequest.Header.Set("Authorization", "Bearer fulfillment-secret")
	fulfillmentRequest.Header.Set("Idempotency-Key", payload.EventID)
	fulfillment := httptest.NewRecorder()
	server.Routes().ServeHTTP(fulfillment, fulfillmentRequest)
	if fulfillment.Code != http.StatusOK {
		t.Fatalf("article fulfillment = %d: %s", fulfillment.Code, fulfillment.Body.String())
	}
	server.processTransactionalEmails(context.Background(), 10)
	stillProtected, _ := store.GetByID(context.Background(), publication.ID)
	if stillProtected.Access != AccessMembers {
		t.Fatal("one article purchase incorrectly made the article public")
	}

	afterRequest := httptest.NewRequest(http.MethodGet, "/p/"+publication.Slug, nil)
	afterRequest.AddCookie(cookie)
	after := httptest.NewRecorder()
	server.Routes().ServeHTTP(after, afterRequest)
	if after.Code != http.StatusOK || !strings.Contains(after.Body.String(), "purchased-secret") || strings.Contains(after.Body.String(), `class="member-preview"`) {
		t.Fatalf("purchased article was not unlocked: %d %s", after.Code, after.Body.String())
	}
}

func TestMembershipReversalCreatesLinkedAdjustmentReceipt(t *testing.T) {
	for _, provider := range []string{"stripe", "opennode"} {
		for _, action := range []string{"retain", "revoke"} {
			t.Run(provider+"/"+action, func(t *testing.T) {
				store := NewMemoryStore()
				sent := make(chan directMailerJob, 2)
				mailer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var message directMailerJob
					if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
						t.Errorf("decode transactional email: %v", err)
					}
					sent <- message
					_, _ = w.Write([]byte(`{"success":true,"code":200}`))
				}))
				defer mailer.Close()
				server := NewServer(ServerConfig{CommerceFulfillmentToken: "fulfillment-secret", MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com", MailerSecret: "mail-secret", MailerEndpoint: mailer.URL}, store, log.New(io.Discard, "", 0))
				now := time.Date(2026, time.September, 14, 19, 0, 0, 0, time.UTC)
				settlement := openAccessFulfillmentPayload{
					EventID: "stripe:settlement-one", EventKind: OpenAccessSettled, ProductCode: monthlyMembershipProduct,
					SourceReference: "service-purchase:membership-one", OrderPublicID: "order-membership-one",
					PersonID: "reader-membership-one", BuyerEmail: "reader@example.test", Description: "bitcoin++ Insider one-month membership",
					Provider: provider, ProviderReference: "pi_membership_one", MerchantName: "bitcoin++ Test Merchant",
					AmountCents: MonthlyMembershipCents + 175, TaxCents: 175, Currency: "USD", QuotedAt: now.Add(-time.Minute), OccurredAt: now,
					AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0),
				}
				if provider == "opennode" {
					settlement.SettledSats = 21000
				}
				postFulfillment := func(payload openAccessFulfillmentPayload) *httptest.ResponseRecorder {
					body, _ := json.Marshal(payload)
					request := httptest.NewRequest(http.MethodPost, "/api/internal/commerce/open-access", strings.NewReader(string(body)))
					request.Header.Set("Content-Type", "application/json")
					request.Header.Set("Authorization", "Bearer fulfillment-secret")
					request.Header.Set("Idempotency-Key", payload.EventID)
					response := httptest.NewRecorder()
					server.Routes().ServeHTTP(response, request)
					return response
				}
				if response := postFulfillment(settlement); response.Code != http.StatusOK {
					t.Fatalf("settlement = %d: %s", response.Code, response.Body.String())
				}
				server.processTransactionalEmails(context.Background(), 10)
				reversal := settlement
				reversal.EventID = "stripe:refund-event-one"
				reversal.EventKind = OpenAccessReversed
				reversal.AccessAction = action
				if provider == "opennode" {
					reversal.AdjustmentAmountSatoshis = 7000
				}
				reversal.ReversesEventID = settlement.EventID
				reversal.AdjustmentReference = "re_membership_one"
				reversal.AdjustmentAmountCents = 700
				reversal.AdjustmentReason = "requested_by_customer"
				reversal.OccurredAt = now.Add(24 * time.Hour)
				reversal.AccessStartsAt = time.Time{}
				reversal.AccessEndsAt = time.Time{}
				if response := postFulfillment(reversal); response.Code != http.StatusOK {
					t.Fatalf("reversal = %d: %s", response.Code, response.Body.String())
				}
				server.processTransactionalEmails(context.Background(), 10)
				if active, err := store.HasMembershipAccess(context.Background(), settlement.PersonID, now.Add(48*time.Hour)); err != nil || active != (action == "retain") {
					t.Fatalf("reversed membership access = %v, %v", active, err)
				}
				receipts, err := store.ReceiptsByPerson(context.Background(), settlement.PersonID)
				if err != nil || len(receipts) != 1 || len(receipts[0].Adjustments) != 1 || receipts[0].NetPaidCents() != 1_575 || receipts[0].TaxCents != 175 {
					t.Fatalf("adjusted membership receipt = %#v, %v", receipts, err)
				}
				first, second := <-sent, <-sent
				if !strings.HasPrefix(first.JobKey, "insider:insider-receipt:") || !strings.HasPrefix(second.JobKey, "insider:insider-receipt-adjustment:") ||
					!strings.Contains(second.Subject, receipts[0].Adjustments[0].AdjustmentNumber) || !strings.Contains(second.Text, "Remaining paid total: $15.75") {
					t.Fatalf("transactional messages = %#v, %#v", first, second)
				}
				if strings.Contains(second.HTML, "/o/") || strings.Contains(second.HTML, "open.gif") {
					t.Fatal("transactional adjustment included an editorial open tracker")
				}
				if provider == "opennode" {
					if receipts[0].Adjustments[0].AmountSatoshis != 7000 || !strings.Contains(second.Text, "Bitcoin refunded: 7000 sats") || !strings.Contains(second.HTML, "7000 sats") {
						t.Fatal("Bitcoin refund amount lost", second)
					}
					cookie := httptest.NewRecorder()
					server.sessions.Create(cookie, &User{Author: Author{PersonID: settlement.PersonID, Name: "Reader"}})
					request := httptest.NewRequest(http.MethodGet, "/account/receipts/"+receipts[0].ID, nil)
					request.AddCookie(cookie.Result().Cookies()[0])
					response := httptest.NewRecorder()
					server.Routes().ServeHTTP(response, request)
					if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Bitcoin refunded: 7000 sats") {
						t.Fatal("Bitcoin adjustment absent from account receipt", response.Code, response.Body.String())
					}
					changed := reversal
					changed.AdjustmentAmountSatoshis++
					if response := postFulfillment(changed); response.Code == http.StatusOK {
						t.Fatal("changed Bitcoin refund replay accepted")
					}
				}
			})
		}
	}
}

func testReceiptMailer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request directMailerJob
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode receipt email: %v", err)
		}
		if !strings.HasPrefix(request.JobKey, "insider:insider-receipt:") || !strings.HasPrefix(request.Subject, "Your bitcoin++ Insider receipt") {
			t.Errorf("receipt request = %#v", request)
		}
		if strings.Contains(request.HTML, "/o/") || strings.Contains(request.HTML, "open.gif") {
			t.Errorf("transactional receipt included an editorial open tracker")
		}
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
}
