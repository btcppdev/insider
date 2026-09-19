package insider

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStandaloneMembershipSettlementAndReversal(t *testing.T) {
	store := NewMemoryStore()
	starts := time.Date(2026, time.September, 14, 12, 0, 0, 0, time.UTC)
	settlement := MembershipCommerceEvent{
		EventID: "stripe:event-1", Kind: OpenAccessSettled, ProductCode: monthlyMembershipProduct,
		SourceReference: "service-purchase:one", PersonID: "person-1", AmountCents: MonthlyMembershipCents,
		OccurredAt: starts, AccessStartsAt: starts, AccessEndsAt: starts.AddDate(0, 1, 0),
	}
	if err := store.ApplyMembershipEvent(context.Background(), settlement); err != nil {
		t.Fatal(err)
	}
	if active, _ := store.HasMembershipAccess(context.Background(), "person-1", starts.Add(time.Hour)); !active {
		t.Fatal("settled monthly membership did not grant access")
	}
	if err := store.ApplyMembershipEvent(context.Background(), settlement); err != nil {
		t.Fatalf("exact replay: %v", err)
	}
	changed := settlement
	changed.PersonID = "person-2"
	if err := store.ApplyMembershipEvent(context.Background(), changed); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("changed replay = %v", err)
	}
	reversal := MembershipCommerceEvent{
		EventID: "stripe:refund-1", Kind: OpenAccessReversed, ProductCode: monthlyMembershipProduct,
		SourceReference: settlement.SourceReference, PersonID: settlement.PersonID, AmountCents: settlement.AmountCents,
		ReversesEventID: settlement.EventID, OccurredAt: starts.Add(24 * time.Hour),
	}
	if err := store.ApplyMembershipEvent(context.Background(), reversal); err != nil {
		t.Fatal(err)
	}
	if active, _ := store.HasMembershipAccess(context.Background(), "person-1", starts.Add(48*time.Hour)); active {
		t.Fatal("reversed membership still grants access")
	}
}

func TestMembershipProductsHaveFixedPrices(t *testing.T) {
	now := time.Now().UTC()
	for _, event := range []MembershipCommerceEvent{
		{EventID: "one", Kind: OpenAccessSettled, ProductCode: monthlyMembershipProduct, SourceReference: "purchase-one", PersonID: "person", AmountCents: 1, OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0)},
		{EventID: "two", Kind: OpenAccessSettled, ProductCode: openAccessAnnualProduct, SourceReference: "purchase-two", PersonID: "person", AmountCents: 2_100, OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(1, 0, 0)},
	} {
		if err := event.Validate(); err == nil {
			t.Fatalf("accepted wrong fixed price: %#v", event)
		}
	}
}
