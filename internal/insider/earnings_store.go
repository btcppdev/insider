package insider

import (
	"context"
	"time"
)

func (s *MemoryStore) AuthorEarningsPreference(_ context.Context, personID string) (*AuthorEarningsPreference, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	history := s.earningsPreferences[personID]
	if len(history) == 0 {
		return nil, ErrNotFound
	}
	return cloneAuthorEarningsPreference(history[len(history)-1]), nil
}

func (s *MemoryStore) SaveAuthorEarningsPreference(_ context.Context, preference *AuthorEarningsPreference) error {
	if err := preference.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	copy := cloneAuthorEarningsPreference(preference)
	if copy.ID == "" {
		copy.ID = randomID()
	}
	if copy.SelectedAt.IsZero() {
		copy.SelectedAt = time.Now().UTC()
	}
	s.earningsPreferences[copy.PersonID] = append(s.earningsPreferences[copy.PersonID], copy)
	preference.ID = copy.ID
	preference.SelectedAt = copy.SelectedAt
	return nil
}
