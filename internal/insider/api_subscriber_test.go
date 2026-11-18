package insider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func subscriberAPITestServer(t *testing.T, store Store) (*Server, *testAPIIdentity) {
	s, identity := newAPITestServer(t, store)
	identity.mu.Lock()
	identity.tokens["subscriber"] = apiPrincipal{ID: "reader", Name: "Reader", Scopes: []string{apiSubscriberRead, apiSubscriberWrite}}
	identity.tokens["subscriber-read"] = apiPrincipal{ID: "reader", Name: "Reader", Scopes: []string{apiSubscriberRead}}
	identity.tokens["subscriber-write"] = apiPrincipal{ID: "reader", Name: "Reader", Scopes: []string{apiSubscriberWrite}}
	identity.tokens["other-subscriber"] = apiPrincipal{ID: "other-reader", Name: "Other reader", Roles: []string{"insider-editor"}, Scopes: []string{apiSubscriberRead, apiSubscriberWrite}}
	identity.mu.Unlock()
	return s, identity
}

func decodeSubscriberAPI[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if w.Code != status {
		t.Fatalf("got %d want %d: %s", w.Code, status, w.Body.String())
	}
	var response struct{ Data T }
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}

func TestSubscriberAPIScopesAndOwnership(t *testing.T) {
	store := NewMemoryStore()
	s, identity := subscriberAPITestServer(t, store)
	for _, path := range []string{"/api/v1/me/subscription", "/api/v1/me/preferences", "/api/v1/me/receipts"} {
		for _, token := range []string{"", "reporter", "editor", "subscriber-write"} {
			expected := 403
			if token == "" {
				expected = 401
			}
			if w := apiTestRequest(t, s, token, "GET", path, "", ""); w.Code != expected {
				t.Fatalf("%s %s: %d", token, path, w.Code)
			}
		}
		if w := apiTestRequest(t, s, "subscriber", "GET", path+"?person_id=other-reader", "", ""); w.Code != 400 {
			t.Fatal("accepted account selector")
		}
	}
	for _, path := range []string{"/api/v1/publications", "/api/v1/me"} {
		if w := apiTestRequest(t, s, "subscriber", "GET", path, "", ""); w.Code != 403 {
			t.Fatal("subscriber gained editorial access")
		}
	}
	for _, mutation := range []struct{ method, path string }{
		{"PATCH", "/api/v1/me/preferences"}, {"POST", "/api/v1/me/subscription/cancel"},
	} {
		if w := apiTestRequest(t, s, "subscriber-read", mutation.method, mutation.path, "{}", ""); w.Code != 403 {
			t.Fatal("read-only subscriber token allowed mutation")
		}
	}
	cookie := httptest.NewRecorder()
	s.sessions.Create(cookie, &User{Author: Author{PersonID: "reader"}})
	req := httptest.NewRequest("GET", "/api/v1/me/subscription", nil)
	for _, c := range cookie.Result().Cookies() {
		req.AddCookie(c)
	}
	out := httptest.NewRecorder()
	s.Routes().ServeHTTP(out, req)
	if out.Code != 401 {
		t.Fatal("cookie authenticated subscriber API")
	}
	// Revocation is checked for subscribers even though they need no editorial role.
	identity.mu.Lock()
	delete(identity.tokens, "subscriber")
	identity.mu.Unlock()
	if w := apiTestRequest(t, s, "subscriber", "GET", "/api/v1/me/subscription", "", ""); w.Code != 401 {
		t.Fatal("revoked token retained access")
	}
	if err := store.BeginAccountDeletion(context.Background(), "reader", "account-deleted:reader", time.Now()); err != nil {
		t.Fatal(err)
	}
	if w := apiTestRequest(t, s, "subscriber-read", "GET", "/api/v1/me/subscription", "", ""); w.Code != 401 {
		t.Fatal("deleted account retained access")
	}
}

