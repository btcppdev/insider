package insider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func giftStoreCases(t *testing.T, run func(*testing.T, Store, *Publication)) {
	t.Helper()
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			p := testPublication()
			p.ID = randomUUID()
			p.Slug = "gift-test-" + randomID()
			p.Access = AccessMembers
			p.PublicAt = nil
			var store Store = NewMemoryStore(p)
			if backend == "postgres" {
				dsn := os.Getenv("INSIDER_TEST_DATABASE_URL")
				if dsn == "" {
					t.Skip("INSIDER_TEST_DATABASE_URL is not set")
				}
				pg, err := openTestPostgres(t, context.Background(), dsn)
				if err != nil {
					t.Fatal(err)
				}
				if err = pg.Migrate(context.Background()); err != nil {
					t.Fatal(err)
				}
				p.ID = ""
				if err = pg.Save(context.Background(), p); err != nil {
					t.Fatal(err)
				}
				store = pg
			}
			run(t, store, p)
		})
	}
}

func settleGift(t *testing.T, store Store, p *Publication, buyer string, quantity int, include bool) (*GiftLink, GiftPurchaseEvent) {
	t.Helper()
	ctx := context.Background()
	link, err := store.EnsureGiftLink(ctx, p.ID, buyer)
	if err != nil {
		t.Fatal(err)
	}
	amount, _ := giftPrice(quantity, include)
	event := GiftPurchaseEvent{EventID: "paid-" + randomID(), LinkID: link.ID, PublicationID: p.ID, PersonID: buyer, SourceReference: "purchase-" + randomID(), Kind: OpenAccessSettled, Quantity: quantity, IncludeBuyer: include, AmountCents: amount, OccurredAt: time.Now().UTC().Truncate(time.Microsecond)}
	if err := store.ApplyGiftPurchaseEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	return link, event
}

func TestGiftReadsConcurrentClaimsAndTopUps(t *testing.T) {
	giftStoreCases(t, func(t *testing.T, store Store, p *Publication) {
		ctx := context.Background()
		link, event := settleGift(t, store, p, "buyer", 5, true)
		if err := store.ApplyGiftPurchaseEvent(ctx, event); err != nil {
			t.Fatal("settlement replay", err)
		}
		changed := event
		changed.Quantity++
		changed.AmountCents += 210
		if err := store.ApplyGiftPurchaseEvent(ctx, changed); err == nil {
			t.Fatal("changed settlement was accepted")
		}
		if claimed, err := store.ClaimGiftRead(ctx, link.ID, "buyer", time.Now()); err != nil || claimed {
			t.Fatal("buyer consumed a gift", claimed, err)
		}
		var claimed atomic.Int64
		var wg sync.WaitGroup
		for i := 0; i < 30; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				ok, err := store.ClaimGiftRead(ctx, link.ID, fmt.Sprintf("reader-%d", i), time.Now())
				if err != nil && !errors.Is(err, ErrGiftExhausted) {
					t.Error(err)
				}
				if ok {
					claimed.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if claimed.Load() != 5 {
			t.Fatalf("claimed %d reads from five", claimed.Load())
		}
		current, err := store.GiftLink(ctx, link.ID)
		if err != nil || current.Remaining != 0 || current.Claimed != 5 {
			t.Fatalf("inventory %#v %v", current, err)
		}
		topped, _ := settleGift(t, store, p, "buyer", 10, false)
		if topped.ID != link.ID {
			t.Fatal("top-up replaced the shared link")
		}
		// Simultaneous visits by one person, including through another gift link,
		// must create exactly one durable article grant.
		other, _ := settleGift(t, store, p, "another-buyer", 5, false)
		claimed.Store(0)
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				id := link.ID
				if i%2 == 0 {
					id = other.ID
				}
				ok, err := store.ClaimGiftRead(ctx, id, "repeat-reader", time.Now())
				if err != nil {
					t.Error(err)
				}
				if ok {
					claimed.Add(1)
				}
			}(i)
		}
		wg.Wait()
		if claimed.Load() != 1 {
			t.Fatalf("one reader consumed %d gifts", claimed.Load())
		}
		if access, err := store.HasPaidAccess(ctx, "repeat-reader", p.ID, time.Now()); err != nil || !access {
			t.Fatal("claim did not persist", access, err)
		}
	})
}

