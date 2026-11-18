package insider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestBitcoinRefundReceiptStores(t *testing.T) {
	for _, cents := range []int64{0, 1} {
		for _, backend := range []string{"memory", "postgres"} {
			t.Run(fmt.Sprintf("%s/%d-cents", backend, cents), func(t *testing.T) {
				ctx := context.Background()
				var store Store = NewMemoryStore()
				if backend == "postgres" {
					url := os.Getenv("INSIDER_TEST_DATABASE_URL")
					if url == "" {
						t.Skip("INSIDER_TEST_DATABASE_URL is not set")
					}
					pg, err := OpenPostgres(ctx, url)
					if err != nil {
						t.Fatal(err)
					}
					defer pg.Close()
					if err := pg.Migrate(ctx); err != nil {
						t.Fatal(err)
					}
					store = pg
				}
				now := time.Now().UTC().Truncate(time.Microsecond)
				id := randomID()
				settled := MembershipCommerceEvent{EventID: "settled:" + id, Kind: OpenAccessSettled, ProductCode: monthlyMembershipProduct, SourceReference: "purchase:" + id, PersonID: "reader:" + id, AmountCents: MonthlyMembershipCents, OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0)}
				if err := store.ApplyMembershipEvent(ctx, settled); err != nil {
					t.Fatal(err)
				}
				receipt := &Receipt{SourceReference: settled.SourceReference, OrderPublicID: "order:" + id, PersonID: settled.PersonID, BuyerEmail: "reader@example.test", ProductCode: settled.ProductCode, Description: "Membership", Provider: "opennode", ProviderReference: "charge:" + id, MerchantName: "bitcoin++", AmountCents: settled.AmountCents, SettledSats: 1001, Currency: "USD", QuotedAt: now, PaidAt: now}
				if _, err := store.SaveReceipt(ctx, receipt); err != nil {
					t.Fatal(err)
				}
				adjustment := &ReceiptAdjustment{SourceReference: "refund:" + id, ReceiptSourceReference: receipt.SourceReference, PersonID: receipt.PersonID, ProviderReference: "payout:" + id, AmountCents: cents, AmountSatoshis: 700, Currency: "USD", Reason: "Manual adjustment", AdjustedAt: now.Add(time.Second)}
				if created, err := store.SaveReceiptAdjustment(ctx, adjustment); err != nil || !created {
					t.Fatal(created, err)
				}
				if created, err := store.SaveReceiptAdjustment(ctx, adjustment); err != nil || created {
					t.Fatal("replayed adjustment", created, err)
				}
				changed := *adjustment
				changed.AmountSatoshis++
				if _, err := store.SaveReceiptAdjustment(ctx, &changed); !errors.Is(err, ErrOpenAccessConflict) {
					t.Fatal("changed Bitcoin facts accepted", err)
				}
				changed.SourceReference += "other"
				changed.AmountSatoshis = 400
				if _, err := store.SaveReceiptAdjustment(ctx, &changed); err == nil {
					t.Fatal("Bitcoin over-refund accepted despite USD capacity")
				}
				loaded, err := store.ReceiptByIDForPerson(ctx, receipt.PersonID, receipt.ID)
				if err != nil || len(loaded.Adjustments) != 1 || loaded.Adjustments[0].AmountSatoshis != 700 {
					t.Fatal("Bitcoin amount not preserved", loaded, err)
				}
				reversal := MembershipCommerceEvent{EventID: "refund-event:" + id, Kind: OpenAccessReversed, AccessAction: "retain", ProductCode: settled.ProductCode, SourceReference: settled.SourceReference, PersonID: settled.PersonID, AmountCents: settled.AmountCents, ReversesEventID: settled.EventID, OccurredAt: now.Add(time.Second)}
				for i := 0; i < 2; i++ {
					if err := store.ApplyMembershipEvent(ctx, reversal); err != nil {
						t.Fatal(err)
					}
				}
				if active, err := store.HasMembershipAccess(ctx, settled.PersonID, now.Add(time.Hour)); err != nil || !active {
					t.Fatal("retain refund revoked access", active, err)
				}
				reversal.AccessAction = "revoke"
				if err := store.ApplyMembershipEvent(ctx, reversal); !errors.Is(err, ErrOpenAccessConflict) {
					t.Fatal("access decision rewritten", err)
				}
				reversal.EventID += "-second"
				if err := store.ApplyMembershipEvent(ctx, reversal); err != nil {
					t.Fatal(err)
				}
				if active, err := store.HasMembershipAccess(ctx, settled.PersonID, now.Add(time.Hour)); err != nil || active {
					t.Fatal("revoke refund retained access", active, err)
				}
			})
		}
	}
}
