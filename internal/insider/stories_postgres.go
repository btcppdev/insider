package insider

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const storySelect = `SELECT s.id::text,s.title,s.brief,s.notes,s.assignee,s.assignee_id,s.due_date,s.stage,s.archived,s.version,s.created_by,s.updated_by,s.created_at,s.updated_at,
 coalesce(p.id::text,''),coalesce(p.title,''),coalesce(p.status,''),p.updated_at,p.publish_at,(p.pending_revision IS NOT NULL)
 FROM insider_stories s LEFT JOIN insider_publications p ON p.id=s.publication_id`

func scanStory(row pgx.Row) (*StoryCard, error) {
	c := &StoryCard{}
	p := &StoryPublication{}
	var updated *time.Time
	err := row.Scan(&c.ID, &c.Title, &c.Brief, &c.Notes, &c.Assignee, &c.AssigneeID, &c.DueDate, &c.Stage, &c.Archived, &c.Version, &c.CreatedBy, &c.UpdatedBy, &c.CreatedAt, &c.UpdatedAt,
		&p.ID, &p.Title, &p.Status, &updated, &p.PublishAt, &p.HasPendingRevision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if p.ID != "" {
		p.UpdatedAt = *updated
		c.Publication = p
		c.Stage = string(p.Status)
	}
	return c, nil
}

func (s *PostgresStore) Stories(ctx context.Context) ([]*StoryCard, error) {
	rows, err := s.pool.Query(ctx, storySelect+` ORDER BY s.created_at DESC,s.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []*StoryCard{}
	for rows.Next() {
		c, err := scanStory(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, c)
	}
	return items, rows.Err()
}

func (s *PostgresStore) Story(ctx context.Context, id string) (*StoryCard, error) {
	return scanStory(s.pool.QueryRow(ctx, storySelect+` WHERE s.id::text=$1`, id))
}

func (s *PostgresStore) SaveStory(ctx context.Context, next *StoryCard, user *User, expected string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var current *StoryCard
	if next.ID != "" {
		current, err = scanStory(tx.QueryRow(ctx, storySelect+` WHERE s.id::text=$1 FOR UPDATE OF s`, next.ID))
		if err != nil {
			return err
		}
	}
	if err := checkStorySave(current, next, user, expected); err != nil {
		return err
	}
	stage := next.Stage
	if next.Publication != nil {
		stage = "idea"
	}
	if current == nil {
		next.CreatedBy, next.UpdatedBy = user.PersonID, user.PersonID
		err = tx.QueryRow(ctx, `INSERT INTO insider_stories(title,brief,notes,assignee,assignee_id,due_date,stage,archived,created_by,updated_by)
		 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$9) RETURNING id::text,version,created_at,updated_at`, next.Title, next.Brief, next.Notes, next.Assignee, next.AssigneeID, next.DueDate, stage, next.Archived, user.PersonID).Scan(&next.ID, &next.Version, &next.CreatedAt, &next.UpdatedAt)
	} else {
		next.CreatedBy, next.CreatedAt, next.UpdatedBy = current.CreatedBy, current.CreatedAt, user.PersonID
		err = tx.QueryRow(ctx, `UPDATE insider_stories SET title=$2,brief=$3,notes=$4,assignee=$5,assignee_id=$6,due_date=$7,stage=$8,archived=$9,
		 version=version+1,updated_by=$10,updated_at=now() WHERE id::text=$1 RETURNING version,updated_at`, next.ID, next.Title, next.Brief, next.Notes, next.Assignee, next.AssigneeID, next.DueDate, stage, next.Archived, user.PersonID).Scan(&next.Version, &next.UpdatedAt)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) CreateStoryDraft(ctx context.Context, id string, user *User, expected string) (*StoryCard, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	c, err := scanStory(tx.QueryRow(ctx, storySelect+` WHERE s.id::text=$1 FOR UPDATE OF s`, id))
	if err != nil {
		return nil, err
	}
	if err := checkStoryDraft(c, user, expected); err != nil {
		return nil, err
	}
	p := storyDraft(c, user)
	if err := checkEditorialSave(nil, p, user, time.Time{}); err != nil {
		return nil, err
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if err := savePublication(ctx, tx, p); err != nil {
		return nil, err
	}
	// The insert trigger creates cards for ordinary posts. Fold this new card
	// into the original pitch within the transaction, preserving its metadata.
	if _, err := tx.Exec(ctx, `DELETE FROM insider_stories WHERE publication_id=$1::uuid`, p.ID); err != nil {
		return nil, err
	}
	if c.Assignee == "" {
		c.Assignee, c.AssigneeID = user.Name, user.PersonID
	}
	if _, err := tx.Exec(ctx, `UPDATE insider_stories SET publication_id=$2::uuid,assignee=$3,assignee_id=$4,version=version+1,updated_by=$5,updated_at=now() WHERE id::text=$1`, id, p.ID, c.Assignee, c.AssigneeID, user.PersonID); err != nil {
		return nil, err
	}
	c, err = scanStory(tx.QueryRow(ctx, storySelect+` WHERE s.id::text=$1`, id))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return c, nil
}
