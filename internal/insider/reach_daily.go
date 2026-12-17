package insider

import (
	"context"
	"errors"
	"time"
)

// ReachDay contains only aggregate counts. Email opens include repeat opens;
// they are not daily unique readers and are never combined with website views.
type ReachDay struct {
	Day                                 time.Time
	FullViews, PreviewViews, EmailOpens int64
}

func reachDayStart(at time.Time) time.Time {
	at = at.UTC()
	return time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
}

// All windows use UTC midnight boundaries with an exclusive end. Keeping this
// bound in the store prevents accidental unbounded queries as well as huge UI.
func reachDays(start, end time.Time) ([]ReachDay, error) {
	if start.IsZero() || !start.Equal(reachDayStart(start)) || !end.Equal(reachDayStart(end)) || !end.After(start) || end.Sub(start) > 90*24*time.Hour {
		return nil, errors.New("reach range must contain 1–90 complete UTC days")
	}
	days := make([]ReachDay, int(end.Sub(start)/(24*time.Hour)))
	for i := range days {
		days[i].Day = start.AddDate(0, 0, i)
	}
	return days, nil
}

func (s *MemoryStore) DailyReach(_ context.Context, ids []string, start, end time.Time) ([]ReachDay, error) {
	days, err := reachDays(start, end)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		if allowed[id] || s.publications[id] == nil {
			continue
		}
		allowed[id] = true
		for i := range days {
			d := s.reachDaily[id][days[i].Day.Format(time.DateOnly)]
			days[i].FullViews += d.FullViews
			days[i].PreviewViews += d.PreviewViews
		}
	}
	for _, events := range s.opens {
		for _, event := range events {
			if allowed[event.PublicationID] && !event.OpenedAt.Before(start) && event.OpenedAt.Before(end) {
				i := int(event.OpenedAt.Sub(start) / (24 * time.Hour))
				days[i].EmailOpens++
			}
		}
	}
	return days, nil
}

func (s *PostgresStore) DailyReach(ctx context.Context, ids []string, start, end time.Time) ([]ReachDay, error) {
	days, err := reachDays(start, end)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return days, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT day,sum(full_views)::bigint,sum(preview_views)::bigint,sum(email_opens)::bigint FROM (
 SELECT day,full_views,preview_views,0::bigint AS email_opens FROM insider_article_reach_daily
 WHERE publication_id=ANY($1::uuid[]) AND day>=($2::timestamptz AT TIME ZONE 'UTC')::date AND day<($3::timestamptz AT TIME ZONE 'UTC')::date
 UNION ALL
 SELECT (opened_at AT TIME ZONE 'UTC')::date AS day,0::bigint,0::bigint,count(*)::bigint FROM insider_email_open_events
 WHERE publication_id=ANY($1::uuid[]) AND opened_at>=$2::timestamptz AND opened_at<$3::timestamptz GROUP BY day
 ) counts GROUP BY day ORDER BY day`, ids, start, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d ReachDay
		if err := rows.Scan(&d.Day, &d.FullViews, &d.PreviewViews, &d.EmailOpens); err != nil {
			return nil, err
		}
		i := int(d.Day.Sub(start) / (24 * time.Hour))
		if i >= 0 && i < len(days) {
			days[i] = d
		}
	}
	return days, rows.Err()
}
