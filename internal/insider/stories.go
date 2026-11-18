package insider

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var ErrStoryConflict = errors.New("this story changed; reload it before saving")
var ErrStoryTransition = errors.New("linked story stages follow the publication; use the article editor to review, schedule or publish")
var ErrStoryLinked = errors.New("this publication already has a story card")
var ErrStoryArchived = errors.New("restore the story before creating a draft")

// Planning assignments do not confer publication ownership or access rights.
type StoryCard struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	Brief       string            `json:"brief"`
	Notes       string            `json:"notes"`
	Assignee    string            `json:"assignee"`
	AssigneeID  string            `json:"assignee_id"`
	DueDate     string            `json:"due_date"`
	Stage       string            `json:"stage"`
	Archived    bool              `json:"archived"`
	Version     int64             `json:"version"`
	CreatedBy   string            `json:"created_by"`
	UpdatedBy   string            `json:"updated_by"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	Publication *StoryPublication `json:"publication"`
}

type StoryPublication struct {
	ID                 string            `json:"id"`
	Title              string            `json:"title"`
	Status             PublicationStatus `json:"status"`
	UpdatedAt          time.Time         `json:"updated_at"`
	PublishAt          *time.Time        `json:"publish_at"`
	HasPendingRevision bool              `json:"has_pending_revision"`
}

func (c *StoryCard) StageLabel() string {
	return map[string]string{"idea": "Idea", "assigned": "Assigned", "draft": "Drafting", "in_review": "In review", "scheduled": "Scheduled", "published": "Published"}[c.Stage]
}

func (c *StoryCard) ETag() string {
	value := fmt.Sprintf("%s:%d", c.ID, c.Version)
	if c.Publication != nil {
		value += ":" + c.Publication.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	return fmt.Sprintf(`"story-%x"`, sha256.Sum256([]byte(value)))
}

func (c *StoryCard) Validate() error {
	c.Title, c.Brief, c.Notes = strings.TrimSpace(c.Title), strings.TrimSpace(c.Brief), strings.TrimSpace(c.Notes)
	c.Assignee, c.AssigneeID = strings.TrimSpace(c.Assignee), strings.TrimSpace(c.AssigneeID)
	if c.Title == "" || len(c.Title) > 500 {
		return errors.New("title is required and must be at most 500 bytes")
	}
	if len(c.Brief) > 10000 || len(c.Notes) > 50000 {
		return errors.New("brief must be at most 10,000 bytes and notes at most 50,000 bytes")
	}
	if len(c.Assignee) > 200 || len(c.AssigneeID) > 200 || (c.AssigneeID != "" && c.Assignee == "") {
		return errors.New("provide an assignee name of at most 200 bytes")
	}
	if c.DueDate != "" {
		if _, err := time.Parse("2006-01-02", c.DueDate); err != nil {
			return errors.New("due_date must be YYYY-MM-DD, or empty to clear it")
		}
	}
	if c.Publication == nil {
		if c.Stage != "idea" && c.Stage != "assigned" {
			return errors.New("choose idea or assigned; create a draft to start writing")
		}
		if c.Stage == "assigned" && c.Assignee == "" {
			return errors.New("choose an assignee before moving to Assigned")
		}
	}
	return nil
}

func cloneStory(c *StoryCard) *StoryCard {
	copy := *c
	if c.Publication != nil {
		p := *c.Publication
		copy.Publication = &p
		if p.PublishAt != nil {
			at := *p.PublishAt
			copy.Publication.PublishAt = &at
		}
	}
	return &copy
}

func projectStory(c *StoryCard, p *Publication) *StoryCard {
	c = cloneStory(c)
	if p != nil {
		c.Publication = &StoryPublication{p.ID, p.Title, p.Status, p.UpdatedAt, p.PublishAt, p.PendingRevision != nil}
		c.Stage = string(p.Status)
	}
	return cloneStory(c)
}

func checkStorySave(current, next *StoryCard, user *User, expected string) error {
	if user == nil || !user.CanReport() {
		return ErrEditorialForbidden
	}
	if current == nil {
		if next.ID != "" || next.Publication != nil || expected != "" {
			return ErrStoryConflict
		}
	} else {
		if expected != current.ETag() {
			return ErrStoryConflict
		}
		if current.Publication != nil && next.Stage != current.Stage {
			return ErrStoryTransition
		}
		if (next.Publication == nil) != (current.Publication == nil) || (next.Publication != nil && next.Publication.ID != current.Publication.ID) {
			return ErrStoryTransition
		}
	}
	return next.Validate()
}

func automaticStory(p *Publication) *StoryCard {
	c := &StoryCard{ID: randomID(), Title: p.Title, Brief: p.Dek, Stage: "idea", Version: 1, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	if len(p.Authors) > 0 {
		c.Assignee, c.AssigneeID, c.CreatedBy, c.UpdatedBy = p.Authors[0].Name, p.Authors[0].PersonID, p.Authors[0].PersonID, p.Authors[0].PersonID
	}
	return projectStory(c, p)
}

func (s *MemoryStore) ensureStoryLocked(p *Publication) {
	if p.Kind == KindDigest {
		return
	}
	if s.stories == nil {
		s.stories = make(map[string]*StoryCard)
	}
	for _, c := range s.stories {
		if c.Publication != nil && c.Publication.ID == p.ID {
			return
		}
	}
	c := automaticStory(p)
	s.stories[c.ID] = c
}

func (s *MemoryStore) storyLocked(id string) (*StoryCard, error) {
	c := s.stories[id]
	if c == nil {
		return nil, ErrNotFound
	}
	var p *Publication
	if c.Publication != nil {
		p = s.publications[c.Publication.ID]
	}
	return projectStory(c, p), nil
}

func (s *MemoryStore) Stories(_ context.Context) ([]*StoryCard, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]*StoryCard, 0, len(s.stories))
	for id := range s.stories {
		c, _ := s.storyLocked(id)
		items = append(items, c)
	}
	sortStories(items)
	return items, nil
}

func sortStories(items []*StoryCard) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].ID > items[j].ID
		}
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
}

func (s *MemoryStore) Story(_ context.Context, id string) (*StoryCard, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.storyLocked(id)
}

func (s *MemoryStore) SaveStory(_ context.Context, next *StoryCard, user *User, expected string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var current *StoryCard
	if next.ID != "" {
		var err error
		current, err = s.storyLocked(next.ID)
		if err != nil {
			return err
		}
	}
	if err := checkStorySave(current, next, user, expected); err != nil {
		return err
	}
	now := time.Now().UTC()
	if current == nil {
		next.ID, next.CreatedBy, next.CreatedAt, next.Version = randomID(), user.PersonID, now, 1
	} else {
		next.CreatedBy, next.CreatedAt, next.Version = current.CreatedBy, current.CreatedAt, current.Version+1
	}
	next.UpdatedBy, next.UpdatedAt = user.PersonID, now
	if s.stories == nil {
		s.stories = make(map[string]*StoryCard)
	}
	s.stories[next.ID] = cloneStory(next)
	return nil
}

func storyDraft(c *StoryCard, user *User) *Publication {
	// Assignment is planning metadata. Creating a draft uses the authenticated
	// author's byline, matching the existing editorial API's ownership rule.
	return &Publication{Title: c.Title, Slug: slugify(c.Title) + "-" + randomID()[:8], Kind: KindArticle, Series: SeriesDeepDives, Status: StatusDraft, Access: AccessPublic, Authors: []Author{user.Author}, Destinations: []Destination{DestinationWeb}}
}

func checkStoryDraft(c *StoryCard, user *User, expected string) error {
	if user == nil || !user.CanReport() {
		return ErrEditorialForbidden
	}
	if c.ETag() != expected {
		return ErrStoryConflict
	}
	if c.Archived {
		return ErrStoryArchived
	}
	if c.Publication != nil {
		return ErrStoryLinked
	}
	return nil
}

func (s *MemoryStore) CreateStoryDraft(_ context.Context, id string, user *User, expected string) (*StoryCard, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.storyLocked(id)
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
	s.saveLocked(p)
	// Replace the automatic card inside the same lock; readers see one card.
	for key, other := range s.stories {
		if other.Publication != nil && other.Publication.ID == p.ID {
			delete(s.stories, key)
		}
	}
	c = projectStory(c, p)
	c.Version++
	c.UpdatedAt, c.UpdatedBy = time.Now().UTC(), user.PersonID
	if c.Assignee == "" {
		c.Assignee, c.AssigneeID = user.Name, user.PersonID
	}
	s.stories[id] = cloneStory(c)
	return c, nil
}