func TestSubscriberAPIPreferences(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			s, _ := subscriberAPITestServer(t, store)
			path := "/api/v1/me/preferences"
			if w := apiTestRequest(t, s, "subscriber", "GET", path, "", ""); w.Code != 404 {
				t.Fatal("unknown subscriber not reported")
			}
			subscriber, err := store.GetOrCreateSubscriber(context.Background(), "reader@example.test", "reader")
			if err != nil {
				t.Fatal(err)
			}
			other, err := store.GetOrCreateSubscriber(context.Background(), "other@example.test", "other-reader")
			if err != nil {
				t.Fatal(err)
			}
			get := apiTestRequest(t, s, "subscriber", "GET", path, "", "")
			view := decodeSubscriberAPI[apiPreferencesView](t, get, 200)
			version := get.Header().Get("ETag")
			if len(view.Streams) != 6 || version == "" {
				t.Fatal("missing stream metadata or version")
			}
			for _, tc := range []struct {
				body, etag string
				status     int
			}{
				{`{"streams":[{"id":"insider.deep-dives","subscribed":true}]}`, "", 428},
				{`{"streams":[{"id":"insider.deep-dives","subscribed":true}]}`, `"old"`, 412},
				{`{"person_id":"other-reader","unsubscribe_all":true}`, version, 400},
				{`{"streams":[{"id":"insider.deep-dives","subscribed":null}]}`, version, 422},
				{`{"streams":[{"id":"insider.deep-dives","subscribed":true},{"id":"insider.deep-dives","subscribed":false}]}`, version, 422},
				{`{"streams":[{"id":"insider.friday-show","delivery_mode":"weekly_digest"}]}`, version, 422},
				{`{"paused_until":"yesterday"}`, version, 422},
				{`{"unsubscribe_all":true,"streams":[{"id":"insider.deep-dives","subscribed":true}]}`, version, 422},
			} {
				w := apiTestRequest(t, s, "subscriber", "PATCH", path, tc.body, tc.etag)
				if w.Code != tc.status {
					t.Fatalf("bad preferences %s: %d %s", tc.body, w.Code, w.Body.String())
				}
			}
			w := apiTestRequest(t, s, "subscriber", "PATCH", path, `{"streams":[{"id":"insider.deep-dives","subscribed":true,"delivery_mode":"weekly_digest"}]}`, version)
			view = decodeSubscriberAPI[apiPreferencesView](t, w, 200)
			old := version
			version = w.Header().Get("ETag")
			if old == version {
				t.Fatal("preference save did not change version")
			}
			saved, _ := store.SubscriberByID(context.Background(), subscriber.ID)
			index := subscriberPreferenceIndex(saved, "insider.deep-dives")
			if saved.Preferences[index].Status != SubscriptionSubscribed || saved.Preferences[index].ConsentedAt == nil || saved.Preferences[index].Source != "subscriber-api" {
				t.Fatal("consent was not recorded")
			}
			otherSaved, _ := store.SubscriberByID(context.Background(), other.ID)
			if subscriberActivePreferenceSet(otherSaved.Preferences) {
				t.Fatal("changed another account")
			}
			body, _ := json.Marshal(map[string]any{"paused_until": time.Now().Add(24 * time.Hour).UTC()})
			w = apiTestRequest(t, s, "subscriber", "PATCH", path, string(body), version)
			view = decodeSubscriberAPI[apiPreferencesView](t, w, 200)
			version = w.Header().Get("ETag")
			if !view.Paused {
				t.Fatal("pause not applied")
			}
			w = apiTestRequest(t, s, "subscriber", "PATCH", path, `{"paused_until":null}`, version)
			view = decodeSubscriberAPI[apiPreferencesView](t, w, 200)
			version = w.Header().Get("ETag")
			if view.Paused || view.PausedUntil != nil {
				t.Fatal("resume not applied")
			}
			// Two clients using the same version cannot both overwrite preferences.
			start := make(chan struct{})
			results := make(chan int, 2)
			for _, body := range []string{`{"streams":[{"id":"insider.interviews","subscribed":true}]}`, `{"streams":[{"id":"insider.podcasts","subscribed":true}]}`} {
				go func(body string) {
					<-start
					results <- apiTestRequest(t, s, "subscriber", "PATCH", path, body, version).Code
				}(body)
			}
			close(start)
			a, b := <-results, <-results
			if !((a == 200 && b == 412) || (a == 412 && b == 200)) {
				t.Fatalf("concurrent preference saves: %d %d", a, b)
			}
			// A website update invalidates a previously fetched API snapshot.
			get = apiTestRequest(t, s, "subscriber", "GET", path, "", "")
			version = get.Header().Get("ETag")
			saved, _ = store.SubscriberByID(context.Background(), subscriber.ID)
			saved.Preferences[index].Status = SubscriptionUnsubscribed
			if err := store.SaveSubscriberPreferences(context.Background(), saved.ID, saved.Preferences, nil, "passwordless-preference-link", time.Now()); err != nil {
				t.Fatal(err)
			}
			if w := apiTestRequest(t, s, "subscriber", "PATCH", path, `{"streams":[{"id":"insider.deep-dives","subscribed":true}]}`, version); w.Code != 412 {
				t.Fatal("stale API opt-in overwrote website choice")
			}
			// Enforce account binding again at the locked save.
			saved, _ = store.SubscriberByID(context.Background(), subscriber.ID)
			if err := store.SaveSubscriberPreferencesVersioned(context.Background(), "other-reader", saved.ID, subscriberPreferenceVersion(saved), saved.Preferences, nil, "subscriber-api", time.Now()); !errors.Is(err, errPreferenceOwner) {
				t.Fatalf("storage ownership check: %v", err)
			}
			get = apiTestRequest(t, s, "subscriber", "GET", path, "", "")
			version = get.Header().Get("ETag")
			w = apiTestRequest(t, s, "subscriber", "PATCH", path, `{"unsubscribe_all":true}`, version)
			view = decodeSubscriberAPI[apiPreferencesView](t, w, 200)
			for _, p := range view.Streams {
				if p.Status != SubscriptionUnsubscribed {
					t.Fatal("unsubscribe all failed to record an explicit opt-out")
				}
			}
			if pg, ok := store.(*PostgresStore); ok {
				var count int
				if err := pg.pool.QueryRow(context.Background(), `SELECT count(*) FROM insider_directory_changes WHERE subscriber_id=$1::uuid`, subscriber.ID).Scan(&count); err != nil || count != len(NewsletterStreams()) {
					t.Fatalf("directory outbox missing: %d %v", count, err)
				}
			}
		})
	}
}

