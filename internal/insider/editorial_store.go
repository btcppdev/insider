package insider

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"time"
)

var ErrEditorialForbidden = errors.New("you do not have permission to change this post")
var ErrEditorialConflict = errors.New("this post changed; reload it before saving")
var ErrEditorialSlugConflict = errors.New("that URL slug is already in use")

// Recheck assignment and version under the same lock as the save so a stale
// editor tab cannot restore a revoked assignment or overwrite a publication.
func checkEditorialSave(current, next *Publication, user *User, expected time.Time) error {
	if next.Kind == KindDigest || (current != nil && current.Kind == KindDigest) {
		return ErrEditorialForbidden
	}
	if user == nil || !user.CanWrite() {
		return ErrEditorialForbidden
	}
	if current == nil {
		if !user.CanReport() || !user.OwnsPublication(next) || (next.Status == StatusScheduled && !user.CanSchedule(next)) {
			return ErrEditorialForbidden
		}
		return nil
	}
	if current.Kind == KindPodcast && current.PublishedAt != nil && (next.Kind != KindPodcast || podcastGUID(current) != podcastGUID(next)) {
		return errors.New("a published episode must remain a podcast and keep its original GUID")
	}
	if !user.CanViewPublication(current) {
		return ErrEditorialForbidden
	}
	if !current.UpdatedAt.Equal(expected) {
		return ErrEditorialConflict
	}
	if !user.CanEditPublication(current) {
		// Legacy full-publication proposals stay private too. Reviewers may
		// create/update only their own proposal, with every canonical field intact.
		if user.PersonID == "" || next.PendingRevision == nil || next.RevisionAuthorID != user.PersonID || !user.CanEditPendingRevision(current) {
			return ErrEditorialForbidden
		}
		before, after := clonePublication(current), clonePublication(next)
		before.PendingRevision, after.PendingRevision = nil, nil
		before.RevisionAuthor, after.RevisionAuthor = "", ""
		before.RevisionAuthorID, after.RevisionAuthorID = "", ""
		// PostgreSQL represents an empty JSON object as a non-nil map.
		if len(before.DigestLinks) == 0 {
			before.DigestLinks = nil
		}
		if len(after.DigestLinks) == 0 {
			after.DigestLinks = nil
		}
		before.CreatedAt, after.CreatedAt = before.CreatedAt.UTC(), after.CreatedAt.UTC()
		before.UpdatedAt, after.UpdatedAt = before.UpdatedAt.UTC(), after.UpdatedAt.UTC()

		if !reflect.DeepEqual(before, after) {
			return ErrEditorialForbidden
		}
	}
	if !slices.Equal(current.Authors, next.Authors) {
		return ErrEditorialForbidden
	}
	if !user.CanAssignContributors(current) && !slices.Equal(current.Contributors, next.Contributors) {
		return ErrEditorialForbidden
	}
	if !user.CanSchedule(current) {
		if !equalOptionalTime(current.PublishAt, next.PublishAt) || !equalOptionalTime(current.PublicAt, next.PublicAt) || !equalOptionalTime(current.EmailSendAt, next.EmailSendAt) {
			return ErrEditorialForbidden
		}
		if next.Status == StatusScheduled && current.Status != StatusScheduled || next.Status == StatusPublished && current.Status != StatusPublished {
			return ErrEditorialForbidden
		}
	}
	return nil
}

func (s *MemoryStore) SaveEditorial(_ context.Context, publication *Publication, user *User, expected time.Time) error {
	if err := publication.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.publications[publication.ID]
	if publication.ID != "" && current == nil {
		return ErrNotFound
	}
	if err := checkEditorialSave(current, publication, user, expected); err != nil {
		return err
	}
	for id, other := range s.publications {
		if id != publication.ID && other.Slug == publication.Slug {
			return ErrEditorialSlugConflict
		}
	}
	review := cloneDraftReview(s.draftReviews[publication.ID])
	if current != nil {
		review.record(current, nil, "Starting version", "")
	}
	s.saveLocked(publication)
	review.record(publication, user, "Saved draft", "")
	if s.draftReviews == nil {
		s.draftReviews = map[string]*DraftReview{}
	}
	s.draftReviews[publication.ID] = review
	return nil
}

func (s *PostgresStore) SaveEditorial(ctx context.Context, publication *Publication, user *User, expected time.Time) error {
	if err := publication.Validate(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var current *Publication
	if publication.ID != "" {
		current, err = scanPublication(tx.QueryRow(ctx, publicationSelect+` WHERE id=$1::uuid FOR UPDATE`, publication.ID))
		if err != nil {
			return err
		}
	}
	if err := checkEditorialSave(current, publication, user, expected); err != nil {
		return err
	}
	review, err := loadDraftReview(ctx, tx, publication.ID)
	if err != nil {
		return err
	}
	if current != nil {
		review.record(current, nil, "Starting version", "")
	}
	if err := savePublication(ctx, tx, publication); err != nil {
		return err
	}
	review.record(publication, user, "Saved draft", "")
	if err = saveDraftReview(ctx, tx, publication.ID, review); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Extend the existing private JSON snapshot without exposing reviewer identity in
// public Publication JSON or requiring a column migration. Older snapshots have
// no owner ID and can be managed only by the original author or an editor.
type storedEditorialRevision struct {
	*Publication
	AuthorID string `json:"_review_author_id,omitempty"`
}

func publicationForEditing(publication *Publication) *Publication {
	if publication.PendingRevision == nil {
		return clonePublication(publication)
	}
	revision := clonePublication(publication.PendingRevision)
	revision.RevisionAuthorID = publication.RevisionAuthorID
	revision.ID, revision.Authors = publication.ID, append([]Author(nil), publication.Authors...)
	revision.Contributors = append([]Author(nil), publication.Contributors...)
	revision.CreatedAt, revision.UpdatedAt = publication.CreatedAt, publication.UpdatedAt
	revision.Status = publication.Status
	revision.PublishAt, revision.PublishedAt, revision.PublicAt, revision.EmailSendAt = publication.PublishAt, publication.PublishedAt, publication.PublicAt, publication.EmailSendAt
	return revision
}
