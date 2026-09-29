package insider

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStandaloneArticlePurchaseAndReversal(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	store := NewMemoryStore(publication)
	now := time.Now().UTC()
	settlement := ArticlePurchaseCommerceEvent{
		EventID: "stripe:article-one", Kind: OpenAccessSettled, ProductCode: openAccessArticleProduct,
		PublicationID: publication.ID, SourceReference: "service-purchase:article-one", PersonID: "reader-one",
		AmountCents: DefaultArticleUnlockCents, OccurredAt: now,
	}
	if err := store.ApplyArticlePurchaseEvent(context.Background(), settlement); err != nil {
		t.Fatal(err)
	}
	if allowed, _ := store.HasPaidAccess(context.Background(), settlement.PersonID, publication.ID, now.Add(time.Minute)); !allowed {
		t.Fatal("article settlement did not grant access")
	}
	if err := store.ApplyArticlePurchaseEvent(context.Background(), settlement); err != nil {
		t.Fatalf("exact replay: %v", err)
	}
	conflict := settlement
	conflict.PersonID = "another-reader"
	if err := store.ApplyArticlePurchaseEvent(context.Background(), conflict); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("changed replay = %v", err)
	}
	reversal := ArticlePurchaseCommerceEvent{
		EventID: "stripe:article-refund-one", Kind: OpenAccessReversed, ProductCode: openAccessArticleProduct,
		PublicationID: publication.ID, SourceReference: settlement.SourceReference, PersonID: settlement.PersonID,
		AmountCents: settlement.AmountCents, ReversesEventID: settlement.EventID, OccurredAt: now.Add(time.Hour),
	}
	reversal.AccessAction = "retain"
	if err := store.ApplyArticlePurchaseEvent(context.Background(), reversal); err != nil {
		t.Fatal(err)
	}
	if allowed, _ := store.HasPaidAccess(context.Background(), settlement.PersonID, publication.ID, now.Add(2*time.Hour)); !allowed {
		t.Fatal("retain refund revoked article")
	}
	reversal.AccessAction = "revoke"
	if err := store.ApplyArticlePurchaseEvent(context.Background(), reversal); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatal("article access decision rewritten", err)
	}
	reversal.EventID += "-second"
	if err := store.ApplyArticlePurchaseEvent(context.Background(), reversal); err != nil {
		t.Fatal(err)
	}
	if allowed, _ := store.HasPaidAccess(context.Background(), settlement.PersonID, publication.ID, now.Add(2*time.Hour)); allowed {
		t.Fatal("reversed article purchase still grants access")
	}
}
