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

func TestSeasonPassBenefitReceiver(t *testing.T) {
	store := NewMemoryStore()
	server := NewServer(ServerConfig{BaseURL: "http://example.test", CommerceFulfillmentToken: "test-season-secret"}, store, log.New(io.Discard, "", 0))
	body := `{"pass_id":"11111111-1111-4111-8111-111111111111","person_id":"22222222-2222-4222-8222-222222222222","season":2027,"active":true}`
	send := func(token, raw string) int {
		r := httptest.NewRequest("POST", "/api/internal/benefits/season-pass", strings.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, r)
		return w.Code
	}
	if send("wrong", body) != 401 {
		t.Fatal("unauthenticated benefit")
	}
	if send("test-season-secret", strings.Replace(body, "2027", "2028", 1)) != 400 {
		t.Fatal("arbitrary period")
	}
	for i := 0; i < 2; i++ {
		if status := send("test-season-secret", body); status != 204 {
			t.Fatal("benefit", status)
		}
	}
	grants, e := store.ListAccessGrants(context.Background(), 100)
	if e != nil || len(grants) != 1 {
		t.Fatal("duplicate grants", grants, e)
	}
	g := grants[0]
	if g.SourceKind != AccessSourceBTCPPBenefit || g.PolicyKey != AccessPolicyTicketBundle || g.StartsAt.Year() != 2027 || g.EndsAt == nil || !g.EndsAt.Equal(time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatal("incorrect benefit contract", g)
	}
	if status := send("test-season-secret", strings.Replace(body, "true", "false", 1)); status != 204 {
		t.Fatal("revocation", status)
	}
	if status := send("test-season-secret", body); status != 204 {
		t.Fatal("late activation", status)
	}
	grants, e = store.ListAccessGrants(context.Background(), 100)
	if e != nil || len(grants) != 1 || grants[0].RevokedAt == nil {
		t.Fatal("revoked benefit reactivated", e)
	}
}
