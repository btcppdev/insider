package insider

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	MonthlyMembershipCents   int64 = 2_100
	monthlyMembershipProduct       = "insider.membership.monthly"
)

type MembershipCommerceEvent struct {
	AccessAction    string
	EventID         string
	Kind            OpenAccessEventKind
	ProductCode     string
	SourceReference string
	PersonID        string
	AmountCents     int64
	ReversesEventID string
	OccurredAt      time.Time
	AccessStartsAt  time.Time
	AccessEndsAt    time.Time
}

func (event MembershipCommerceEvent) Validate() error {
	if (event.Kind == OpenAccessSettled && event.AccessAction != "") || (event.Kind == OpenAccessReversed && event.AccessAction != "" && event.AccessAction != "retain" && event.AccessAction != "revoke") {
		return errors.New("invalid refund access action")
	}
	if strings.TrimSpace(event.EventID) == "" || len(event.EventID) > 200 || strings.TrimSpace(event.SourceReference) == "" || len(event.SourceReference) > 200 || strings.TrimSpace(event.PersonID) == "" {
		return errors.New("membership event identity is invalid")
	}
	expected := AnnualMembershipCents
	if event.ProductCode == monthlyMembershipProduct {
		expected = MonthlyMembershipCents
	} else if event.ProductCode != openAccessAnnualProduct {
		return errors.New("membership product is invalid")
	}
	if event.AmountCents != expected || event.OccurredAt.IsZero() {
		return errors.New("membership settlement amount or time is invalid")
	}
	if event.Kind == OpenAccessSettled {
		if event.ReversesEventID != "" || event.AccessStartsAt.IsZero() || !event.AccessEndsAt.After(event.AccessStartsAt) {
			return errors.New("membership term is invalid")
		}
	} else if event.Kind == OpenAccessReversed {
		if event.ReversesEventID == "" || !event.AccessStartsAt.IsZero() || !event.AccessEndsAt.IsZero() {
			return errors.New("membership reversal is invalid")
		}
	} else {
		return errors.New("membership event kind is invalid")
	}
	return nil
}

func (store *MemoryStore) ApplyMembershipEvent(_ context.Context, event MembershipCommerceEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if existing, ok := store.membershipEvents[event.EventID]; ok {
		if !sameMembershipEvent(existing, event) {
			return ErrOpenAccessConflict
		}
		return nil
	}
	if event.Kind == OpenAccessSettled {
		for _, existing := range store.membershipEvents {
			if existing.Kind == OpenAccessSettled && existing.SourceReference == event.SourceReference {
				return ErrOpenAccessConflict
			}
		}
	} else {
		original, ok := store.membershipEvents[event.ReversesEventID]
		if !ok || original.Kind != OpenAccessSettled || original.SourceReference != event.SourceReference || original.PersonID != event.PersonID || original.ProductCode != event.ProductCode || original.AmountCents != event.AmountCents {
			return errors.New("membership reversal does not match its settlement")
		}
	}
	grantEvent := OpenAccessContributionEvent{
		EventID: event.EventID, Kind: event.Kind, Source: OpenAccessAnnualMembership,
		SourceReference: event.SourceReference, PersonID: event.PersonID, AmountCents: event.AmountCents,
		OccurredAt: event.OccurredAt, AccessStartsAt: event.AccessStartsAt, AccessEndsAt: event.AccessEndsAt,
	}
	if event.AccessAction != "retain" {
		if err := store.applyAccessGrantLocked(grantEvent); err != nil {
			return err
		}
	}
	store.membershipEvents[event.EventID] = event
	return nil
}

func (store *PostgresStore) ApplyMembershipEvent(ctx context.Context, event MembershipCommerceEvent) error {
	if err := event.Validate(); err != nil {
		return err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "insider-membership:"+event.SourceReference); err != nil {
		return err
	}
	existing, err := loadMembershipEvent(ctx, tx, event.EventID)
	if err == nil {
		if !sameMembershipEvent(existing, event) {
			return ErrOpenAccessConflict
		}
		return tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if event.Kind == OpenAccessReversed {
		original, err := loadMembershipEvent(ctx, tx, event.ReversesEventID)
		if err != nil || original.Kind != OpenAccessSettled || original.SourceReference != event.SourceReference || original.PersonID != event.PersonID || original.ProductCode != event.ProductCode || original.AmountCents != event.AmountCents {
			return errors.New("membership reversal does not match its settlement")
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_membership_commerce_events(
		event_id,event_kind,product_code,source_reference,person_id,amount_cents,reverses_event_id,occurred_at,access_starts_at,access_ends_at,access_action
	) VALUES($1,$2,$3,$4,$5,$6,NULLIF($7,''),$8,$9,$10,$11)`, event.EventID, event.Kind, event.ProductCode,
		event.SourceReference, event.PersonID, event.AmountCents, event.ReversesEventID, event.OccurredAt,
		nullableTime(event.AccessStartsAt), nullableTime(event.AccessEndsAt), event.AccessAction)
	if err != nil {
		return err
	}
	grantEvent := OpenAccessContributionEvent{
		EventID: event.EventID, Kind: event.Kind, Source: OpenAccessAnnualMembership,
		SourceReference: event.SourceReference, PersonID: event.PersonID, AmountCents: event.AmountCents,
		OccurredAt: event.OccurredAt, AccessStartsAt: event.AccessStartsAt, AccessEndsAt: event.AccessEndsAt,
	}
	if event.AccessAction != "retain" {
		if err := applyPostgresAccessGrant(ctx, tx, grantEvent); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

type membershipEventQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadMembershipEvent(ctx context.Context, queryer membershipEventQueryer, eventID string) (MembershipCommerceEvent, error) {
	var event MembershipCommerceEvent
	var startsAt, endsAt *time.Time
	err := queryer.QueryRow(ctx, `SELECT event_id,event_kind,product_code,source_reference,person_id,amount_cents,
		coalesce(reverses_event_id,''),occurred_at,access_starts_at,access_ends_at,access_action
		FROM insider_membership_commerce_events WHERE event_id=$1`, eventID).Scan(&event.EventID, &event.Kind,
		&event.ProductCode, &event.SourceReference, &event.PersonID, &event.AmountCents, &event.ReversesEventID,
		&event.OccurredAt, &startsAt, &endsAt, &event.AccessAction)
	if startsAt != nil {
		event.AccessStartsAt = *startsAt
	}
	if endsAt != nil {
		event.AccessEndsAt = *endsAt
	}
	return event, err
}

func sameMembershipEvent(left, right MembershipCommerceEvent) bool {
	return left.AccessAction == right.AccessAction && left.EventID == right.EventID && left.Kind == right.Kind && left.ProductCode == right.ProductCode &&
		left.SourceReference == right.SourceReference && left.PersonID == right.PersonID && left.AmountCents == right.AmountCents &&
		left.ReversesEventID == right.ReversesEventID && left.OccurredAt.Equal(right.OccurredAt) &&
		left.AccessStartsAt.Equal(right.AccessStartsAt) && left.AccessEndsAt.Equal(right.AccessEndsAt)
}
