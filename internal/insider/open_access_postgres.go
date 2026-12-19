package insider

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const openAccessCampaignSelect = `SELECT publication_id::text,state,target_cents,article_price_cents,production_cost_cents,funded_cents,contributor_count,named_contributors,anonymous_contributor_count,created_at,updated_at,unlocked_at FROM insider_open_access_campaigns`

func (store *PostgresStore) OpenAccessCampaign(ctx context.Context, publicationID string) (*OpenAccessCampaign, error) {
	campaign, err := scanOpenAccessCampaign(store.pool.QueryRow(ctx, openAccessCampaignSelect+` WHERE publication_id=$1::uuid`, publicationID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return campaign, err
}

func (store *PostgresStore) ConfigureOpenAccessCampaign(ctx context.Context, publicationID string, campaign *OpenAccessCampaign) error {
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var access AccessLevel
	var publicAt *time.Time
	if err := tx.QueryRow(ctx, `SELECT access,public_at FROM insider_publications WHERE id=$1::uuid FOR UPDATE`, publicationID).Scan(&access, &publicAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	existing, existingErr := scanOpenAccessCampaign(tx.QueryRow(ctx, openAccessCampaignSelect+` WHERE publication_id=$1::uuid FOR UPDATE`, publicationID))
	if existingErr != nil && !errors.Is(existingErr, pgx.ErrNoRows) {
		return existingErr
	}
	hasEvents := false
	if existingErr == nil {
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_open_access_contribution_events WHERE publication_id=$1::uuid)`, publicationID).Scan(&hasEvents); err != nil {
			return err
		}
	}
	if campaign == nil {
		if existingErr == nil && (hasEvents || existing.FundedCents > 0 || existing.State == OpenAccessUnlocked) {
			return ErrOpenAccessLocked
		}
		if _, err := tx.Exec(ctx, `DELETE FROM insider_open_access_campaigns WHERE publication_id=$1::uuid`, publicationID); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	configured := cloneOpenAccessCampaign(campaign)
	configured.PublicationID = publicationID
	configured.State = OpenAccessFunding
	configured.FundedCents = 0
	configured.ContributorCount = 0
	configured.NamedContributors = nil
	configured.AnonymousContributorCount = 0
	configured.UnlockedAt = nil
	if err := configured.Validate(); err != nil {
		return err
	}
	if access != AccessMembers || publicAt != nil {
		return errors.New("open access funding requires a member-only publication without a scheduled public release")
	}
	if existingErr == nil && (hasEvents || existing.FundedCents > 0 || existing.State == OpenAccessUnlocked) {
		if existing.TargetCents == configured.TargetCents && existing.ArticlePriceCents == configured.ArticlePriceCents && existing.ProductionCostCents == configured.ProductionCostCents {
			return tx.Commit(ctx)
		}
		return ErrOpenAccessLocked
	}
	now := time.Now().UTC()
	_, err = tx.Exec(ctx, `
		INSERT INTO insider_open_access_campaigns(
		  publication_id,state,target_cents,article_price_cents,production_cost_cents,
		  funded_cents,contributor_count,named_contributors,anonymous_contributor_count,created_at,updated_at,unlocked_at
		) VALUES($1::uuid,'funding',$2,$3,$4,0,0,'[]'::jsonb,0,$5,$5,NULL)
		ON CONFLICT(publication_id) DO UPDATE SET
		  state='funding',target_cents=excluded.target_cents,article_price_cents=excluded.article_price_cents,
		  production_cost_cents=excluded.production_cost_cents,funded_cents=0,contributor_count=0,
		  named_contributors='[]'::jsonb,anonymous_contributor_count=0,updated_at=excluded.updated_at,unlocked_at=NULL
	`, publicationID, configured.TargetCents, configured.ArticlePriceCents, configured.ProductionCostCents, now)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) ApplyOpenAccessEvent(ctx context.Context, event OpenAccessContributionEvent) (*OpenAccessCampaign, bool, error) {
	if err := event.Validate(); err != nil {
		return nil, false, err
	}
	if event.OccurredAt.IsZero() {
		event.OccurredAt = time.Now().UTC()
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, event.PersonID); err != nil {
		return nil, false, err
	}
	var deleted bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)`, event.PersonID).Scan(&deleted); err != nil {
		return nil, false, err
	}
	if deleted && event.PublicCredit != nil {
		event = cloneOpenAccessEvent(event)
		event.PublicCredit.PublicID = ""
		event.PublicCredit.ProfileURL = ""
	}
	campaign, err := scanOpenAccessCampaign(tx.QueryRow(ctx, openAccessCampaignSelect+` WHERE publication_id=$1::uuid FOR UPDATE`, event.PublicationID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, ErrNotFound
	}
	if err != nil {
		return nil, false, err
	}
	existing, existingErr := loadOpenAccessEvent(ctx, tx, event.EventID)
	if existingErr == nil {
		if !sameOpenAccessEvent(existing, event) {
			return nil, false, ErrOpenAccessConflict
		}
		return campaign, false, tx.Commit(ctx)
	}
	if !errors.Is(existingErr, pgx.ErrNoRows) {
		return nil, false, existingErr
	}
	var publication Publication
	if err := tx.QueryRow(ctx, `SELECT id::text,status,access,public_at FROM insider_publications WHERE id=$1::uuid FOR UPDATE`, event.PublicationID).Scan(&publication.ID, &publication.Status, &publication.Access, &publication.PublicAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, false, ErrNotFound
		}
		return nil, false, err
	}
	events, err := loadOpenAccessEvents(ctx, tx, event.PublicationID)
	if err != nil {
		return nil, false, err
	}
	eventMap := make(map[string]OpenAccessContributionEvent, len(events))
	for _, existingEvent := range events {
		eventMap[existingEvent.EventID] = existingEvent
	}
	if err := validateOpenAccessEventAgainstCampaign(event, campaign, &publication, eventMap); err != nil {
		return nil, false, err
	}
	var publicCredit []byte
	if event.PublicCredit != nil {
		publicCredit, err = json.Marshal(event.PublicCredit)
		if err != nil {
			return nil, false, err
		}
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO insider_open_access_contribution_events(
		  event_id,publication_id,event_kind,source_kind,source_reference,person_id,
		  amount_cents,reverses_event_id,public_credit,occurred_at,access_starts_at,access_ends_at,access_action
		) VALUES($1,$2::uuid,$3,$4,$5,$6,$7,NULLIF($8,''),$9,$10,$11,$12,$13)
	`, event.EventID, event.PublicationID, event.Kind, event.Source, event.SourceReference,
		event.PersonID, event.AmountCents, event.ReversesEventID, nullableJSON(publicCredit), event.OccurredAt,
		nullableTime(event.AccessStartsAt), nullableTime(event.AccessEndsAt), event.AccessAction)
	if err != nil {
		return nil, false, err
	}
	if err := applyPostgresAccessGrant(ctx, tx, event); err != nil {
		return nil, false, err
	}
	events = append(events, event)
	funded, contributors, named, anonymous := openAccessTotals(events)
	now := time.Now().UTC()
	campaign.FundedCents = funded
	campaign.UpdatedAt = now
	unlocked := false
	if campaign.State == OpenAccessFunding {
		campaign.ContributorCount = contributors
		campaign.NamedContributors = named
		campaign.AnonymousContributorCount = anonymous
		if funded >= campaign.TargetCents {
			unlocked = true
			campaign.State = OpenAccessUnlocked
			campaign.UnlockedAt = &now
			currentNamedJSON, marshalErr := json.Marshal(named)
			if marshalErr != nil {
				return nil, false, marshalErr
			}
			_, err = tx.Exec(ctx, `
				UPDATE insider_publications SET
				  access='public',public_at=NULL,public_access_credit=NULL,public_access_credits=$2,
				  public_access_contributor_count=$3,updated_at=$4
				WHERE id=$1::uuid
			`, event.PublicationID, currentNamedJSON, contributors, now)
			if err != nil {
				return nil, false, err
			}
		}
	} else if event.Kind == OpenAccessSettled {
		// Accept a payment that was already in flight when the target was
		// crossed. The article stays public and the contributor roll grows.
		contributors, named, anonymous = openAccessHistoricalContributors(events)
		campaign.ContributorCount = contributors
		campaign.NamedContributors = named
		campaign.AnonymousContributorCount = anonymous
		currentNamedJSON, marshalErr := json.Marshal(named)
		if marshalErr != nil {
			return nil, false, marshalErr
		}
		_, err = tx.Exec(ctx, `
			UPDATE insider_publications SET
			  public_access_credits=$2,public_access_contributor_count=$3,updated_at=$4
			WHERE id=$1::uuid
		`, event.PublicationID, currentNamedJSON, contributors, now)
		if err != nil {
			return nil, false, err
		}
	}
	campaignNamedJSON, err := json.Marshal(campaign.NamedContributors)
	if err != nil {
		return nil, false, err
	}
	_, err = tx.Exec(ctx, `
		UPDATE insider_open_access_campaigns SET
		  state=$2,funded_cents=$3,contributor_count=$4,named_contributors=$5,
		  anonymous_contributor_count=$6,updated_at=$7,unlocked_at=$8
		WHERE publication_id=$1::uuid
	`, event.PublicationID, campaign.State, campaign.FundedCents, campaign.ContributorCount,
		campaignNamedJSON, campaign.AnonymousContributorCount, campaign.UpdatedAt, campaign.UnlockedAt)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, false, err
	}
	return campaign, unlocked, nil
}

type openAccessQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func scanOpenAccessCampaign(row rowScanner) (*OpenAccessCampaign, error) {
	campaign := new(OpenAccessCampaign)
	var named []byte
	err := row.Scan(&campaign.PublicationID, &campaign.State, &campaign.TargetCents,
		&campaign.ArticlePriceCents, &campaign.ProductionCostCents, &campaign.FundedCents,
		&campaign.ContributorCount, &named, &campaign.AnonymousContributorCount,
		&campaign.CreatedAt, &campaign.UpdatedAt, &campaign.UnlockedAt)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(named, &campaign.NamedContributors); err != nil {
		return nil, err
	}
	return campaign, nil
}

func loadOpenAccessEvent(ctx context.Context, queryer openAccessQueryer, eventID string) (OpenAccessContributionEvent, error) {
	var event OpenAccessContributionEvent
	var publicCredit []byte
	var accessStartsAt, accessEndsAt *time.Time
	err := queryer.QueryRow(ctx, `
		SELECT event_id,publication_id::text,event_kind,source_kind,source_reference,person_id,
		       amount_cents,coalesce(reverses_event_id,''),public_credit,occurred_at,
		       access_starts_at,access_ends_at,access_action
		FROM insider_open_access_contribution_events WHERE event_id=$1
	`, eventID).Scan(&event.EventID, &event.PublicationID, &event.Kind, &event.Source,
		&event.SourceReference, &event.PersonID, &event.AmountCents, &event.ReversesEventID,
		&publicCredit, &event.OccurredAt, &accessStartsAt, &accessEndsAt, &event.AccessAction)
	if err != nil {
		return event, err
	}
	if accessStartsAt != nil {
		event.AccessStartsAt = *accessStartsAt
	}
	if accessEndsAt != nil {
		event.AccessEndsAt = *accessEndsAt
	}
	if len(publicCredit) > 0 {
		event.PublicCredit = new(PublicAccessCredit)
		if err := json.Unmarshal(publicCredit, event.PublicCredit); err != nil {
			return event, err
		}
	}
	return event, nil
}

func loadOpenAccessEvents(ctx context.Context, queryer openAccessQueryer, publicationID string) ([]OpenAccessContributionEvent, error) {
	rows, err := queryer.Query(ctx, `
		SELECT event_id,publication_id::text,event_kind,source_kind,source_reference,person_id,
		       amount_cents,coalesce(reverses_event_id,''),public_credit,occurred_at,
		       access_starts_at,access_ends_at,access_action
		FROM insider_open_access_contribution_events
		WHERE publication_id=$1::uuid ORDER BY recorded_at,event_id
	`, publicationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []OpenAccessContributionEvent
	for rows.Next() {
		var event OpenAccessContributionEvent
		var publicCredit []byte
		var accessStartsAt, accessEndsAt *time.Time
		if err := rows.Scan(&event.EventID, &event.PublicationID, &event.Kind, &event.Source,
			&event.SourceReference, &event.PersonID, &event.AmountCents, &event.ReversesEventID,
			&publicCredit, &event.OccurredAt, &accessStartsAt, &accessEndsAt, &event.AccessAction); err != nil {
			return nil, err
		}
		if accessStartsAt != nil {
			event.AccessStartsAt = *accessStartsAt
		}
		if accessEndsAt != nil {
			event.AccessEndsAt = *accessEndsAt
		}
		if len(publicCredit) > 0 {
			event.PublicCredit = new(PublicAccessCredit)
			if err := json.Unmarshal(publicCredit, event.PublicCredit); err != nil {
				return nil, err
			}
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func nullableTime(value time.Time) any {
	if value.IsZero() {
		return nil
	}
	return value
}
