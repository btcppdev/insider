package insider

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
)

type FunnelEvent struct {
	JourneyID, ArticleID, Stage, Offer, Provider, Audience, Device string
	CreatedAt                                                      time.Time
}
type FunnelCheckout struct {
	FunnelEvent
	Key, PersonID, OrderID, CheckoutID string
}
type FunnelPayment struct {
	EventID, PersonID, Offer, Provider, OrderID, CheckoutID string
	PaidAt, CreatedAt                                       time.Time
}
type FunnelFilter struct {
	Since                                        time.Time
	ArticleID, Audience, Device, Offer, Provider string
}
type FunnelCount struct {
	Stage, Label string
	Count        int
}

var funnelStages = []FunnelCount{
	{Stage: "paywall_view", Label: "Paywall viewed"},
	{Stage: "offer_selected", Label: "Offer selected"},
	{Stage: "checkout_view", Label: "Checkout offer viewed"},
	{Stage: "signin_started", Label: "Sign-in started"},
	{Stage: "signin_completed", Label: "Sign-in completed"},
	{Stage: "checkout_started", Label: "Payment checkout created"},
	{Stage: "payment_confirmed", Label: "Payment confirmed"},
	{Stage: "article_opened", Label: "Full article opened"},
}

func funnelOffer(product string) string {
	switch product {
	case openAccessArticleProduct:
		return "article"
	case monthlyMembershipProduct:
		return "monthly"
	case openAccessAnnualProduct:
		return "annual"
	}
	return ""
}
func (e FunnelEvent) valid() bool {
	stage := false
	for _, s := range funnelStages {
		if s.Stage == e.Stage && s.Stage != "payment_confirmed" {
			stage = true
		}
	}
	return stage && lifecycleUUID.MatchString(e.JourneyID) && (e.ArticleID == "" || lifecycleUUID.MatchString(e.ArticleID)) &&
		(e.Offer == "" || e.Offer == "article" || e.Offer == "monthly" || e.Offer == "annual") &&
		(e.Provider == "" || e.Provider == "stripe" || e.Provider == "opennode") &&
		(e.Audience == "anonymous" || e.Audience == "signed_in") && (e.Device == "mobile" || e.Device == "desktop") && !e.CreatedAt.IsZero()
}
func funnelEventKey(e FunnelEvent) string {
	return strings.Join([]string{e.JourneyID, e.ArticleID, e.Stage, e.Offer, e.Provider}, ":")
}
func (p FunnelPayment) valid() bool {
	return p.EventID != "" && p.PersonID != "" && (p.Offer == "article" || p.Offer == "monthly" || p.Offer == "annual") &&
		(p.Provider == "stripe" || p.Provider == "opennode") && !p.PaidAt.IsZero() && !p.CreatedAt.IsZero()
}