func TestGiftReadsExistingAccessAndAccountBoundaries(t *testing.T) {
	giftStoreCases(t, func(t *testing.T, store Store, p *Publication) {
		ctx := context.Background()
		link, _ := settleGift(t, store, p, "buyer", 5, false)
		now := time.Now().UTC().Truncate(time.Microsecond)
		membership := MembershipCommerceEvent{EventID: "membership-" + randomID(), Kind: OpenAccessSettled, ProductCode: monthlyMembershipProduct, SourceReference: "membership-" + randomID(), PersonID: "member", AmountCents: MonthlyMembershipCents, OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.Add(time.Hour)}
		if err := store.ApplyMembershipEvent(ctx, membership); err != nil {
			t.Fatal(err)
		}
		if claimed, err := store.ClaimGiftRead(ctx, link.ID, "member", now); err != nil || claimed {
			t.Fatal("member consumed a gift", claimed, err)
		}
		if _, err := store.ClaimGiftRead(ctx, link.ID, "", now); err == nil {
			t.Fatal("anonymous claim was allowed")
		}
		if err := store.BeginAccountDeletion(ctx, "deleted-reader", "account-deleted:deleted-reader", now); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimGiftRead(ctx, link.ID, "deleted-reader", now); !errors.Is(err, ErrGiftUnavailable) {
			t.Fatal("deleted account claimed", err)
		}
		p.Access = AccessPublic
		if err := store.Save(ctx, p); err != nil {
			t.Fatal(err)
		}
		if claimed, err := store.ClaimGiftRead(ctx, link.ID, "public-reader", now); err != nil || claimed {
			t.Fatal("public article consumed a gift", claimed, err)
		}
		current, _ := store.GiftLink(ctx, link.ID)
		if current.Remaining != 5 {
			t.Fatal("unexpected consumption", current)
		}
		p.Access = AccessMembers
		if err := store.Save(ctx, p); err != nil {
			t.Fatal(err)
		}
		cutoff := now.Add(-time.Second).Truncate(time.Second)
		if err := store.SaveServiceClosure(ctx, ServiceClosure{Service: "insider", AsOf: now, ClosesAt: &cutoff}, now); err != nil {
			t.Fatal(err)
		}
		if _, err := store.ClaimGiftRead(ctx, link.ID, "reader", now); !errors.Is(err, ErrGiftUnavailable) {
			t.Fatal("closed service granted access", err)
		}
	})
}

func TestGiftReadsRefundsPreserveReviewedAccessAndRemoveUnusedReads(t *testing.T) {
	giftStoreCases(t, func(t *testing.T, store Store, p *Publication) {
		ctx := context.Background()
		link, event := settleGift(t, store, p, "buyer", 5, true)
		if _, err := store.ClaimGiftRead(ctx, link.ID, "recipient", time.Now()); err != nil {
			t.Fatal(err)
		}
		refund := event
		refund.Kind = OpenAccessReversed
		refund.EventID = "refund-" + randomID()
		refund.ReversesEventID = event.EventID
		refund.AccessAction = "retain"
		if err := store.ApplyGiftPurchaseEvent(ctx, refund); err != nil {
			t.Fatal(err)
		}
		if err := store.ApplyGiftPurchaseEvent(ctx, refund); err != nil {
			t.Fatal("refund retry", err)
		}
		current, _ := store.GiftLink(ctx, link.ID)
		if current.Remaining != 0 || current.Claimed != 1 {
			t.Fatal("refunded inventory", current)
		}
		for _, person := range []string{"buyer", "recipient"} {
			if ok, err := store.HasPaidAccess(ctx, person, p.ID, time.Now()); err != nil || !ok {
				t.Fatal("retain removed access", person, err)
			}
		}
		settleGift(t, store, p, "buyer", 5, false)
		refund.EventID = "refund-" + randomID()
		refund.AccessAction = "revoke"
		if err := store.ApplyGiftPurchaseEvent(ctx, refund); err != nil {
			t.Fatal(err)
		}
		for _, person := range []string{"buyer", "recipient"} {
			if ok, err := store.HasPaidAccess(ctx, person, p.ID, time.Now()); err != nil || ok {
				t.Fatal("revoke retained access", person, err)
			}
		}
		current, _ = store.GiftLink(ctx, link.ID)
		if current.Remaining != 5 {
			t.Fatal("refund removed separate top-up", current)
		}
		if claimed, err := store.ClaimGiftRead(ctx, link.ID, "recipient", time.Now()); err != nil || !claimed {
			t.Fatal("new gift after refund", claimed, err)
		}
	})
}

func TestGiftRefundContributionHandlesLargeBitcoinAmounts(t *testing.T) {
	if got := giftRefundContribution(2_100_000_000_000_000, 210210, 2_100_000_000_000_000); got != 210210 {
		t.Fatal(got)
	}
	if got := giftRefundContribution(1155, 1050, 1155); got != 1050 {
		t.Fatal(got)
	}
}
