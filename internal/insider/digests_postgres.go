package insider

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"time"
)

const digestScheduleSelect = `SELECT stream,enabled,weekday,hour,minute,timezone,next_send_at,last_cutoff,version,updated_by,updated_at FROM insider_weekly_digest_schedules`

func scanDigestSchedule(row rowScanner) (*WeeklyDigestSchedule, error) {
	s := new(WeeklyDigestSchedule)
	err := row.Scan(&s.Stream, &s.Enabled, &s.Weekday, &s.Hour, &s.Minute, &s.Timezone, &s.NextSendAt, &s.LastCutoff, &s.Version, &s.UpdatedBy, &s.UpdatedAt)
	return s, err
}

func (s *PostgresStore) WeeklyDigestSchedules(ctx context.Context) ([]WeeklyDigestSchedule, error) {
	rows, err := s.pool.Query(ctx, digestScheduleSelect+` ORDER BY stream`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []WeeklyDigestSchedule
	for rows.Next() {
		schedule, err := scanDigestSchedule(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *schedule)
	}
	return result, rows.Err()
}

func (s *PostgresStore) SaveWeeklyDigestSchedule(ctx context.Context, next *WeeklyDigestSchedule, expected int64, now time.Time) error {
	if err := next.Validate(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Also serialize initial creation, when there is no row to lock yet.
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-digest:'||$1,0))`, next.Stream); err != nil {
		return err
	}
	current, err := scanDigestSchedule(tx.QueryRow(ctx, digestScheduleSelect+` WHERE stream=$1 FOR UPDATE`, next.Stream))
	if errors.Is(err, pgx.ErrNoRows) {
		current = nil
	} else if err != nil {
		return err
	}
	if err := prepareDigestSchedule(next, current, expected, now); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_weekly_digest_schedules(stream,enabled,weekday,hour,minute,timezone,next_send_at,last_cutoff,version,updated_by,updated_at)
	 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT(stream) DO UPDATE SET enabled=excluded.enabled,weekday=excluded.weekday,hour=excluded.hour,minute=excluded.minute,timezone=excluded.timezone,next_send_at=excluded.next_send_at,last_cutoff=excluded.last_cutoff,version=excluded.version,updated_by=excluded.updated_by,updated_at=excluded.updated_at`,
		next.Stream, next.Enabled, next.Weekday, next.Hour, next.Minute, next.Timezone, next.NextSendAt, next.LastCutoff, next.Version, next.UpdatedBy, next.UpdatedAt)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) GenerateWeeklyDigests(ctx context.Context, now time.Time, baseURL string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := requireOpenServiceTx(ctx, tx, now); err != nil {
		if errors.Is(err, ErrServiceClosed) {
			return nil
		}
		return err
	}
	rows, err := tx.Query(ctx, digestScheduleSelect+` WHERE enabled AND next_send_at <= $1 ORDER BY next_send_at FOR UPDATE SKIP LOCKED`, now)
	if err != nil {
		return err
	}
	var due []WeeklyDigestSchedule
	for rows.Next() {
		schedule, scanErr := scanDigestSchedule(rows)
		if scanErr != nil {
			rows.Close()
			return scanErr
		}
		due = append(due, *schedule)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, schedule := range due {
		cutoff := digestCutoff(schedule, now)
		var waiting bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM insider_publications WHERE status='scheduled' AND publish_at <= $1 AND 'email'=ANY(destinations) AND $2=ANY(email_streams))`, cutoff, schedule.Stream).Scan(&waiting); err != nil {
			return err
		}
		if waiting {
			continue
		}
		rows, err := tx.Query(ctx, publicationSelect+` WHERE status='published' AND kind <> 'digest' AND published_at <= $1 AND greatest(published_at,email_send_at) > $2 AND greatest(published_at,email_send_at) <= $1 AND 'email'=ANY(destinations) AND $3=ANY(email_streams) ORDER BY published_at,id`, cutoff, schedule.LastCutoff, schedule.Stream)
		if err != nil {
			return err
		}
		stories, err := scanPublications(rows)
		rows.Close()
		if err != nil {
			return err
		}
		if p := newWeeklyDigest(schedule, cutoff, now, stories, baseURL); p != nil {
			if err := p.Validate(); err != nil {
				return err
			}
			if err := savePublication(ctx, tx, p); err != nil {
				return err
			}
			if err := insertPlannedDeliveries(ctx, tx, p, now); err != nil {
				return err
			}
		}
		if _, err = tx.Exec(ctx, `UPDATE insider_weekly_digest_schedules SET last_cutoff=$2,next_send_at=$3,version=version+1 WHERE stream=$1`, schedule.Stream, cutoff, schedule.NextAfter(cutoff)); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
