package insider

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// WeeklyDigestSchedule is a recurring email job. Each stream has one schedule;
// LastCutoff and the next job advance atomically with the generated campaign.
type WeeklyDigestSchedule struct {
	Stream     string
	Enabled    bool
	Weekday    time.Weekday
	Hour       int
	Minute     int
	Timezone   string
	NextSendAt time.Time
	LastCutoff time.Time
	Version    int64
	UpdatedBy  string
	UpdatedAt  time.Time
}

func (s WeeklyDigestSchedule) Validate() error {
	stream, ok := newsletterStream(s.Stream)
	if !ok || !stream.AllowDigest {
		return errors.New("this stream does not support weekly digests")
	}
	if s.Weekday < time.Sunday || s.Weekday > time.Saturday || s.Hour < 0 || s.Hour > 23 || s.Minute < 0 || s.Minute > 59 {
		return errors.New("choose a valid weekly day and time")
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil || s.Timezone == "" {
		return errors.New("choose a valid timezone")
	}
	if s.UpdatedBy == "" {
		return errors.New("an editor is required to update the digest schedule")
	}
	return nil
}

// Choose the first occurrence of a local clock time. In a spring-forward gap,
// use the first valid minute after that time; a repeated fall-back hour sends once.
func (s WeeklyDigestSchedule) NextAfter(after time.Time) time.Time {
	loc, _ := time.LoadLocation(s.Timezone)
	local := after.In(loc)
	for offset := 0; offset <= 7; offset++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+offset, 0, 0, 0, 0, loc)
		if day.Weekday() != s.Weekday {
			continue
		}
		end := day.AddDate(0, 0, 1)
		for instant := day; instant.Before(end); instant = instant.Add(time.Minute) {
			clock := instant.In(loc)
			if clock.Hour()*60+clock.Minute() < s.Hour*60+s.Minute {
				continue
			}
			if instant.After(after) {
				return instant.UTC()
			}
			break
		}
	}
	panic("weekly digest time could not be resolved")
}

func prepareDigestSchedule(next *WeeklyDigestSchedule, current *WeeklyDigestSchedule, expected int64, now time.Time) error {
	if err := next.Validate(); err != nil {
		return err
	}
	if current == nil && expected != 0 || current != nil && current.Version != expected {
		return ErrEditorialConflict
	}
	next.Version, next.UpdatedAt = expected+1, now.UTC()
	if current != nil && current.Enabled {
		next.LastCutoff = current.LastCutoff
	}
	if current != nil && current.Enabled && next.Enabled && next.Weekday == current.Weekday && next.Hour == current.Hour && next.Minute == current.Minute && next.Timezone == current.Timezone {
		next.NextSendAt = current.NextSendAt
	} else {
		next.NextSendAt = next.NextAfter(now)
	}
	if current == nil || !current.Enabled {
		// Start with the week before the first send and never resend a period
		// already covered before this schedule was paused.
		loc, _ := time.LoadLocation(next.Timezone)
		next.LastCutoff = next.NextSendAt.In(loc).AddDate(0, 0, -7).UTC()
		if current != nil && current.LastCutoff.After(next.LastCutoff) {
			next.LastCutoff = current.LastCutoff
		}
	}
	return nil
}

func digestCutoff(s WeeklyDigestSchedule, now time.Time) time.Time {
	// Recover after downtime with one catch-up email, rather than a burst of old
	// weekly sends. Keep the previous cutoff so no eligible stories are lost.
	cutoff := s.NextSendAt
	for next := s.NextAfter(cutoff); !next.After(now); next = s.NextAfter(cutoff) {
		cutoff = next
	}
	return cutoff
}

func digestStories(items []*Publication, schedule WeeklyDigestSchedule, cutoff time.Time) []*Publication {
	var stories []*Publication
	for _, p := range items {
		if p.Kind == KindDigest || p.Status != StatusPublished || p.PublishedAt == nil || p.PublishedAt.After(cutoff) || !p.DeliversTo(DestinationEmail) {
			continue
		}
		selected := false
		for _, stream := range p.EmailStreams {
			if stream == schedule.Stream {
				selected = true
			}
		}
		available := *p.PublishedAt
		if p.EmailSendAt != nil && p.EmailSendAt.After(available) {
			available = *p.EmailSendAt
		}
		if selected && available.After(schedule.LastCutoff) && !available.After(cutoff) {
			stories = append(stories, p)
		}
	}
	sort.Slice(stories, func(i, j int) bool {
		if stories[i].PublishedAt.Equal(*stories[j].PublishedAt) {
			return stories[i].ID < stories[j].ID
		}
		return stories[i].PublishedAt.Before(*stories[j].PublishedAt)
	})
	return stories
}

