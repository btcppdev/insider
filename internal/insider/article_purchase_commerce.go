package insider

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type ArticlePurchaseCommerceEvent struct {
	AccessAction                                                                    string
	EventID, ProductCode, PublicationID, SourceReference, PersonID, ReversesEventID string
	Kind                                                                            OpenAccessEventKind
	AmountCents                                                                     int64
	OccurredAt                                                                      time.Time
}

func (event ArticlePurchaseCommerceEvent) Validate() error {
	if (event.Kind == OpenAccessSettled && event.AccessAction != "") || (event.Kind == OpenAccessReversed && event.AccessAction != "" && event.AccessAction != "retain" && event.AccessAction != "revoke") {
		return errors.New("invalid refund access action")
	}
	if strings.TrimSpace(event.EventID) == "" || len(event.EventID) > 200 || event.ProductCode != openAccessArticleProduct ||
		strings.TrimSpace(event.PublicationID) == "" || strings.TrimSpace(event.SourceReference) == "" || len(event.SourceReference) > 200 ||
		strings.TrimSpace(event.PersonID) == "" || event.AmountCents != DefaultArticleUnlockCents || event.OccurredAt.IsZero() {
		return errors.New("article purchase event is invalid")
	}
	if event.Kind == OpenAccessSettled && event.ReversesEventID == "" {
		return nil
	}
	if event.Kind == OpenAccessReversed && event.ReversesEventID != "" {
		return nil
	}
	return errors.New("article purchase event kind is invalid")
}

func (store *MemoryStore) ApplyArticlePurchaseEvent(_ context.Context, event ArticlePurchaseCommerceEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.publications[event.PublicationID] == nil {
		return ErrNotFound
	}
	if existing, ok := store.articlePurchaseEvents[event.EventID]; ok {
		if !sameArticlePurchaseEvent(existing, event) {
			return ErrOpenAccessConflict
		}
		return nil
	}
	if event.Kind == OpenAccessSettled {
		for _, existing := range store.articlePurchaseEvents {
			if existing.Kind == OpenAccessSettled && existing.SourceReference == event.SourceReference {
				return ErrOpenAccessConflict
			}
		}
	} else {
		original, ok := store.articlePurchaseEvents[event.ReversesEventID]
		if !ok || original.Kind != OpenAccessSettled || original.SourceReference != event.SourceReference || original.PersonID != event.PersonID || original.PublicationID != event.PublicationID {
			return errors.New("article reversal does not match its settlement")
		}
	}
	grantEvent := OpenAccessContributionEvent{EventID: event.EventID, PublicationID: event.PublicationID, Kind: event.Kind,
		Source: OpenAccessArticleUnlock, SourceReference: event.SourceReference, PersonID: event.PersonID,
		AmountCents: event.AmountCents, ReversesEventID: event.ReversesEventID, OccurredAt: event.OccurredAt}
	if event.AccessAction != "retain" {
		if err := store.applyAccessGrantLocked(grantEvent); err != nil {
			return err
		}
	}
	store.articlePurchaseEvents[event.EventID] = event
	return nil
}

func (store *PostgresStore) ApplyArticlePurchaseEvent(ctx context.Context, event ArticlePurchaseCommerceEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "insider-article:"+event.SourceReference); err != nil {
		return err
	}
	existing, err := loadArticlePurchaseEvent(ctx, tx, event.EventID)
	if err == nil {
		if !sameArticlePurchaseEvent(existing, event) {
			return ErrOpenAccessConflict
		}
		return tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if event.Kind == OpenAccessReversed {
		original, err := loadArticlePurchaseEvent(ctx, tx, event.ReversesEventID)
		if err != nil || original.Kind != OpenAccessSettled || original.SourceReference != event.SourceReference || original.PersonID != event.PersonID || original.PublicationID != event.PublicationID {
			return errors.New("article reversal does not match its settlement")
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_article_purchase_events(event_id,event_kind,publication_id,source_reference,person_id,amount_cents,reverses_event_id,occurred_at,access_action)
		VALUES($1,$2,$3::uuid,$4,$5,$6,NULLIF($7,''),$8,$9)`, event.EventID, event.Kind, event.PublicationID,
		event.SourceReference, event.PersonID, event.AmountCents, event.ReversesEventID, event.OccurredAt, event.AccessAction)
	if err != nil {
		return err
	}
	grantEvent := OpenAccessContributionEvent{EventID: event.EventID, PublicationID: event.PublicationID, Kind: event.Kind,
		Source: OpenAccessArticleUnlock, SourceReference: event.SourceReference, PersonID: event.PersonID,
		AmountCents: event.AmountCents, ReversesEventID: event.ReversesEventID, OccurredAt: event.OccurredAt}
	if event.AccessAction != "retain" {
		if err := applyPostgresAccessGrant(ctx, tx, grantEvent); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func loadArticlePurchaseEvent(ctx context.Context, queryer membershipEventQueryer, eventID string) (ArticlePurchaseCommerceEvent, error) {
	var event ArticlePurchaseCommerceEvent
	err := queryer.QueryRow(ctx, `SELECT event_id,event_kind,'insider.article',publication_id::text,source_reference,person_id,amount_cents,
		coalesce(reverses_event_id,''),occurred_at,access_action FROM insider_article_purchase_events WHERE event_id=$1`, eventID).Scan(&event.EventID,
		&event.Kind, &event.ProductCode, &event.PublicationID, &event.SourceReference, &event.PersonID, &event.AmountCents, &event.ReversesEventID, &event.OccurredAt, &event.AccessAction)
	return event, err
}

func sameArticlePurchaseEvent(left, right ArticlePurchaseCommerceEvent) bool {
	return left.AccessAction == right.AccessAction && left.EventID == right.EventID && left.Kind == right.Kind && left.ProductCode == right.ProductCode && left.PublicationID == right.PublicationID &&
		left.SourceReference == right.SourceReference && left.PersonID == right.PersonID && left.AmountCents == right.AmountCents &&
		left.ReversesEventID == right.ReversesEventID && left.OccurredAt.Equal(right.OccurredAt)
}
