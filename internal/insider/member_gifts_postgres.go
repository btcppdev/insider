package insider

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type memberGiftQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadMemberGiftAllowance(ctx context.Context, db memberGiftQuerier, personID string, now time.Time) (MemberGiftAllowance, error) {
	a := memberGiftPeriod(now)
	err := db.QueryRow(ctx, `SELECT
  EXISTS(SELECT 1 FROM insider_access_grants WHERE person_id=$1 AND benefit='membership'
    AND revoked_at IS NULL AND starts_at <= $2 AND (ends_at IS NULL OR ends_at > $2)
    AND ((source_kind='commerce' AND policy_key='paid_membership') OR (source_kind='legacy_import' AND policy_key='substack_paid_through')))
  AND NOT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$1)
  AND NOT EXISTS(SELECT 1 FROM insider_service_closure WHERE closes_at <= $2),
  (SELECT count(*) FROM insider_member_gift_claims WHERE owner_id=$1 AND period_start=$3)`, personID, now, a.PeriodStart).Scan(&a.Eligible, &a.Used)
	if a.Eligible {
		a.Remaining = max(0, a.Limit-a.Used)
	}
	return a, err
}

func (s *PostgresStore) MemberGiftAllowance(ctx context.Context, personID string, now time.Time) (MemberGiftAllowance, error) {
	return loadMemberGiftAllowance(ctx, s.pool, personID, now)
}
