package insider

import (
	"context"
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

func TestPolicyAccessGrantsAreAuditedIdempotentAndRevocable(t *testing.T) {
	ctx := context.Background()
	publication := testPublication()
	store := NewMemoryStore(publication)
	now := time.Now().UTC().Truncate(time.Second)
	endsAt := now.Add(14 * 24 * time.Hour)
	grant := &AccessGrant{
		PersonID: "reader-21", Benefit: BenefitMembership,
		SourceKind: AccessSourceManual, SourceReference: "complimentary-case-21", PolicyKey: AccessPolicyComplimentary,
		StartsAt: now, EndsAt: &endsAt, CreatedBy: "editor-1", Reason: "Speaker access approved by the editorial lead.",
	}
	created, err := store.CreatePolicyAccessGrant(ctx, grant)
	if err != nil || !created || grant.ID == "" || grant.CreatedAt.IsZero() {
		t.Fatalf("create grant = %#v, %v, %v", grant, created, err)
	}
	if active, err := store.HasMembershipAccess(ctx, grant.PersonID, now.Add(time.Hour)); err != nil || !active {
		t.Fatalf("active grant = %v, %v", active, err)
	}
	replay := cloneAccessGrant(grant)
	replay.ID, replay.CreatedAt = "", time.Time{}
	if created, err := store.CreatePolicyAccessGrant(ctx, replay); err != nil || created || replay.ID != grant.ID {
		t.Fatalf("exact replay = %#v, %v, %v", replay, created, err)
	}
	conflict := cloneAccessGrant(replay)
	conflict.ID, conflict.CreatedAt, conflict.Reason = "", time.Time{}, "A different explanation."
	if _, err := store.CreatePolicyAccessGrant(ctx, conflict); !errors.Is(err, ErrAccessGrantConflict) {
		t.Fatalf("conflicting source replay = %v", err)
	}
	if changed, err := store.RevokePolicyAccessGrant(ctx, grant.ID, "editor-2", "Eligibility ended early.", now.Add(2*time.Hour)); err != nil || !changed {
		t.Fatalf("revoke grant = %v, %v", changed, err)
	}
	if changed, err := store.RevokePolicyAccessGrant(ctx, grant.ID, "editor-3", "Attempted overwrite.", now.Add(3*time.Hour)); err != nil || changed {
		t.Fatalf("repeat revoke = %v, %v", changed, err)
	}
	if active, err := store.HasMembershipAccess(ctx, grant.PersonID, now.Add(4*time.Hour)); err != nil || active {
		t.Fatalf("revoked grant = %v, %v", active, err)
	}
	grants, _ := store.ListAccessGrants(ctx, 10)
	if len(grants) != 1 || grants[0].RevokedBy != "editor-2" || grants[0].RevocationReason != "Eligibility ended early." {
		t.Fatalf("revocation audit was overwritten: %#v", grants)
	}
}

func TestPolicyGrantValidationKeepsPolicyAndCommerceBoundaries(t *testing.T) {
	now := time.Now().UTC()
	store := NewMemoryStore()
	trial := &AccessGrant{
		PersonID: "trial-reader", Benefit: BenefitMembership, SourceKind: AccessSourcePromotion,
		SourceReference: "trial-1", PolicyKey: AccessPolicyTrial, StartsAt: now,
		CreatedBy: "editor", Reason: "Approved trial.",
	}
	if _, err := store.CreatePolicyAccessGrant(context.Background(), trial); err == nil || !strings.Contains(err.Error(), "approved grant type") {
		t.Fatalf("non-expiring trial validation = %v", err)
	}
	commerce := cloneAccessGrant(trial)
	commerce.SourceKind, commerce.PolicyKey = AccessSourceCommerce, AccessPolicyPaidMembership
	commerce.EndsAt = pointerTime(now.Add(time.Hour))
	if _, err := store.CreatePolicyAccessGrant(context.Background(), commerce); !errors.Is(err, ErrCommerceGrant) {
		t.Fatalf("manual commerce grant = %v", err)
	}

	settlement := MembershipCommerceEvent{
		EventID: "settlement-1", Kind: OpenAccessSettled, ProductCode: monthlyMembershipProduct,
		SourceReference: "purchase-1", PersonID: "paid-reader", AmountCents: MonthlyMembershipCents,
		OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0),
	}
	if err := store.ApplyMembershipEvent(context.Background(), settlement); err != nil {
		t.Fatal(err)
	}
	grants, _ := store.ListAccessGrants(context.Background(), 10)
	if len(grants) != 1 || grants[0].SourceKind != AccessSourceCommerce {
		t.Fatalf("commerce grant = %#v", grants)
	}
	if _, err := store.RevokePolicyAccessGrant(context.Background(), grants[0].ID, "editor", "Should not work.", now.Add(time.Hour)); !errors.Is(err, ErrCommerceGrant) {
		t.Fatalf("administrative commerce revocation = %v", err)
	}
}