func saveSubscriberTestReceipt(t *testing.T, store Store, person, reference string, at, end time.Time) *Receipt {
	t.Helper()
	receipt := &Receipt{SourceReference: reference, OrderPublicID: "order-" + reference, PersonID: person, BuyerEmail: person + "@example.test", ProductCode: monthlyMembershipProduct, Description: "Insider monthly", Provider: "stripe", ProviderReference: "private-provider-reference-" + reference, MerchantName: "Test merchant", AmountCents: 2100, TaxCents: 100, Currency: "USD", QuotedAt: at, PaidAt: at, AccessEndsAt: &end}
	if _, err := store.SaveReceipt(context.Background(), receipt); err != nil {
		t.Fatal(err)
	}
	return receipt
}

func TestSubscriberAPIAccessAndReceipts(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			s, _ := subscriberAPITestServer(t, store)
			now := time.Now().UTC().Truncate(time.Microsecond)
			end := now.Add(24 * time.Hour)
			event := MembershipCommerceEvent{EventID: "paid-one", Kind: OpenAccessSettled, ProductCode: monthlyMembershipProduct, SourceReference: "own-order", PersonID: "reader", AmountCents: 2100, OccurredAt: now.Add(-time.Hour), AccessStartsAt: now.Add(-time.Hour), AccessEndsAt: end}
			if err := store.ApplyMembershipEvent(context.Background(), event); err != nil {
				t.Fatal(err)
			}
			receipt := saveSubscriberTestReceipt(t, store, "reader", "own-order", now.Add(-time.Hour), end)
			saveSubscriberTestReceipt(t, store, "other-reader", "someone-else", now, end)
			adjustment := &ReceiptAdjustment{SourceReference: "refund-one", ReceiptSourceReference: receipt.SourceReference, PersonID: "reader", ProviderReference: "private-refund", AmountCents: 100, Currency: "USD", Reason: "requested_by_customer", AdjustedAt: now}
			if _, err := store.SaveReceiptAdjustment(context.Background(), adjustment); err != nil {
				t.Fatal(err)
			}
			// A longer complimentary grant must not be mistaken for paid time.
			longer := end.Add(24 * time.Hour)
			grant := &AccessGrant{PersonID: "reader", Benefit: BenefitMembership, SourceKind: AccessSourceManual, SourceReference: "complimentary", PolicyKey: AccessPolicyComplimentary, StartsAt: now.Add(-time.Minute), EndsAt: &longer, CreatedBy: "editor", Reason: "Private admin note"}
			if _, err := store.CreatePolicyAccessGrant(context.Background(), grant); err != nil {
				t.Fatal(err)
			}
			w := apiTestRequest(t, s, "subscriber", "GET", "/api/v1/me/subscription", "", "")
			var result struct {
				Tier   string
				Access struct {
					Active      bool
					EndsAt      time.Time `json:"ends_at"`
					PaidThrough time.Time `json:"paid_through"`
					Plans       []string
				}
				BillingAvailability string `json:"billing_availability"`
			}
			result = decodeSubscriberAPI[struct {
				Tier   string
				Access struct {
					Active      bool
					EndsAt      time.Time `json:"ends_at"`
					PaidThrough time.Time `json:"paid_through"`
					Plans       []string
				}
				BillingAvailability string `json:"billing_availability"`
			}](t, w, 200)
			if !result.Access.Active || result.Tier != "paid" || !result.Access.EndsAt.Equal(longer) || !result.Access.PaidThrough.Equal(end) || len(result.Access.Plans) != 1 || result.Access.Plans[0] != "monthly" {
				t.Fatalf("wrong access: %s", w.Body.String())
			}
			if strings.Contains(w.Body.String(), "Private admin note") {
				t.Fatal("internal grant fields leaked")
			}
			w = apiTestRequest(t, s, "subscriber", "GET", "/api/v1/me/receipts", "", "")
			data := decodeSubscriberAPI[struct{ Items []apiReceipt }](t, w, 200)
			if len(data.Items) != 1 || data.Items[0].ID != receipt.ID || data.Items[0].RefundedCents != 100 || data.Items[0].NetPaidCents != 2000 {
				t.Fatalf("wrong receipts: %s", w.Body.String())
			}
			for _, secret := range []string{"someone-else", "private-provider", "private-refund", "@example.test"} {
				if strings.Contains(w.Body.String(), secret) {
					t.Fatalf("leaked %s", secret)
				}
			}
			w = apiTestRequest(t, s, "other-subscriber", "GET", "/api/v1/me/receipts", "", "")
			other := decodeSubscriberAPI[struct{ Items []apiReceipt }](t, w, 200)
			if len(other.Items) != 1 || other.Items[0].ID == receipt.ID {
				t.Fatal("editor subscriber token read another person's receipt")
			}
		})
	}
}