func digestWaitingOnPublication(items []*Publication, schedule WeeklyDigestSchedule, cutoff time.Time) bool {
	for _, p := range items {
		if p.Status != StatusScheduled || p.PublishAt == nil || p.PublishAt.After(cutoff) || !p.DeliversTo(DestinationEmail) {
			continue
		}
		for _, stream := range p.EmailStreams {
			if stream == schedule.Stream {
				return true
			}
		}
	}
	return false
}

func newWeeklyDigest(schedule WeeklyDigestSchedule, cutoff, now time.Time, stories []*Publication, baseURL string) *Publication {
	if len(stories) == 0 {
		return nil
	}
	definition, _ := newsletterStream(schedule.Stream)
	loc, _ := time.LoadLocation(schedule.Timezone)
	title := definition.Name + " · Weekly digest · " + cutoff.In(loc).Format("January 2")
	var body strings.Builder
	links := make(map[string]string)
	fmt.Fprintf(&body, "Your weekly roundup of %s from bitcoin++ Insider Edition.\n\n", markdownPlainText(definition.Name))
	for _, story := range stories {
		// Only already-public metadata enters a digest. Bodies, protected media,
		// pending revisions and unannounced drafts are never copied into it.
		fmt.Fprintf(&body, "## [%s](%s/p/%s)\n\n%s\n\n", markdownPlainText(story.Title), strings.TrimRight(baseURL, "/"), story.Slug, markdownPlainText(story.Dek))
		if story.EffectiveAccess(now) == AccessMembers {
			body.WriteString("*Member story*\n\n")
		}
		if story.EffectiveAccess(now) == AccessSubscribers {
			body.WriteString("*Subscriber story*\n\n")
			links[strings.TrimRight(baseURL, "/")+"/p/"+story.Slug] = story.ID
		}
	}
	p := &Publication{
		Slug: "weekly-" + strings.TrimPrefix(schedule.Stream, "insider.") + "-" + cutoff.UTC().Format("20060102-150405"),
		Kind: KindDigest, Status: StatusPublished, Access: AccessPublic,
		Series: PublicationSeries(strings.TrimPrefix(schedule.Stream, "insider.")),
		Title:  title, Dek: fmt.Sprintf("%d new stories in your weekly roundup.", len(stories)), Markdown: body.String(),
		Authors:   []Author{{PersonID: "insider-weekly-digest", Name: "Insider Edition"}},
		PublishAt: &now, PublishedAt: &now, EmailSendAt: &now,
		Destinations: []Destination{DestinationEmail}, EmailStreams: []string{schedule.Stream}, EmailSubject: title,
		DigestLinks: links,
	}
	p.HTML = string(RenderMarkdown(p.Markdown))
	return p
}

func markdownPlainText(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	return strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "*", "\\*", "_", "\\_", "<", "&lt;", ">", "&gt;", "`", "\\`", "!", "\\!", "#", "\\#").Replace(value)
}

func (s *MemoryStore) WeeklyDigestSchedules(_ context.Context) ([]WeeklyDigestSchedule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var schedules []WeeklyDigestSchedule
	for _, schedule := range s.digestSchedules {
		schedules = append(schedules, schedule)
	}
	sort.Slice(schedules, func(i, j int) bool { return schedules[i].Stream < schedules[j].Stream })
	return schedules, nil
}

func (s *MemoryStore) SaveWeeklyDigestSchedule(_ context.Context, next *WeeklyDigestSchedule, expected int64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var current *WeeklyDigestSchedule
	if value, ok := s.digestSchedules[next.Stream]; ok {
		current = &value
	}
	if err := prepareDigestSchedule(next, current, expected, now); err != nil {
		return err
	}
	if s.digestSchedules == nil {
		s.digestSchedules = make(map[string]WeeklyDigestSchedule)
	}
	s.digestSchedules[next.Stream] = *next
	return nil
}

func (s *MemoryStore) GenerateWeeklyDigests(_ context.Context, now time.Time, baseURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if closureEffective(s.serviceClosure, now) {
		return nil
	}
	var items []*Publication
	for _, p := range s.publications {
		items = append(items, p)
	}
	for key, schedule := range s.digestSchedules {
		if !schedule.Enabled || schedule.NextSendAt.After(now) {
			continue
		}
		cutoff := digestCutoff(schedule, now)
		if digestWaitingOnPublication(items, schedule, cutoff) {
			continue
		}
		if p := newWeeklyDigest(schedule, cutoff, now, digestStories(items, schedule, cutoff), baseURL); p != nil {
			if err := p.Validate(); err != nil {
				return err
			}
			s.saveLocked(p)
			s.deliveries[p.ID] = plannedDeliveries(p, now)
		}
		schedule.LastCutoff, schedule.NextSendAt = cutoff, schedule.NextAfter(cutoff)
		schedule.Version++
		s.digestSchedules[key] = schedule
	}
	return nil
}
