package insider

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

func (s *MemoryStore) DraftReview(_ context.Context, id string, user *User) (*DraftReview, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.publications[id]
	if p == nil {
		return nil, ErrNotFound
	}
	if !user.CanViewPublication(p) {
		return nil, ErrEditorialForbidden
	}
	return cloneDraftReview(s.draftReviews[id]), nil
}
func (s *MemoryStore) UpdateDraftReview(_ context.Context, id string, user *User, cmd DraftReviewCommand) (*Publication, *DraftReview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := clonePublication(s.publications[id])
	if p == nil {
		return nil, nil, ErrNotFound
	}
	review := cloneDraftReview(s.draftReviews[id])
	changed, err := applyDraftReview(p, review, user, cmd)
	if err != nil {
		return nil, nil, err
	}
	if changed {
		if err = p.Validate(); err != nil {
			return nil, nil, err
		}
		s.saveLocked(p)
	}
	if s.draftReviews == nil {
		s.draftReviews = map[string]*DraftReview{}
	}
	s.draftReviews[id] = review
	return clonePublication(p), cloneDraftReview(review), nil
}

type reviewQuery interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadDraftReview(ctx context.Context, query reviewQuery, id string) (*DraftReview, error) {
	if id == "" {
		return cloneDraftReview(nil), nil
	}
	var body []byte
	err := query.QueryRow(ctx, `SELECT data FROM insider_draft_reviews WHERE publication_id=$1::uuid`, id).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return cloneDraftReview(nil), nil
	}
	if err != nil {
		return nil, err
	}
	review := cloneDraftReview(nil)
	if err = json.Unmarshal(body, review); err != nil {
		return nil, err
	}
	return review, nil
}
func saveDraftReview(ctx context.Context, tx pgx.Tx, id string, review *DraftReview) error {
	body, err := json.Marshal(review)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_draft_reviews(publication_id,data) VALUES($1::uuid,$2::jsonb) ON CONFLICT(publication_id) DO UPDATE SET data=excluded.data`, id, body)
	return err
}
func (s *PostgresStore) DraftReview(ctx context.Context, id string, user *User) (*DraftReview, error) {
	p, err := s.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !user.CanViewPublication(p) {
		return nil, ErrEditorialForbidden
	}
	return loadDraftReview(ctx, s.pool, id)
}
func (s *PostgresStore) UpdateDraftReview(ctx context.Context, id string, user *User, cmd DraftReviewCommand) (*Publication, *DraftReview, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx)
	p, err := scanPublication(tx.QueryRow(ctx, publicationSelect+` WHERE id=$1::uuid FOR UPDATE`, id))
	if err != nil {
		return nil, nil, err
	}
	review, err := loadDraftReview(ctx, tx, id)
	if err != nil {
		return nil, nil, err
	}
	changed, err := applyDraftReview(p, review, user, cmd)
	if err != nil {
		return nil, nil, err
	}
	if changed {
		if err = p.Validate(); err != nil {
			return nil, nil, err
		}
		if err = savePublication(ctx, tx, p); err != nil {
			return nil, nil, err
		}
	}
	if err = saveDraftReview(ctx, tx, id, review); err != nil {
		return nil, nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return p, review, nil
}
