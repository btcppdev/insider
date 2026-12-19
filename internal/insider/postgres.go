package insider

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type PostgresStore struct{ pool *pgxpool.Pool }

func OpenPostgres(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	config.MaxConns = 10
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

func (store *PostgresStore) Close() { store.pool.Close() }

func (store *PostgresStore) Migrate(ctx context.Context) error {
	if _, err := store.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS insider_schema_migrations (version text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("bootstrap migration table: %w", err)
	}
	entries, err := migrationFiles.ReadDir("migrations")
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		var applied bool
		err := store.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_schema_migrations WHERE version=$1)`, entry.Name()).Scan(&applied)
		if err != nil {
			return fmt.Errorf("check migration %s: %w", entry.Name(), err)
		}
		if applied {
			continue
		}
		contents, err := migrationFiles.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return err
		}
		tx, err := store.pool.Begin(ctx)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, string(contents)); err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO insider_schema_migrations(version) VALUES($1) ON CONFLICT DO NOTHING`, entry.Name())
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("apply migration %s: %w", entry.Name(), err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit migration %s: %w", entry.Name(), err)
		}
	}
	return nil
}

func (store *PostgresStore) List(ctx context.Context, includeDrafts bool) ([]*Publication, error) {
	query := publicationSelect
	if !includeDrafts {
		query += ` WHERE status='published' AND kind <> 'digest'`
	}
	query += ` ORDER BY coalesce(published_at, publish_at, updated_at) DESC`
	rows, err := store.pool.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPublications(rows)
}

func (store *PostgresStore) GetBySlug(ctx context.Context, slug string) (*Publication, error) {
	return store.get(ctx, publicationSelect+` WHERE slug=$1 AND kind <> 'digest'`, slug)
}
func (store *PostgresStore) GetByID(ctx context.Context, id string) (*Publication, error) {
	return store.get(ctx, publicationSelect+` WHERE id=$1::uuid`, id)
}

func (store *PostgresStore) NostrSigning(ctx context.Context, publicationID string) (*NostrSigning, error) {
	return scanNostrSigning(store.pool.QueryRow(ctx, nostrSigningSelect+` WHERE publication_id=$1::uuid`, publicationID))
}