func (s *MemoryStore) RecordFunnelEvent(_ context.Context, e FunnelEvent) error {
	if !e.valid() {
		return errors.New("invalid funnel event")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.funnelEvents == nil {
		s.funnelEvents = make(map[string]FunnelEvent)
	}
	if _, ok := s.funnelEvents[funnelEventKey(e)]; !ok {
		s.funnelEvents[funnelEventKey(e)] = e
	}
	return nil
}
func (s *MemoryStore) RecordFunnelCheckout(_ context.Context, c FunnelCheckout) error {
	if !c.valid() || c.Stage != "checkout_started" || c.PersonID == "" || c.Key == "" || c.Offer == "" || c.Provider == "" {
		return errors.New("invalid funnel checkout")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, deleted := s.accountDeletions[c.PersonID]; deleted {
		return nil
	}
	if s.funnelCheckouts == nil {
		s.funnelCheckouts = make(map[string]FunnelCheckout)
	}
	for _, old := range s.funnelCheckouts {
		if old.Key == c.Key || c.OrderID != "" && old.OrderID == c.OrderID || c.CheckoutID != "" && old.CheckoutID == c.CheckoutID {
			return nil
		}
	}
	s.funnelCheckouts[c.Key] = c
	return nil
}
func (s *MemoryStore) RecordFunnelPayment(_ context.Context, p FunnelPayment) error {
	if !p.valid() {
		return errors.New("invalid funnel payment")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, deleted := s.accountDeletions[p.PersonID]; deleted {
		return nil
	}
	if s.funnelPayments == nil {
		s.funnelPayments = make(map[string]FunnelPayment)
	}
	if _, ok := s.funnelPayments[p.EventID]; !ok {
		s.funnelPayments[p.EventID] = p
	}
	return nil
}
func (s *MemoryStore) FunnelCounts(_ context.Context, f FunnelFilter) ([]FunnelCount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	events := make([]FunnelEvent, 0, len(s.funnelEvents))
	for _, e := range s.funnelEvents {
		events = append(events, e)
	}
	for _, c := range s.funnelCheckouts {
		events = append(events, c.FunnelEvent)
		for _, p := range s.funnelPayments {
			if p.PersonID == c.PersonID && p.Offer == c.Offer && p.Provider == c.Provider && !p.PaidAt.Before(c.CreatedAt.Add(-time.Minute)) &&
				(c.OrderID != "" && p.OrderID == c.OrderID || c.CheckoutID != "" && p.CheckoutID == c.CheckoutID) {
				e := c.FunnelEvent
				e.Stage = "payment_confirmed"
				events = append(events, e)
				break
			}
		}
	}
	return countFunnelEvents(events, f), nil
}
func countFunnelEvents(events []FunnelEvent, f FunnelFilter) []FunnelCount {
	// Only acquisition journeys qualify: an existing member reading articles
	// is not a conversion. Counts are unique browser journeys, not people.
	eligible := make(map[string]bool)
	for _, e := range events {
		if (e.Stage == "paywall_view" || e.Stage == "checkout_view" || e.Stage == "checkout_started") && !e.CreatedAt.Before(f.Since) && (f.ArticleID == "" || e.ArticleID == f.ArticleID) {
			eligible[e.JourneyID] = true
		}
	}
	selected := make(map[string]bool)
	converted := make(map[string]bool)
	for _, e := range events {
		if !e.CreatedAt.Before(f.Since) && (f.ArticleID == "" || e.ArticleID == f.ArticleID) && (f.Offer == "" || e.Offer == f.Offer) && (f.Provider == "" || e.Provider == f.Provider) {
			selected[e.JourneyID] = true
			if e.Stage == "payment_confirmed" {
				converted[e.JourneyID] = true
			}
		}
	}
	seen := make(map[string]map[string]bool)
	for _, e := range events {
		if !eligible[e.JourneyID] || !selected[e.JourneyID] || e.CreatedAt.Before(f.Since) || f.ArticleID != "" && e.ArticleID != f.ArticleID || f.Audience != "" && e.Audience != f.Audience || f.Device != "" && e.Device != f.Device {
			continue
		}
		// Interest in one offer must not attribute a different purchase to it.
		if e.Stage == "offer_selected" || e.Stage == "checkout_started" || e.Stage == "payment_confirmed" {
			if f.Offer != "" && e.Offer != f.Offer || f.Provider != "" && e.Provider != f.Provider {
				continue
			}
		}
		if e.Stage == "article_opened" && (f.Offer != "" || f.Provider != "") && !converted[e.JourneyID] {
			continue
		}
		if seen[e.Stage] == nil {
			seen[e.Stage] = make(map[string]bool)
		}
		seen[e.Stage][e.JourneyID] = true
	}
	rows := append([]FunnelCount(nil), funnelStages...)
	for i := range rows {
		rows[i].Count = len(seen[rows[i].Stage])
	}
	return rows
}
func (s *MemoryStore) PruneFunnel(_ context.Context, before time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, e := range s.funnelEvents {
		if e.CreatedAt.Before(before) {
			delete(s.funnelEvents, k)
		}
	}
	for k, e := range s.funnelCheckouts {
		if e.CreatedAt.Before(before) {
			delete(s.funnelCheckouts, k)
		}
	}
	for k, e := range s.funnelPayments {
		if e.CreatedAt.Before(before) {
			delete(s.funnelPayments, k)
		}
	}
	return nil
}

func (s *PostgresStore) RecordFunnelEvent(ctx context.Context, e FunnelEvent) error {
	if !e.valid() {
		return errors.New("invalid funnel event")
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO insider_funnel_events(journey_id,article_id,stage,offer,provider,audience,device,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING`, e.JourneyID, e.ArticleID, e.Stage, e.Offer, e.Provider, e.Audience, e.Device, e.CreatedAt)
	return err
}
func (s *PostgresStore) RecordFunnelCheckout(ctx context.Context, c FunnelCheckout) error {
	if !c.valid() || c.Stage != "checkout_started" || c.PersonID == "" || c.Key == "" || c.Offer == "" || c.Provider == "" {
		return errors.New("invalid funnel checkout")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, c.PersonID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_funnel_checkouts(key,person_id,journey_id,article_id,offer,provider,audience,device,order_id,checkout_id,created_at)
	 SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11 WHERE NOT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$2) ON CONFLICT DO NOTHING`, c.Key, c.PersonID, c.JourneyID, c.ArticleID, c.Offer, c.Provider, c.Audience, c.Device, c.OrderID, c.CheckoutID, c.CreatedAt)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *PostgresStore) RecordFunnelPayment(ctx context.Context, p FunnelPayment) error {
	if !p.valid() {
		return errors.New("invalid funnel payment")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('insider-account:'||$1,0))`, p.PersonID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO insider_funnel_payments(event_id,person_id,offer,provider,order_id,checkout_id,paid_at,created_at)
	 SELECT $1,$2,$3,$4,$5,$6,$7,$8 WHERE NOT EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=$2) ON CONFLICT DO NOTHING`, p.EventID, p.PersonID, p.Offer, p.Provider, p.OrderID, p.CheckoutID, p.PaidAt, p.CreatedAt)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *PostgresStore) FunnelCounts(ctx context.Context, f FunnelFilter) ([]FunnelCount, error) {
	rows, err := s.pool.Query(ctx, `WITH events AS (
	 SELECT journey_id,article_id,stage,offer,provider,audience,device,created_at FROM insider_funnel_events
	 UNION ALL SELECT journey_id,article_id,'checkout_started',offer,provider,audience,device,created_at FROM insider_funnel_checkouts
	 UNION ALL SELECT c.journey_id,c.article_id,'payment_confirmed',c.offer,c.provider,c.audience,c.device,c.created_at FROM insider_funnel_checkouts c
	 WHERE EXISTS(SELECT 1 FROM insider_funnel_payments p WHERE p.person_id=c.person_id AND p.offer=c.offer AND p.provider=c.provider AND p.paid_at>=c.created_at-interval '1 minute'
	 AND ((c.order_id<>'' AND p.order_id=c.order_id) OR (c.checkout_id<>'' AND p.checkout_id=c.checkout_id)))
	), eligible AS (SELECT DISTINCT journey_id FROM events WHERE created_at>=$1 AND stage IN ('paywall_view','checkout_view','checkout_started') AND ($2='' OR article_id=$2))
	SELECT stage,count(DISTINCT journey_id)::int FROM events WHERE created_at>=$1 AND journey_id IN (SELECT journey_id FROM eligible)
	 AND ($2='' OR article_id=$2) AND ($3='' OR audience=$3) AND ($4='' OR device=$4)
	 AND journey_id IN (SELECT journey_id FROM events WHERE created_at>=$1 AND ($2='' OR article_id=$2) AND ($5='' OR offer=$5) AND ($6='' OR provider=$6))
	 AND (stage NOT IN ('offer_selected','checkout_started','payment_confirmed') OR (($5='' OR offer=$5) AND ($6='' OR provider=$6)))
	 AND (stage<>'article_opened' OR ($5='' AND $6='') OR journey_id IN (SELECT journey_id FROM events WHERE stage='payment_confirmed' AND created_at>=$1 AND ($2='' OR article_id=$2) AND ($5='' OR offer=$5) AND ($6='' OR provider=$6)))
	GROUP BY stage`, f.Since, f.ArticleID, f.Audience, f.Device, f.Offer, f.Provider)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var stage string
		var n int
		if err := rows.Scan(&stage, &n); err != nil {
			return nil, err
		}
		counts[stage] = n
	}
	result := append([]FunnelCount(nil), funnelStages...)
	for i := range result {
		result[i].Count = counts[result[i].Stage]
	}
	return result, rows.Err()
}
func (s *PostgresStore) PruneFunnel(ctx context.Context, before time.Time) error {
	for _, table := range []string{"insider_funnel_events", "insider_funnel_checkouts", "insider_funnel_payments"} {
		if _, err := s.pool.Exec(ctx, "DELETE FROM "+table+" WHERE created_at<$1", before); err != nil {
			return err
		}
	}
	return nil
}

func sortedFunnelPublications(items []*Publication) {
	sort.Slice(items, func(i, j int) bool { return items[i].Title < items[j].Title })
}
