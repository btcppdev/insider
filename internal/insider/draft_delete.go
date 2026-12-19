package insider

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var ErrDraftDeleteState = errors.New("only unpublished, unscheduled drafts can be deleted")
var ErrDraftDeleteHistory = errors.New("this draft has payment, access, or delivery records and cannot be deleted")
var ErrDraftDeleteStaging = errors.New("an X draft is still being created; wait for it to finish before deleting")

func deletableDraft(p *Publication) bool {
	return p != nil && p.ID != "" && p.Kind != KindDigest && p.PublishedAt == nil && (p.Status == StatusDraft || p.Status == StatusReview)
}

func (u *User) CanDeleteDraft(p *Publication) bool {
	return deletableDraft(p) && u.CanEditPublication(p)
}

func checkDraftDeletion(p *Publication, user *User, expected time.Time) error {
	if p == nil {
		return ErrNotFound
	}
	if !user.CanEditPublication(p) {
		return ErrEditorialForbidden
	}
	if !p.UpdatedAt.Equal(expected) {
		return ErrEditorialConflict
	}
	if !deletableDraft(p) {
		return ErrDraftDeleteState
	}
	return nil
}

// Recheck ownership, status and version under the publication lock. An old
// editor tab must never delete a post someone has since edited or scheduled.
func (s *MemoryStore) DeleteDraft(_ context.Context, id string, user *User, expected time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkDraftDeletion(s.publications[id], user, expected); err != nil {
		return err
	}
	if len(s.deliveries[id]) != 0 {
		return ErrDraftDeleteHistory
	}
	if stage := s.xArticleStages[id]; stage != nil && stage.State == "creating" && stage.LeaseUntil.After(time.Now()) {
		return ErrDraftDeleteStaging
	}
	for _, event := range s.openAccessEvents {
		if event.PublicationID == id {
			return ErrDraftDeleteHistory
		}
	}
	for _, event := range s.articlePurchaseEvents {
		if event.PublicationID == id {
			return ErrDraftDeleteHistory
		}
	}
	for _, grant := range s.accessGrants {
		if grant.PublicationID == id {
			return ErrDraftDeleteHistory
		}
	}
	for _, link := range s.giftLinks {
		if link.PublicationID == id {
			return ErrDraftDeleteHistory
		}
	}
	if campaign := s.openAccessCampaigns[id]; campaign != nil && (campaign.FundedCents != 0 || campaign.State != OpenAccessFunding) {
		return ErrDraftDeleteHistory
	}
	delete(s.publications, id)
	delete(s.draftReviews, id)
	delete(s.nostrSignings, id)
	delete(s.xArticleStages, id)
	delete(s.openAccessCampaigns, id)
	delete(s.stats, id)
	delete(s.reach, id)
	delete(s.reachDaily, id)
	for key, story := range s.stories {
		if story.Publication != nil && story.Publication.ID == id {
			delete(s.stories, key)
		}
	}
	return nil
}

func (s *PostgresStore) DeleteDraft(ctx context.Context, id string, user *User, expected time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	p, err := scanPublication(tx.QueryRow(ctx, publicationSelect+` WHERE id=$1::uuid FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := checkDraftDeletion(p, user, expected); err != nil {
		return err
	}
	var deliveries, staging bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_deliveries WHERE publication_id=$1::uuid),
		EXISTS(SELECT 1 FROM insider_x_article_staging WHERE publication_id=$1::uuid AND state='creating' AND lease_until>now())`, id).Scan(&deliveries, &staging); err != nil {
		return err
	}
	if deliveries {
		return ErrDraftDeleteHistory
	}
	if staging {
		return ErrDraftDeleteStaging
	}
	// An unfunded goal is just draft configuration. Financial/access references
	// are RESTRICT foreign keys and intentionally prevent deleting their post.
	if _, err = tx.Exec(ctx, `DELETE FROM insider_open_access_campaigns WHERE publication_id=$1::uuid AND funded_cents=0 AND state='funding'`, id); err != nil {
		return draftDeleteDatabaseError(err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, id); err != nil {
		return draftDeleteDatabaseError(err)
	}
	return tx.Commit(ctx)
}

func draftDeleteDatabaseError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "23503" || pgErr.Code == "23001") {
		return ErrDraftDeleteHistory
	}
	return err
}
