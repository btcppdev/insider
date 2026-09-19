package insider

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

func (store *PostgresStore) AuthorEarningsPreference(ctx context.Context, personID string) (*AuthorEarningsPreference, error) {
	preference := new(AuthorEarningsPreference)
	err := store.pool.QueryRow(ctx, `
		SELECT id::text,person_id,destination,charity_id,allocation_bps,selected_at
		FROM insider_author_earnings_preferences
		WHERE person_id=$1 ORDER BY selected_at DESC,id DESC LIMIT 1
	`, personID).Scan(&preference.ID, &preference.PersonID, &preference.Destination,
		&preference.CharityID, &preference.AllocationBPS, &preference.SelectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return preference, err
}

func (store *PostgresStore) SaveAuthorEarningsPreference(ctx context.Context, preference *AuthorEarningsPreference) error {
	if err := preference.Validate(); err != nil {
		return err
	}
	return store.pool.QueryRow(ctx, `
		INSERT INTO insider_author_earnings_preferences(person_id,destination,charity_id,allocation_bps)
		VALUES($1,$2,$3,$4) RETURNING id::text,selected_at
	`, preference.PersonID, preference.Destination, preference.CharityID,
		preference.AllocationBPS).Scan(&preference.ID, &preference.SelectedAt)
}