func TestEditorAccessGrantDesk(t *testing.T) {
	store := NewMemoryStore(testPublication())
	server := NewServer(ServerConfig{BaseURL: "http://example.test", BitcoinPlusPlus: "https://btcpp.dev", EditorialTimezone: "America/Chicago"}, store, log.New(io.Discard, "", 0))
	editor := &User{Author: Author{PersonID: "editor-21", Name: "Editor"}, Roles: []string{"insider-editor"}}
	cookieRecorder := httptest.NewRecorder()
	server.sessions.Create(cookieRecorder, editor)
	cookie := cookieRecorder.Result().Cookies()[0]

	pageRequest := httptest.NewRequest(http.MethodGet, "/studio/access", nil)
	pageRequest.AddCookie(cookie)
	pageResponse := httptest.NewRecorder()
	server.Routes().ServeHTTP(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK || !strings.Contains(pageResponse.Body.String(), "Grant access without inventing a payment") || !strings.Contains(pageResponse.Body.String(), "verified settlement") {
		t.Fatalf("access grant page = %d: %s", pageResponse.Code, pageResponse.Body.String())
	}
	_, csrf := server.sessions.Current(pageRequest)
	startsAt := time.Now().In(server.location).Add(-time.Minute).Format("2006-01-02T15:04")
	form := url.Values{
		"csrf": {csrf}, "grant_type": {"complimentary"}, "person_id": {"reader-21"},
		"benefit": {"membership"}, "source_reference": {"speaker-2026-reader-21"},
		"starts_at": {startsAt}, "reason": {"Complimentary speaker access approved by programming."},
	}
	request := httptest.NewRequest(http.MethodPost, "/studio/access", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create access grant = %d: %s", response.Code, response.Body.String())
	}
	grants, _ := store.ListAccessGrants(context.Background(), 10)
	if len(grants) != 1 || grants[0].CreatedBy != editor.PersonID || grants[0].Reason != form.Get("reason") {
		t.Fatalf("saved editor grant = %#v", grants)
	}

	writerServer := NewServer(ServerConfig{BaseURL: "http://example.test"}, NewMemoryStore(), log.New(io.Discard, "", 0))
	writerCookie := httptest.NewRecorder()
	writerServer.sessions.Create(writerCookie, &User{Author: Author{PersonID: "writer", Name: "Writer"}, Roles: []string{"insider-writer"}})
	forbidden := httptest.NewRequest(http.MethodGet, "/studio/access", nil)
	forbidden.AddCookie(writerCookie.Result().Cookies()[0])
	forbiddenResponse := httptest.NewRecorder()
	writerServer.Routes().ServeHTTP(forbiddenResponse, forbidden)
	if forbiddenResponse.Code != http.StatusForbidden {
		t.Fatalf("writer access grant desk = %d", forbiddenResponse.Code)
	}
}