func TestSubscriberAPICancellationRetries(t *testing.T) {
	store := NewMemoryStore()
	s, _ := subscriberAPITestServer(t, store)
	var mu sync.Mutex
	var calls []billingRequest
	responseMode := "pending"
	checkout := randomUUID()
	key := randomUUID()
	end := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Second)
	commerce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer commerce-secret" {
			t.Error("missing commerce credential")
		}
		var in billingRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if in.PersonID != "reader" {
			t.Error("caller selected person")
		}
		if strings.HasSuffix(r.URL.Path, "/status") {
			if responseMode == "unavailable" {
				w.WriteHeader(503)
				return
			}
			status := billingStatus{CheckoutID: checkout, ProductCode: monthlyMembershipProduct, Revision: 4}
			status.Subscription.State = "active"
			status.Subscription.PeriodEnd = end.Unix()
			_ = json.NewEncoder(w).Encode(status)
			return
		}
		calls = append(calls, in)
		if in.CheckoutID != checkout {
			w.WriteHeader(404)
			return
		}
		if r.Header.Get("Idempotency-Key") != key || in.RequestID != key {
			t.Error("unstable cancellation key")
		}
		switch responseMode {
		case "pending":
			w.WriteHeader(202)
		case "changed":
			w.WriteHeader(409)
			return
		case "unavailable":
			w.WriteHeader(503)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"request_id": key, "state": responseMode})
	}))
	defer commerce.Close()
	s.config.CommerceManagementEndpoint = commerce.URL
	s.config.CommerceToken = "commerce-secret"
	get := apiTestRequest(t, s, "subscriber", "GET", "/api/v1/me/subscription", "", "")
	result := decodeSubscriberAPI[struct{ Billing *apiSubscriptionBilling }](t, get, 200)
	if result.Billing == nil || !result.Billing.CanCancel || result.Billing.Cancellation == nil || result.Billing.RenewsAt == nil {
		t.Fatalf("missing cancellation fields: %s", get.Body.String())
	}
	body, _ := json.Marshal(result.Billing.Cancellation)
	cancel := func(body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v1/me/subscription/cancel", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer subscriber")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, r)
		return w
	}
	if w := cancel(string(body), ""); w.Code != 422 {
		t.Fatal("cancellation without retry key")
	}
	if w := cancel(`{"person_id":"other-reader"}`, key); w.Code != 400 {
		t.Fatal("caller-selected account accepted")
	}
	first := cancel(string(body), key)
	decodeSubscriberAPI[map[string]any](t, first, 202)
	if !strings.Contains(first.Body.String(), `"confirmed":false`) {
		t.Fatal("pending treated as confirmed")
	}
	mu.Lock()
	responseMode = "confirmed"
	mu.Unlock()
	second := cancel(string(body), key)
	decodeSubscriberAPI[map[string]any](t, second, 200)
	if !strings.Contains(second.Body.String(), `"confirmed":true`) {
		t.Fatal("confirmation missing")
	}
	mu.Lock()
	if len(calls) != 2 || calls[0] != calls[1] {
		t.Fatal("retry changed reviewed instruction")
	}
	responseMode = "unavailable"
	mu.Unlock()
	if w := cancel(string(body), key); w.Code != 503 || !strings.Contains(w.Body.String(), "cancellation_unconfirmed") {
		t.Fatal("ambiguous cancellation reported as success")
	}
	get = apiTestRequest(t, s, "subscriber", "GET", "/api/v1/me/subscription", "", "")
	if get.Code != 200 || !strings.Contains(get.Body.String(), `"billing_availability":"unavailable"`) || !strings.Contains(get.Body.String(), `"billing":null`) {
		t.Fatal("billing outage looked like no subscription")
	}
	mu.Lock()
	responseMode = "changed"
	mu.Unlock()
	if w := cancel(string(body), key); w.Code != 409 {
		t.Fatal("stale cancellation accepted")
	}
	mu.Lock()
	responseMode = "review"
	mu.Unlock()
	if w := cancel(string(body), key); w.Code != 200 || !strings.Contains(w.Body.String(), `"support_required":true`) || !strings.Contains(w.Body.String(), `"confirmed":false`) {
		t.Fatal("review reported as confirmed")
	}
	// Upstream receives the authenticated owner even when a foreign checkout is supplied.
	foreign := *result.Billing.Cancellation
	foreign.CheckoutID = randomUUID()
	b, _ := json.Marshal(foreign)
	if w := cancel(string(b), key); w.Code != 404 {
		t.Fatal("foreign subscription selected")
	}
}

func TestMembershipCoverageDoesNotBridgeGaps(t *testing.T) {
	now := time.Now().UTC()
	first := now.Add(time.Hour)
	second := first.Add(time.Hour)
	third := second.Add(time.Hour)
	grants := []*AccessGrant{
		{Benefit: BenefitMembership, SourceKind: AccessSourceCommerce, StartsAt: now.Add(-time.Hour), EndsAt: &first},
		{Benefit: BenefitMembership, SourceKind: AccessSourceCommerce, StartsAt: first, EndsAt: &second},
		{Benefit: BenefitMembership, SourceKind: AccessSourceCommerce, StartsAt: second.Add(time.Minute), EndsAt: &third},
	}
	active, end := membershipCoverage(grants, now, true)
	if !active || end == nil || !end.Equal(second) {
		t.Fatal("paid time crossed a gap")
	}
	grants = append(grants, &AccessGrant{Benefit: BenefitMembership, SourceKind: AccessSourceManual, StartsAt: now.Add(-time.Hour)})
	active, end = membershipCoverage(grants, now, false)
	if !active || end != nil {
		t.Fatal("unlimited access truncated")
	}
}