func (store *PostgresStore) BeginNostrSigning(ctx context.Context, signing *NostrSigning) error {
	if signing == nil {
		return errors.New("Nostr signing request is required")
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	publication, err := scanPublication(tx.QueryRow(ctx, publicationSelect+` WHERE id=$1::uuid FOR UPDATE`, signing.PublicationID))
	if err != nil {
		return err
	}
	unsigned, err := json.Marshal(signing.UnsignedEvent)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO insider_nostr_signings(
		  publication_id,request_id,state,source_digest,unsigned_event,authorization_url,
		  requested_by,last_error,requested_at,updated_at
		) VALUES($1::uuid,$2::uuid,$3,$4,$5::jsonb,$6,$7,$8,$9,$10)
		ON CONFLICT(publication_id) DO UPDATE SET
		  request_id=excluded.request_id,state=excluded.state,source_digest=excluded.source_digest,
		  unsigned_event=excluded.unsigned_event,signed_event=NULL,authorization_url=excluded.authorization_url,
		  event_id='',signer_pubkey='',requested_by=excluded.requested_by,last_error=excluded.last_error,
		  requested_at=excluded.requested_at,signed_at=NULL,updated_at=excluded.updated_at
	`, signing.PublicationID, signing.RequestID, signing.State, signing.SourceDigest, unsigned,
		signing.AuthorizationURL, signing.RequestedBy, boundedError(signing.LastError),
		signing.RequestedAt, signing.UpdatedAt)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE insider_publications SET nostr_approval_required=$2 WHERE id=$1::uuid`, publication.ID, scheduledNostrApprovalRequired(publication, signing)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) UpdateNostrSigning(ctx context.Context, signing *NostrSigning) error {
	if signing == nil {
		return ErrNotFound
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	publication, err := scanPublication(tx.QueryRow(ctx, publicationSelect+` WHERE id=$1::uuid FOR UPDATE`, signing.PublicationID))
	if err != nil {
		return err
	}
	unsigned, err := json.Marshal(signing.UnsignedEvent)
	if err != nil {
		return err
	}
	var signed any
	if signing.SignedEvent != nil {
		encoded, marshalErr := json.Marshal(signing.SignedEvent)
		if marshalErr != nil {
			return marshalErr
		}
		signed = encoded
	}
	result, err := tx.Exec(ctx, `
		UPDATE insider_nostr_signings SET state=$3,source_digest=$4,unsigned_event=$5::jsonb,
		  signed_event=$6::jsonb,authorization_url=$7,event_id=$8,signer_pubkey=$9,
		  last_error=$10,signed_at=$11,updated_at=$12
		WHERE publication_id=$1::uuid AND request_id=$2::uuid
	`, signing.PublicationID, signing.RequestID, signing.State, signing.SourceDigest, unsigned,
		signed, signing.AuthorizationURL, signing.EventID, signing.SignerPubKey,
		boundedError(signing.LastError), signing.SignedAt, signing.UpdatedAt)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	if _, err = tx.Exec(ctx, `UPDATE insider_publications SET nostr_approval_required=$2 WHERE id=$1::uuid`, publication.ID, scheduledNostrApprovalRequired(publication, signing)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) get(ctx context.Context, query string, argument any) (*Publication, error) {
	publication, err := scanPublication(store.pool.QueryRow(ctx, query, argument))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return publication, err
}

func (store *PostgresStore) Save(ctx context.Context, publication *Publication) error {
	if err := publication.Validate(); err != nil {
		return err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if publication.ID != "" {
		var id string
		if err = tx.QueryRow(ctx, `SELECT id::text FROM insider_publications WHERE id=$1::uuid FOR UPDATE`, publication.ID).Scan(&id); err != nil {
			return err
		}
	}
	if err = savePublication(ctx, tx, publication); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type publicationQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func savePublication(ctx context.Context, target publicationQuerier, publication *Publication) error {
	publication.NostrApprovalRequired = false
	if publication.Status == StatusScheduled && publication.DeliversTo(DestinationNostr) {
		var signing *NostrSigning
		if publication.ID != "" {
			var err error
			signing, err = scanNostrSigning(target.QueryRow(ctx, nostrSigningSelect+` WHERE publication_id=$1::uuid`, publication.ID))
			if err != nil && !errors.Is(err, pgx.ErrNoRows) && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		publication.NostrApprovalRequired = scheduledNostrApprovalRequired(publication, signing)
	}
	podcastMetadata, _ := json.Marshal(publication.Podcast)
	digestLinks, _ := json.Marshal(publication.DigestLinks)
	if publication.DigestLinks == nil {
		digestLinks = []byte("{}")
	}
	authors, _ := json.Marshal(publication.Authors)
	contributors, _ := json.Marshal(append([]Author{}, publication.Contributors...))
	var pendingRevision []byte
	if publication.PendingRevision != nil {
		pendingRevision, _ = json.Marshal(storedEditorialRevision{Publication: publication.PendingRevision, AuthorID: publication.RevisionAuthorID})
	}
	var media []byte
	if publication.Media != nil {
		media, _ = json.Marshal(publication.Media)
	}
	var publicAccessCredit []byte
	if publication.PublicAccessCredit != nil {
		publicAccessCredit, _ = json.Marshal(publication.PublicAccessCredit)
	}
	publicCredits := append([]PublicAccessCredit{}, publication.PublicAccessCredits...)
	publicAccessCredits, _ := json.Marshal(publicCredits)
	destinations := destinationStrings(publication.Destinations)
	if destinations == nil {
		destinations = []string{}
	}
	tags := append([]string{}, publication.Tags...)
	emailStreams := append([]string{}, publication.EmailStreams...)
	if publication.ID == "" {
		return target.QueryRow(ctx, `
			INSERT INTO insider_publications(
				slug,kind,status,access,series,access_reason,title,dek,markdown,html,
				cover_url,cover_alt,tags,authors,media,podcast_guid,publish_at,published_at,public_at,
				destinations,email_streams,email_subject,email_preview,email_send_at,
				permanent_paywall_acknowledged,public_access_credit,public_access_credits,
				public_access_contributor_count,contributors,pending_revision,revision_author,digest_links,x_format,podcast_metadata,nostr_approval_required,x_cover_position
			) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32::jsonb,$33,$34::jsonb,$35,$36)
			RETURNING id::text,created_at,updated_at
		`, publication.Slug, publication.Kind, publication.Status, publication.Access, publication.Series,
			publication.AccessReason, publication.Title, publication.Dek, publication.Markdown, publication.HTML,
			publication.CoverURL, publication.CoverAlt, tags, authors, nullableJSON(media), publication.PodcastGUID, publication.PublishAt,
			publication.PublishedAt, publication.PublicAt, destinations, emailStreams,
			publication.EmailSubject, publication.EmailPreview, publication.EmailSendAt,
			publication.PermanentPaywallAcknowledged, nullableJSON(publicAccessCredit), publicAccessCredits,
			publication.PublicAccessContributorCount, contributors, nullableJSON(pendingRevision), publication.RevisionAuthor, nonemptyJSONObject(digestLinks), publication.XFormat, podcastMetadata, publication.NostrApprovalRequired, publication.XCoverPosition,
		).Scan(&publication.ID, &publication.CreatedAt, &publication.UpdatedAt)
	}
	return target.QueryRow(ctx, `
		UPDATE insider_publications SET
			slug=$2,kind=$3,status=$4,access=$5,series=$6,access_reason=$7,title=$8,dek=$9,
			markdown=$10,html=$11,cover_url=$12,cover_alt=$13,tags=$14,authors=$15,media=$16,
			podcast_guid=$17,publish_at=$18,published_at=$19,public_at=$20,destinations=$21,email_streams=$22,
			email_subject=$23,email_preview=$24,email_send_at=$25,
			permanent_paywall_acknowledged=$26,public_access_credit=$27,public_access_credits=$28,
			public_access_contributor_count=$29,contributors=$30,pending_revision=$31,revision_author=$32,digest_links=$33::jsonb,x_format=$34,podcast_metadata=$35::jsonb,nostr_approval_required=$36,x_cover_position=$37,updated_at=now()
		WHERE id=$1::uuid RETURNING updated_at
	`, publication.ID, publication.Slug, publication.Kind, publication.Status, publication.Access,
		publication.Series, publication.AccessReason, publication.Title, publication.Dek, publication.Markdown,
		publication.HTML, publication.CoverURL, publication.CoverAlt, tags, authors, nullableJSON(media),
		publication.PodcastGUID, publication.PublishAt, publication.PublishedAt, publication.PublicAt, destinations, emailStreams,
		publication.EmailSubject, publication.EmailPreview, publication.EmailSendAt,
		publication.PermanentPaywallAcknowledged, nullableJSON(publicAccessCredit), publicAccessCredits,
		publication.PublicAccessContributorCount, contributors, nullableJSON(pendingRevision), publication.RevisionAuthor, nonemptyJSONObject(digestLinks), publication.XFormat, podcastMetadata, publication.NostrApprovalRequired, publication.XCoverPosition,
	).Scan(&publication.UpdatedAt)
}

func (store *PostgresStore) Search(ctx context.Context, query string, limit int) ([]*Publication, error) {
	// A nonpositive limit returns all matches, as in MemoryStore.Search.
	var rowLimit *int
	if limit > 0 {
		rowLimit = &limit
	}
	rows, err := store.pool.Query(ctx, publicationSelect+` WHERE status='published' AND kind <> 'digest' AND (search_document @@ websearch_to_tsquery('english',$1) OR (public_at <= now() AND to_tsvector('english',coalesce(markdown,'')) @@ websearch_to_tsquery('english',$1)) OR similarity(title,$1) > 0.15 OR similarity(dek,$1) > 0.12) ORDER BY greatest(ts_rank_cd(search_document,websearch_to_tsquery('english',$1)),CASE WHEN public_at <= now() THEN ts_rank_cd(to_tsvector('english',coalesce(markdown,'')),websearch_to_tsquery('english',$1)) ELSE 0 END,similarity(title,$1),similarity(dek,$1)) DESC,published_at DESC LIMIT $2`, query, rowLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanPublications(rows)
}

func (store *PostgresStore) ReplaceDeliveries(ctx context.Context, publicationID string, deliveries []*Delivery) error {
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, delivery := range deliveries {
		normalizeDelivery(delivery)
		_, err = tx.Exec(ctx, `
			INSERT INTO insider_deliveries(
				id,publication_id,destination,status,external_id,attempts,last_error,idempotency_key,
				available_at,lease_until,leased_by,max_attempts,completed_at,payload,created_at,updated_at
			) VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14::jsonb,$15,$16)
			ON CONFLICT(publication_id,destination) DO UPDATE SET
				status=excluded.status,external_id=excluded.external_id,attempts=excluded.attempts,
				last_error=excluded.last_error,available_at=excluded.available_at,
				lease_until=excluded.lease_until,leased_by=excluded.leased_by,
				max_attempts=excluded.max_attempts,completed_at=excluded.completed_at,
				payload=excluded.payload,updated_at=excluded.updated_at
		`, delivery.ID, publicationID, delivery.Destination, delivery.Status, delivery.ExternalID,
			delivery.Attempts, boundedError(delivery.LastError), delivery.IdempotencyKey, delivery.AvailableAt,
			delivery.LeaseUntil, delivery.LeasedBy, delivery.MaxAttempts, delivery.CompletedAt,
			nonemptyJSONObject(delivery.Payload), delivery.CreatedAt, delivery.UpdatedAt)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) Deliveries(ctx context.Context, publicationID string) ([]*Delivery, error) {
	rows, err := store.pool.Query(ctx, deliverySelect+` WHERE publication_id=$1::uuid ORDER BY created_at`, publicationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deliveries []*Delivery
	for rows.Next() {
		delivery, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		deliveries = append(deliveries, delivery)
	}
	return deliveries, rows.Err()
}

func (store *PostgresStore) RecordOpen(ctx context.Context, event OpenEvent) error {
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if event.RecipientHash != "" {
		if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-open:'||$1,0))`, event.RecipientHash); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_email_open_events(publication_id,token_hash,recipient_hash,opened_at,user_agent_hash)
 SELECT $1::uuid,$2,$3,$4,$5 WHERE NOT EXISTS(SELECT 1 FROM insider_deleted_tracking_recipients WHERE recipient_hash=$3)`, event.PublicationID, event.TokenHash, event.RecipientHash, event.OpenedAt, event.UserAgentHash)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) Stats(ctx context.Context, publicationID string) (PublicationStats, error) {
	var stats PublicationStats
	err := store.pool.QueryRow(ctx, `
		SELECT coalesce(m.recipient_count,0),coalesce(m.scheduled_count,0),coalesce(m.sent_count,0),
		  coalesce(m.delivered_count,0),coalesce(m.bounced_count,0),coalesce(m.complained_count,0),
		  coalesce(m.estimated_unique_opens,0)+count(DISTINCT o.token_hash)::int,
		  coalesce(m.estimated_total_opens,0)+count(o.id)::int,coalesce(m.web_views,0),
		  coalesce(m.campaign_status,''),coalesce(m.campaign_last_error,'')
		FROM insider_publications p
		LEFT JOIN insider_publication_metrics m ON m.publication_id=p.id
		LEFT JOIN insider_email_open_events o ON o.publication_id=p.id
		WHERE p.id=$1::uuid
		GROUP BY m.recipient_count,m.scheduled_count,m.sent_count,m.delivered_count,m.bounced_count,
		  m.complained_count,m.estimated_unique_opens,m.estimated_total_opens,m.web_views,
		  m.campaign_status,m.campaign_last_error
	`, publicationID).Scan(&stats.Recipients, &stats.Scheduled, &stats.Sent, &stats.Delivered,
		&stats.Bounced, &stats.Complained, &stats.UniqueOpens, &stats.TotalOpens, &stats.WebViews,
		&stats.CampaignStatus, &stats.CampaignLastError)
	if errors.Is(err, pgx.ErrNoRows) {
		return stats, ErrNotFound
	}
	return stats, err
}

func (store *PostgresStore) PublishNow(ctx context.Context, publication *Publication) error {
	if err := publication.ValidatePublicationPolicy(); err != nil {
		return err
	}
	now := time.Now().UTC()
	publication.Status = StatusPublished
	publishedAt := now
	if publication.PublishedAt != nil {
		publishedAt = publication.PublishedAt.UTC()
	}
	publication.PublishAt = &publishedAt
	publication.PublishedAt = &publishedAt
	publication.HTML = string(RenderMarkdown(publication.Markdown))
	if err := publication.Validate(); err != nil {
		return err
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := requireOpenServiceTx(ctx, tx, now); err != nil {
		return err
	}
	if publication.ID != "" {
		current, err := scanPublication(tx.QueryRow(ctx, publicationSelect+` WHERE id=$1::uuid FOR UPDATE`, publication.ID))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if current != nil && !current.UpdatedAt.Equal(publication.UpdatedAt) {
			return ErrEditorialConflict
		}
	}
	if err := savePublication(ctx, tx, publication); err != nil {
		return err
	}
	if err := insertPlannedDeliveries(ctx, tx, publication, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) PublishDue(ctx context.Context, now time.Time, limit int) ([]*Publication, error) {
	if limit <= 0 {
		limit = 20
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := requireOpenServiceTx(ctx, tx, now); err != nil {
		if errors.Is(err, ErrServiceClosed) {
			return nil, nil
		}
		return nil, err
	}
	rows, err := tx.Query(ctx, publicationSelect+`
		WHERE (status='scheduled' AND NOT nostr_approval_required AND publish_at <= $1)
		   OR (status='published' AND (
			(kind <> 'digest' AND NOT EXISTS (SELECT 1 FROM insider_deliveries d WHERE d.publication_id=insider_publications.id AND d.destination='web'))
			OR ('email'=ANY(destinations) AND NOT EXISTS (SELECT 1 FROM insider_deliveries d WHERE d.publication_id=insider_publications.id AND d.destination='email'))
			OR ('nostr'=ANY(destinations) AND NOT EXISTS (SELECT 1 FROM insider_deliveries d WHERE d.publication_id=insider_publications.id AND d.destination='nostr'))
			OR ('x'=ANY(destinations) AND NOT EXISTS (SELECT 1 FROM insider_deliveries d WHERE d.publication_id=insider_publications.id AND d.destination='x'))
			OR ('youtube'=ANY(destinations) AND NOT EXISTS (SELECT 1 FROM insider_deliveries d WHERE d.publication_id=insider_publications.id AND d.destination='youtube'))
			OR (kind='podcast' AND (access='public' OR public_at <= $1) AND NOT EXISTS (SELECT 1 FROM insider_deliveries d WHERE d.publication_id=insider_publications.id AND d.destination='podcast_rss'))
		   ))
		ORDER BY coalesce(publish_at, published_at, updated_at)
		FOR UPDATE SKIP LOCKED LIMIT $2
	`, now, limit)
	if err != nil {
		return nil, err
	}
	publications, err := scanPublications(rows)
	rows.Close()
	if err != nil {
		return nil, err
	}
	for _, publication := range publications {
		if publication.Status == StatusScheduled {
			publication.Status = StatusPublished
			publishedAt := now
			if publication.PublishAt != nil {
				publishedAt = publication.PublishAt.UTC()
			}
			publication.PublishedAt = &publishedAt
			publication.HTML = string(RenderMarkdown(publication.Markdown))
			if err := savePublication(ctx, tx, publication); err != nil {
				return nil, err
			}
		}
		if err := insertPlannedDeliveries(ctx, tx, publication, now); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return publications, nil
}

func (store *PostgresStore) ClaimDeliveries(ctx context.Context, worker string, now time.Time, lease time.Duration, limit int) ([]*Delivery, error) {
	if limit <= 0 {
		limit = 10
	}
	if lease <= 0 {
		lease = time.Minute
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, deliverySelect+`
		WHERE destination NOT IN ('web','podcast_rss')
		  AND NOT EXISTS(SELECT 1 FROM insider_service_closure WHERE closes_at<=$1)
		  AND available_at <= $1
		  AND attempts < max_attempts
		  AND (status IN ('pending','failed') OR (status='processing' AND lease_until <= $1))
		  AND EXISTS (
			SELECT 1 FROM insider_publications selected
			WHERE selected.id=insider_deliveries.publication_id
			  AND insider_deliveries.destination=ANY(selected.destinations)
		  )
		  AND (EXISTS (SELECT 1 FROM insider_publications digest WHERE digest.id=insider_deliveries.publication_id AND digest.kind='digest' AND digest.status='published') OR EXISTS (
			SELECT 1 FROM insider_deliveries web
			WHERE web.publication_id=insider_deliveries.publication_id
			  AND web.destination='web' AND web.status='published'
		  ))
		ORDER BY available_at, created_at
		FOR UPDATE SKIP LOCKED LIMIT $2
	`, now, limit)
	if err != nil {
		return nil, err
	}
	var claimed []*Delivery
	var previous []DeliveryStatus
	for rows.Next() {
		delivery, scanErr := scanDelivery(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		previous = append(previous, delivery.Status)
		claimed = append(claimed, delivery)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	leaseUntil := now.Add(lease)
	for index, delivery := range claimed {
		delivery.Status = DeliveryProcessing
		delivery.Attempts++
		delivery.LeasedBy = worker
		delivery.LeaseUntil = &leaseUntil
		delivery.UpdatedAt = now
		if _, err := tx.Exec(ctx, `
			UPDATE insider_deliveries SET status='processing',attempts=attempts+1,leased_by=$2,lease_until=$3,updated_at=$4
			WHERE id=$1::uuid
		`, delivery.ID, worker, leaseUntil, now); err != nil {
			return nil, err
		}
		if err := insertDeliveryEvent(ctx, tx, delivery.ID, previous[index], DeliveryProcessing, delivery.Attempts, "claimed by "+worker); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return claimed, nil
}

func (store *PostgresStore) UpdateDelivery(ctx context.Context, update *Delivery) error {
	if update == nil || update.ID == "" || update.PublicationID == "" || update.LeasedBy == "" {
		return ErrNotFound
	}
	if update.Status != DeliveryAccepted && update.Status != DeliveryPublished && update.Status != DeliveryFailed && update.Status != DeliveryWaitingConfig && update.Status != DeliveryNeedsReview && !(update.Status == DeliveryPending && update.Destination == DestinationYouTube) {
		return fmt.Errorf("unsupported completed delivery status %q", update.Status)
	}
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var previous DeliveryStatus
	var leasedBy string
	err = tx.QueryRow(ctx, `SELECT status,leased_by FROM insider_deliveries WHERE id=$1::uuid AND publication_id=$2::uuid FOR UPDATE`, update.ID, update.PublicationID).Scan(&previous, &leasedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if previous != DeliveryProcessing || leasedBy != update.LeasedBy {
		return ErrNotFound
	}
	if update.Destination == DestinationYouTube {
		if err := lockYouTubeLease(ctx, tx, update); err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	if update.Status == DeliveryPublished && update.CompletedAt == nil {
		update.CompletedAt = &now
	}
	_, err = tx.Exec(ctx, `
		UPDATE insider_deliveries SET status=$3,external_id=$4,last_error=$5,available_at=$6,
		  attempts=CASE WHEN destination='youtube' AND $3='pending' THEN greatest(attempts-1,0) ELSE attempts END,
		  lease_until=NULL,leased_by='',completed_at=$7,payload=CASE WHEN destination='email' AND payload<>'{}'::jsonb THEN payload ELSE $8::jsonb END,updated_at=$9
		WHERE id=$1::uuid AND publication_id=$2::uuid
	`, update.ID, update.PublicationID, update.Status, update.ExternalID, boundedError(update.LastError),
		update.AvailableAt, update.CompletedAt, nonemptyJSONObject(update.Payload), now)
	if err != nil {
		return err
	}
	if err := insertDeliveryEvent(ctx, tx, update.ID, previous, update.Status, update.Attempts, boundedError(update.LastError)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	update.LeaseUntil = nil
	update.LeasedBy = ""
	update.UpdatedAt = now
	return nil
}

func (store *PostgresStore) RequeueWaitingDeliveries(ctx context.Context, destinations []Destination) error {
	if len(destinations) == 0 {
		return nil
	}
	_, err := store.pool.Exec(ctx, `
		WITH changed AS (
		  UPDATE insider_deliveries SET status='pending',last_error='',available_at=now(),updated_at=now()
		  WHERE status='waiting_configuration' AND destination=ANY($1::text[])
		  RETURNING id,attempts
		)
		INSERT INTO insider_delivery_events(delivery_id,from_status,to_status,attempt,detail)
		SELECT id,'waiting_configuration','pending',attempts,'configuration became available' FROM changed
	`, destinationStrings(destinations))
	return err
}

func (store *PostgresStore) CancelDelivery(ctx context.Context, publicationID string, destination Destination) error {
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Lock first, then take a new statement snapshot: a concurrent audience freeze
	// may have committed recipients while this cancellation waited for its lock.
	var deliveryID string
	err = tx.QueryRow(ctx, `SELECT id::text FROM insider_deliveries WHERE publication_id=$1::uuid AND destination=$2 FOR UPDATE`, publicationID, destination).Scan(&deliveryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	command, err := tx.Exec(ctx, `
		WITH candidate AS MATERIALIZED (
		  SELECT id,status,attempts FROM insider_deliveries
		  WHERE publication_id=$1::uuid AND destination=$2 AND ($2='email' OR status NOT IN ('published','accepted'))
		  FOR UPDATE
		), changed AS (
		  UPDATE insider_deliveries delivery
		  SET status='canceled',lease_until=NULL,leased_by='',updated_at=now()
		  FROM candidate WHERE delivery.id=candidate.id
		  RETURNING candidate.id,candidate.status AS old_status,candidate.attempts
        ), suppressions AS (
          INSERT INTO insider_mailer_suppressions(job_key)
          SELECT 'insider:campaign:'||changed.id::text||':'||recipient.subscriber_id::text
          FROM changed JOIN insider_campaign_audience_recipients recipient ON recipient.delivery_id=changed.id
          WHERE $2='email' ON CONFLICT(job_key) DO NOTHING
        )
        INSERT INTO insider_delivery_events(delivery_id,from_status,to_status,attempt,detail)
		SELECT id,old_status,'canceled',attempts,'canceled by editor' FROM changed
	`, publicationID, destination)
	if err != nil {
		return err
	}
	if command.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

func (store *PostgresStore) SetRecipientCount(ctx context.Context, publicationID string, count int) error {
	if count < 0 {
		return fmt.Errorf("recipient count cannot be negative")
	}
	_, err := store.pool.Exec(ctx, `
		INSERT INTO insider_publication_metrics(publication_id,recipient_count)
		VALUES($1::uuid,$2)
		ON CONFLICT(publication_id) DO UPDATE SET recipient_count=excluded.recipient_count,updated_at=now()
	`, publicationID, count)
	return err
}

func (store *PostgresStore) UpdateCampaignStats(ctx context.Context, publicationID string, update PublicationStats) error {
	_, err := store.pool.Exec(ctx, `
		INSERT INTO insider_publication_metrics(
		  publication_id,recipient_count,scheduled_count,sent_count,delivered_count,bounced_count,
		  complained_count,estimated_unique_opens,estimated_total_opens,campaign_status,campaign_last_error
		) VALUES($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		ON CONFLICT(publication_id) DO UPDATE SET
		  recipient_count=excluded.recipient_count,scheduled_count=excluded.scheduled_count,
		  sent_count=greatest(insider_publication_metrics.sent_count,excluded.sent_count),delivered_count=greatest(insider_publication_metrics.delivered_count,excluded.delivered_count),
		  bounced_count=greatest(insider_publication_metrics.bounced_count,excluded.bounced_count),complained_count=greatest(insider_publication_metrics.complained_count,excluded.complained_count),
		  campaign_status=excluded.campaign_status,campaign_last_error=excluded.campaign_last_error,
		  updated_at=now()
	`, publicationID, update.Recipients, update.Scheduled, update.Sent, update.Delivered,
		update.Bounced, update.Complained, update.UniqueOpens, update.TotalOpens,
		update.CampaignStatus, boundedError(update.CampaignLastError))
	return err
}

const publicationSelect = `SELECT id::text,slug,kind,status,access,series,access_reason,title,dek,markdown,html,cover_url,cover_alt,tags,authors,media,podcast_guid,created_at,updated_at,publish_at,published_at,public_at,destinations,email_streams,email_subject,email_preview,email_send_at,permanent_paywall_acknowledged,public_access_credit,public_access_credits,public_access_contributor_count,contributors,pending_revision,revision_author,digest_links,x_format,podcast_metadata,nostr_approval_required,x_cover_position FROM insider_publications`

const deliverySelect = `SELECT id::text,publication_id::text,destination,status,external_id,attempts,last_error,idempotency_key,available_at,lease_until,leased_by,max_attempts,completed_at,payload,created_at,updated_at FROM insider_deliveries`
const nostrSigningSelect = `SELECT publication_id::text,request_id::text,state,source_digest,unsigned_event,signed_event,authorization_url,event_id,signer_pubkey,requested_by,last_error,requested_at,signed_at,updated_at FROM insider_nostr_signings`

type rowScanner interface{ Scan(...any) error }

func scanPublication(row rowScanner) (*Publication, error) {
	publication := new(Publication)
	var authors, media, publicAccessCredit, publicAccessCredits, contributors, pendingRevision, digestLinks, podcastMetadata []byte
	var destinations []string
	err := row.Scan(&publication.ID, &publication.Slug, &publication.Kind, &publication.Status, &publication.Access, &publication.Series, &publication.AccessReason, &publication.Title, &publication.Dek, &publication.Markdown, &publication.HTML, &publication.CoverURL, &publication.CoverAlt, &publication.Tags, &authors, &media, &publication.PodcastGUID, &publication.CreatedAt, &publication.UpdatedAt, &publication.PublishAt, &publication.PublishedAt, &publication.PublicAt, &destinations, &publication.EmailStreams, &publication.EmailSubject, &publication.EmailPreview, &publication.EmailSendAt, &publication.PermanentPaywallAcknowledged, &publicAccessCredit, &publicAccessCredits, &publication.PublicAccessContributorCount, &contributors, &pendingRevision, &publication.RevisionAuthor, &digestLinks, &publication.XFormat, &podcastMetadata, &publication.NostrApprovalRequired, &publication.XCoverPosition)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(podcastMetadata, &publication.Podcast); err != nil {
		return nil, err
	}
	if err = json.Unmarshal(digestLinks, &publication.DigestLinks); err != nil {
		return nil, err
	}
	if err = json.Unmarshal(contributors, &publication.Contributors); err != nil {
		return nil, err
	}
	if len(pendingRevision) > 0 {
		publication.PendingRevision = new(Publication)
		stored := storedEditorialRevision{Publication: publication.PendingRevision}
		if err = json.Unmarshal(pendingRevision, &stored); err != nil {
			return nil, err
		}
		publication.RevisionAuthorID = stored.AuthorID
	}
	if err = json.Unmarshal(authors, &publication.Authors); err != nil {
		return nil, err
	}
	if len(media) > 0 {
		publication.Media = new(Media)
		if err = json.Unmarshal(media, publication.Media); err != nil {
			return nil, err
		}
	}
	if len(publicAccessCredit) > 0 {
		publication.PublicAccessCredit = new(PublicAccessCredit)
		if err = json.Unmarshal(publicAccessCredit, publication.PublicAccessCredit); err != nil {
			return nil, err
		}
	}
	if len(publicAccessCredits) > 0 {
		if err = json.Unmarshal(publicAccessCredits, &publication.PublicAccessCredits); err != nil {
			return nil, err
		}
	}
	for _, destination := range destinations {
		publication.Destinations = append(publication.Destinations, Destination(destination))
	}
	return publication, nil
}
func scanPublications(rows pgx.Rows) ([]*Publication, error) {
	var publications []*Publication
	for rows.Next() {
		publication, err := scanPublication(rows)
		if err != nil {
			return nil, err
		}
		publications = append(publications, publication)
	}
	return publications, rows.Err()
}
func nullableJSON(value []byte) any {
	if len(value) == 0 {
		return nil
	}
	return value
}

func scanDelivery(row rowScanner) (*Delivery, error) {
	delivery := new(Delivery)
	err := row.Scan(&delivery.ID, &delivery.PublicationID, &delivery.Destination, &delivery.Status,
		&delivery.ExternalID, &delivery.Attempts, &delivery.LastError, &delivery.IdempotencyKey,
		&delivery.AvailableAt, &delivery.LeaseUntil, &delivery.LeasedBy, &delivery.MaxAttempts,
		&delivery.CompletedAt, &delivery.Payload, &delivery.CreatedAt, &delivery.UpdatedAt)
	return delivery, err
}

func nonemptyJSONObject(value []byte) []byte {
	if len(value) == 0 {
		return []byte("{}")
	}
	return value
}

func scanNostrSigning(row rowScanner) (*NostrSigning, error) {
	signing := new(NostrSigning)
	var unsigned, signed []byte
	err := row.Scan(&signing.PublicationID, &signing.RequestID, &signing.State, &signing.SourceDigest,
		&unsigned, &signed, &signing.AuthorizationURL, &signing.EventID, &signing.SignerPubKey,
		&signing.RequestedBy, &signing.LastError, &signing.RequestedAt, &signing.SignedAt, &signing.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(unsigned, &signing.UnsignedEvent); err != nil {
		return nil, fmt.Errorf("decode unsigned Nostr event: %w", err)
	}
	if len(signed) > 0 && string(signed) != "null" {
		signing.SignedEvent = new(SignedNostrEvent)
		if err := json.Unmarshal(signed, signing.SignedEvent); err != nil {
			return nil, fmt.Errorf("decode signed Nostr event: %w", err)
		}
	}
	return signing, nil
}

func destinationStrings(destinations []Destination) []string {
	values := make([]string, 0, len(destinations))
	for _, destination := range destinations {
		values = append(values, string(destination))
	}
	return values
}

func normalizeDelivery(delivery *Delivery) {
	now := time.Now().UTC()
	if delivery.ID == "" {
		delivery.ID = randomID()
	}
	if delivery.IdempotencyKey == "" {
		delivery.IdempotencyKey = "publication:" + delivery.PublicationID + ":" + string(delivery.Destination)
	}
	if delivery.AvailableAt.IsZero() {
		delivery.AvailableAt = now
	}
	if delivery.MaxAttempts <= 0 {
		delivery.MaxAttempts = 8
	}
	if delivery.CreatedAt.IsZero() {
		delivery.CreatedAt = now
	}
	if delivery.UpdatedAt.IsZero() {
		delivery.UpdatedAt = now
	}
}

func insertPlannedDeliveries(ctx context.Context, tx pgx.Tx, publication *Publication, now time.Time) error {
	for _, delivery := range plannedDeliveries(publication, now) {
		_, err := tx.Exec(ctx, `
			INSERT INTO insider_deliveries(
			  id,publication_id,destination,status,idempotency_key,available_at,max_attempts,completed_at,created_at,updated_at
			) VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT(publication_id,destination) DO NOTHING
		`, delivery.ID, publication.ID, delivery.Destination, delivery.Status, delivery.IdempotencyKey,
			delivery.AvailableAt, delivery.MaxAttempts, delivery.CompletedAt, delivery.CreatedAt, delivery.UpdatedAt)
		if err != nil {
			return err
		}
	}
	return nil
}

func insertDeliveryEvent(ctx context.Context, tx pgx.Tx, deliveryID string, from, to DeliveryStatus, attempt int, detail string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO insider_delivery_events(delivery_id,from_status,to_status,attempt,detail)
		VALUES($1::uuid,$2,$3,$4,$5)
	`, deliveryID, from, to, attempt, detail)
	return err
}

func boundedError(message string) string {
	const maximum = 1000
	message = strings.TrimSpace(message)
	runes := []rune(message)
	if len(runes) <= maximum {
		return message
	}
	return string(runes[:maximum])
}
