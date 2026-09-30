package insider

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestMemoryReceiptContactErasure(t *testing.T) { testReceiptContactErasure(t, NewMemoryStore()) }
func TestPostgresReceiptContactErasure(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	store, err := OpenPostgres(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testReceiptContactErasure(t, store)
}
func testReceiptContactErasure(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	person := randomUUID()
	original := Receipt{SourceReference: "receipt-erasure-" + person, OrderPublicID: "order-" + person, PersonID: person, BuyerEmail: person + "@example.com", ProductCode: monthlyMembershipProduct, Description: "Insider membership", Provider: "opennode", ProviderReference: "charge-" + person, MerchantName: "Bitcoin++", AmountCents: 2100, TaxCents: 100, SettledSats: 21000, Currency: "USD", QuotedAt: now.Add(-time.Minute), PaidAt: now}
	receipt := original
	if created, err := store.SaveReceipt(ctx, &receipt); err != nil || !created {
		t.Fatalf("initial receipt: %v %v", created, err)
	}
	var before string
	if pg, ok := store.(*PostgresStore); ok {
		if err := pg.pool.QueryRow(ctx, `SELECT (to_jsonb(r)-'buyer_email')::text FROM insider_receipts r WHERE id=$1::uuid`, receipt.ID).Scan(&before); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, now); err != nil {
		t.Fatal(err)
	}
	stored, err := store.ReceiptByIDForPerson(ctx, person, receipt.ID)
	if err != nil || stored.BuyerEmail != "" {
		t.Fatalf("receipt email retained: %+v %v", stored, err)
	}
	compared := *stored
	compared.BuyerEmail = original.BuyerEmail
	if !sameReceipt(&compared, &original) || stored.ID != receipt.ID || stored.ReceiptNumber != receipt.ReceiptNumber {
		t.Fatal("receipt payment facts changed")
	}
	replay := original
	if created, err := store.SaveReceipt(ctx, &replay); err != nil || created || replay.BuyerEmail != "" {
		t.Fatalf("replay failed or restored email: %v %v", created, err)
	}
	conflict := original
	conflict.AmountCents++
	if _, err := store.SaveReceipt(ctx, &conflict); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("financial replay conflict accepted: %v", err)
	}
	server := NewServer(ServerConfig{}, store, log.New(io.Discard, "", 0))
	request := httptest.NewRequest("POST", "/api/internal/commerce/open-access", nil)
	payload := openAccessFulfillmentPayload{PersonID: person, BuyerEmail: original.BuyerEmail, SourceReference: original.SourceReference, OrderPublicID: original.OrderPublicID, ProductCode: original.ProductCode, Description: original.Description, Provider: original.Provider, ProviderReference: original.ProviderReference, MerchantName: original.MerchantName, AmountCents: original.AmountCents, TaxCents: original.TaxCents, SettledSats: original.SettledSats, Currency: original.Currency, QuotedAt: original.QuotedAt, OccurredAt: original.PaidAt}
	if err := server.saveAndSendReceipt(request, payload); err != nil {
		t.Fatalf("late receipt triggered retry: %v", err)
	}
	payload.AdjustmentReference = "refund-" + person
	payload.AdjustmentAmountCents = 100
	payload.AdjustmentAmountSatoshis = 1000
	payload.AdjustmentReason = "permanent_closure"
	if err := server.saveAndSendReceiptAdjustment(request, payload); err != nil {
		t.Fatalf("late adjustment triggered retry: %v", err)
	}
	stored, err = store.ReceiptByIDForPerson(ctx, person, receipt.ID)
	if err != nil || stored.RefundedCents() != 100 || len(stored.Adjustments) != 1 || stored.Adjustments[0].AmountSatoshis != 1000 || stored.BuyerEmail != "" {
		t.Fatalf("refund facts not preserved: %+v %v", stored, err)
	}
	late := original
	late.SourceReference += "-late"
	late.OrderPublicID += "-late"
	if created, err := store.SaveReceipt(ctx, &late); err != nil || !created || late.BuyerEmail != "" {
		t.Fatalf("new late receipt retained email: %v %v", created, err)
	}
	jobs, err := store.ClaimTransactionalEmails(ctx, "receipt-erasure-test", now.Add(time.Hour), time.Minute, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range jobs {
		if job.Message.PersonID == person {
			t.Fatal("deleted account receipt mail queued")
		}
	}
	if pg, ok := store.(*PostgresStore); ok {
		var after string
		if err := pg.pool.QueryRow(ctx, `SELECT (to_jsonb(r)-'buyer_email')::text FROM insider_receipts r WHERE id=$1::uuid`, receipt.ID).Scan(&after); err != nil || before != after {
			t.Fatalf("receipt ledger facts changed: %v", err)
		}
		for _, query := range []string{`UPDATE insider_receipts SET buyer_email='restored@example.com' WHERE id=$1::uuid`, `UPDATE insider_receipts SET amount_cents=amount_cents+1 WHERE id=$1::uuid`, `DELETE FROM insider_receipts WHERE id=$1::uuid`} {
			if _, err := pg.pool.Exec(ctx, query, receipt.ID); err == nil {
				t.Fatal("receipt guard permitted restoration or financial mutation")
			}
		}
	}
}
