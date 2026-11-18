package insider

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

var errPreferenceConflict = errors.New("preferences changed")
var errPreferenceOwner = errors.New("subscriber does not belong to this account")

type subscriberPreferenceGuard struct {
	PersonID string
	Version  string
}

func (guard *subscriberPreferenceGuard) check(subscriber *Subscriber) error {
	if guard == nil {
		return nil
	}
	if guard.PersonID == "" || guard.PersonID != subscriber.PersonID {
		return errPreferenceOwner
	}
	if guard.Version == "" || guard.Version != subscriberPreferenceVersion(subscriber) {
		return errPreferenceConflict
	}
	return nil
}

// Include update times as well as choices to reject stale A→B→A replays.
// Directory synchronization changes preference timestamps independently of the
// subscriber row, so checking subscriber.updated_at alone would miss changes.
func subscriberPreferenceVersion(subscriber *Subscriber) string {
	type choice struct {
		Stream  string
		Status  SubscriptionStatus
		Mode    DeliveryMode
		Updated time.Time
	}
	choices := make([]choice, 0, len(subscriber.Preferences))
	for _, p := range subscriber.Preferences {
		choices = append(choices, choice{p.Stream, p.Status, p.DeliveryMode, p.UpdatedAt.UTC()})
	}
	sort.Slice(choices, func(i, j int) bool { return choices[i].Stream < choices[j].Stream })
	var pause *time.Time
	if subscriber.PausedUntil != nil {
		at := subscriber.PausedUntil.UTC()
		pause = &at
	}
	b, _ := json.Marshal(struct {
		ID, PersonID string
		Updated      time.Time
		Pause        *time.Time
		Choices      []choice
	}{subscriber.ID, subscriber.PersonID, subscriber.UpdatedAt.UTC(), pause, choices})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// Read only this person's membership grants, without a global-list limit that
// could silently hide older paid or complimentary access.
func (s *MemoryStore) MembershipGrantsByPerson(_ context.Context, personID string) ([]*AccessGrant, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := []*AccessGrant{}
	for _, g := range s.accessGrants {
		if g.PersonID == personID && g.Benefit == BenefitMembership && g.RevokedAt == nil {
			result = append(result, cloneAccessGrant(g))
		}
	}
	return result, nil
}

func (s *PostgresStore) MembershipGrantsByPerson(ctx context.Context, personID string) ([]*AccessGrant, error) {
	rows, err := s.pool.Query(ctx, accessGrantSelect+` WHERE person_id=$1 AND benefit='membership' AND revoked_at IS NULL ORDER BY starts_at,id`, personID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []*AccessGrant{}
	for rows.Next() {
		g, err := scanAccessGrant(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, g)
	}
	return result, rows.Err()
}
