package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWeeklyDigestDST(t *testing.T) {
	s := WeeklyDigestSchedule{Weekday: time.Sunday, Hour: 2, Minute: 30, Timezone: "America/Chicago"}
	check := func(after, want string) {
		t.Helper()
		at, _ := time.Parse(time.RFC3339, after)
		if got := s.NextAfter(at).Format(time.RFC3339); got != want {
			t.Fatalf("after %s got %s want %s", after, got, want)
		}
	}
	check("2026-03-07T15:00:00Z", "2026-03-08T08:00:00Z")
	check("2026-03-08T08:00:00Z", "2026-03-15T07:30:00Z")
	s.Hour = 1
	check("2026-10-31T15:00:00Z", "2026-11-01T06:30:00Z")
	check("2026-11-01T06:30:00Z", "2026-11-08T07:30:00Z")
	check("2026-11-01T07:00:00Z", "2026-11-08T07:30:00Z")
}

func TestWeeklyDigestResumeDoesNotRepeatCoveredPeriod(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	current := WeeklyDigestSchedule{Stream: SeriesDeepDives.NewsletterStream(), Enabled: false, Weekday: time.Friday, Hour: 9, Timezone: "UTC", LastCutoff: now, Version: 3, UpdatedBy: "editor"}
	next := current
	next.Enabled = true
	if err := prepareDigestSchedule(&next, &current, current.Version, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if next.LastCutoff.Before(current.LastCutoff) {
		t.Fatal("resuming repeats an already covered period")
	}
	if !next.NextSendAt.After(now) {
		t.Fatal("resume scheduled a past send")
	}
}

func TestWeeklyDigestPostgresAtomicRollback(t *testing.T) {
	store := sessionTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	schedule := digestTestSchedule(t, store, now)
	digestTestStory(t, store, now.Add(-time.Hour), "Rollback story")
	_, err := store.pool.Exec(ctx, `CREATE FUNCTION fail_digest_delivery() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'injected queue failure'; END; $$ LANGUAGE plpgsql; CREATE TRIGGER fail_digest_delivery BEFORE INSERT ON insider_deliveries FOR EACH ROW EXECUTE FUNCTION fail_digest_delivery()`)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.GenerateWeeklyDigests(ctx, now, "https://insider.example"); err == nil {
		t.Fatal("injected failure did not abort generation")
	}
	if len(allTestDigests(t, store)) != 0 {
		t.Fatal("partial digest survived failed queue transaction")
	}
	after, err := store.WeeklyDigestSchedules(ctx)
	if err != nil || len(after) != 1 || after[0].Version != schedule.Version || !after[0].NextSendAt.Equal(schedule.NextSendAt) {
		t.Fatal("failed transaction advanced schedule")
	}
	if _, err := store.pool.Exec(ctx, `DROP TRIGGER fail_digest_delivery ON insider_deliveries`); err != nil {
		t.Fatal(err)
	}
	if err := store.GenerateWeeklyDigests(ctx, now, "https://insider.example"); err != nil {
		t.Fatal(err)
	}
	if len(allTestDigests(t, store)) != 1 {
		t.Fatal("failed run could not recover")
	}
}

func digestTestStory(t *testing.T, store Store, at time.Time, title string) *Publication {
	t.Helper()
	p := &Publication{Slug: "digest-source-" + randomID(), Kind: KindArticle, Status: StatusPublished, Access: AccessPublic, Series: SeriesDeepDives, Title: title, Dek: "Public summary", Markdown: "PRIVATE BODY MUST NOT BE COPIED", Authors: []Author{{PersonID: "digest-test-author", Name: "Reporter"}}, PublishedAt: &at, PublishAt: &at, Destinations: []Destination{DestinationWeb, DestinationEmail}, EmailStreams: []string{SeriesDeepDives.NewsletterStream()}}
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	return p
}

func digestTestSchedule(t *testing.T, store Store, now time.Time) WeeklyDigestSchedule {
	t.Helper()
	s := WeeklyDigestSchedule{Stream: SeriesDeepDives.NewsletterStream(), Enabled: true, Weekday: now.Weekday(), Hour: now.Hour(), Minute: now.Minute(), Timezone: "UTC", UpdatedBy: "editor"}
	if err := store.SaveWeeklyDigestSchedule(context.Background(), &s, 0, now.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	return s
}

func allTestDigests(t *testing.T, store Store) []*Publication {
	t.Helper()
	items, err := store.List(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	var digests []*Publication
	for _, p := range items {
		if p.Kind == KindDigest {
			digests = append(digests, p)
		}
	}
	return digests
}

func TestWeeklyDigestGeneration(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Minute)
			schedule := digestTestSchedule(t, store, now)
			member := digestTestStory(t, store, now.Add(-time.Hour), "Member investigation")
			member.Access = AccessMembers
			member.PendingRevision = clonePublication(member)
			member.PendingRevision.Title = "PRIVATE REVISION"
			if err := store.Save(ctx, member); err != nil {
				t.Fatal(err)
			}
			subscriber := digestTestStory(t, store, now.Add(-2*time.Hour), "Subscriber story")
			subscriber.Access = AccessSubscribers
			if err := store.Save(ctx, subscriber); err != nil {
				t.Fatal(err)
			}
			old := digestTestStory(t, store, schedule.LastCutoff, "Already covered")
			draft := digestTestStory(t, store, now.Add(-time.Hour), "Unpublished draft")
			draft.Status = StatusDraft
			if err := store.Save(ctx, draft); err != nil {
				t.Fatal(err)
			}
			web := digestTestStory(t, store, now.Add(-time.Hour), "Web only")
			web.Destinations = []Destination{DestinationWeb}
			if err := store.Save(ctx, web); err != nil {
				t.Fatal(err)
			}
			other := digestTestStory(t, store, now.Add(-time.Hour), "Other stream")
			other.EmailStreams = []string{SeriesInterviews.NewsletterStream()}
			if err := store.Save(ctx, other); err != nil {
				t.Fatal(err)
			}
			later := digestTestStory(t, store, now.Add(-time.Hour), "Email delayed")
			future := now.Add(time.Hour)
			later.EmailSendAt = &future
			if err := store.Save(ctx, later); err != nil {
				t.Fatal(err)
			}
			if err := store.GenerateWeeklyDigests(ctx, now.Add(-time.Second), "https://insider.example"); err != nil {
				t.Fatal(err)
			}
			if len(allTestDigests(t, store)) != 0 {
				t.Fatal("generated before weekly time")
			}
			var wg sync.WaitGroup
			failures := make(chan error, 6)
			for i := 0; i < 6; i++ {
				wg.Add(1)
				go func() { defer wg.Done(); failures <- store.GenerateWeeklyDigests(ctx, now, "https://insider.example") }()
			}
			wg.Wait()
			close(failures)
			for err := range failures {
				if err != nil {
					t.Fatal(err)
				}
			}
			digests := allTestDigests(t, store)
			if len(digests) != 1 {
				t.Fatalf("got %d digests", len(digests))
			}
			p := digests[0]
			for _, want := range []string{member.Title, subscriber.Title, "Member story"} {
				if !strings.Contains(p.Markdown, want) {
					t.Fatalf("missing %s", want)
				}
			}
			for _, forbidden := range []string{old.Title, draft.Title, web.Title, other.Title, later.Title, "PRIVATE BODY", "PRIVATE REVISION"} {
				if strings.Contains(p.Markdown, forbidden) {
					t.Fatalf("included %s", forbidden)
				}
			}
			if p.DigestLinks["https://insider.example/p/"+subscriber.Slug] != subscriber.ID {
				t.Fatal("subscriber access link not persisted")
			}
			public, err := store.List(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range public {
				if entry.ID == p.ID {
					t.Fatal("digest appeared in public archive")
				}
			}
			if _, err := store.GetBySlug(ctx, p.Slug); !errors.Is(err, ErrNotFound) {
				t.Fatalf("public slug accessible: %v", err)
			}
			found, err := store.Search(ctx, "Weekly digest", 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range found {
				if entry.ID == p.ID {
					t.Fatal("digest appeared in search")
				}
			}
			deliveries, err := store.Deliveries(ctx, p.ID)
			if err != nil || len(deliveries) != 1 || deliveries[0].Destination != DestinationEmail {
				t.Fatalf("digest deliveries: %+v %v", deliveries, err)
			}
			claims, err := store.ClaimDeliveries(ctx, "digest-worker", now, time.Minute, 10)
			if err != nil || len(claims) != 1 || claims[0].PublicationID != p.ID {
				t.Fatalf("digest claim: %+v %v", claims, err)
			}
			changed := schedule
			if err := store.SaveWeeklyDigestSchedule(ctx, &changed, schedule.Version, now); !errors.Is(err, ErrEditorialConflict) {
				t.Fatalf("stale schedule overwrote generation: %v", err)
			}
			// Catch up across two missed intervals with one combined campaign.
			digestTestStory(t, store, now.Add(8*24*time.Hour), "Catch-up story")
			if err := store.GenerateWeeklyDigests(ctx, now.Add(15*24*time.Hour), "https://insider.example"); err != nil {
				t.Fatal(err)
			}
			if len(allTestDigests(t, store)) != 2 {
				t.Fatal("catch-up did not produce exactly one campaign")
			}
			if err := store.GenerateWeeklyDigests(ctx, now.Add(21*24*time.Hour), "https://insider.example"); err != nil {
				t.Fatal(err)
			}
			if len(allTestDigests(t, store)) != 2 {
				t.Fatal("empty week generated email")
			}
			current, _ := store.WeeklyDigestSchedules(ctx)
			paused := current[0]
			paused.Enabled = false
			if err := store.SaveWeeklyDigestSchedule(ctx, &paused, paused.Version, now.Add(22*24*time.Hour)); err != nil {
				t.Fatal(err)
			}
			digestTestStory(t, store, now.Add(23*24*time.Hour), "Paused story")
			if err := store.GenerateWeeklyDigests(ctx, now.Add(29*24*time.Hour), "https://insider.example"); err != nil {
				t.Fatal(err)
			}
			if len(allTestDigests(t, store)) != 2 {
				t.Fatal("paused schedule sent")
			}
		})
	}
}

func TestWeeklyDigestWaitsForPublicationBacklog(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Minute)
			digestTestSchedule(t, store, now)
			p := digestTestStory(t, store, now, "Due at same time")
			p.Status = StatusScheduled
			p.PublishedAt = nil
			if err := store.Save(ctx, p); err != nil {
				t.Fatal(err)
			}
			if err := store.GenerateWeeklyDigests(ctx, now, "https://insider.example"); err != nil {
				t.Fatal(err)
			}
			if len(allTestDigests(t, store)) != 0 {
				t.Fatal("digest ran before due story")
			}
			if _, err := store.PublishDue(ctx, now, 50); err != nil {
				t.Fatal(err)
			}
			if err := store.GenerateWeeklyDigests(ctx, now.Add(time.Second), "https://insider.example"); err != nil {
				t.Fatal(err)
			}
			digests := allTestDigests(t, store)
			if len(digests) != 1 || !strings.Contains(digests[0].Markdown, p.Title) {
				t.Fatal("due story omitted")
			}
		})
	}
}

func digestTestSubscriber(t *testing.T, store Store, email string, mode DeliveryMode, pause *time.Time) *Subscriber {
	t.Helper()
	ctx := context.Background()
	s, err := store.GetOrCreateSubscriber(ctx, email, "")
	if err != nil {
		t.Fatal(err)
	}
	for i := range s.Preferences {
		if s.Preferences[i].Stream == SeriesDeepDives.NewsletterStream() {
			s.Preferences[i].Status = SubscriptionSubscribed
			s.Preferences[i].DeliveryMode = mode
		}
	}
	if err := store.SaveSubscriberPreferences(ctx, s.ID, s.Preferences, pause, "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestWeeklyDigestDeliveryRetryAndUnsubscribe(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var store Store = NewMemoryStore()
			if backend == "postgres" {
				store = sessionTestStore(t)
			}
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Minute)
			digestTestSchedule(t, store, now)
			p := digestTestStory(t, store, now.Add(-time.Hour), "Subscriber newsletter")
			p.Access = AccessSubscribers
			if err := store.Save(ctx, p); err != nil {
				t.Fatal(err)
			}
			weekly := digestTestSubscriber(t, store, "weekly@example.test", DeliveryWeeklyDigest, nil)
			digestTestSubscriber(t, store, "immediate@example.test", DeliveryAsPublished, nil)
			pause := time.Now().Add(24 * time.Hour)
			digestTestSubscriber(t, store, "paused@example.test", DeliveryWeeklyDigest, &pause)
			var sent []directMailerJob
			mailer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/recipient-status" {
					_, _ = w.Write([]byte(`{"success":true,"code":200,"blocked":false,"reason":""}`))
					return
				}
				if r.URL.Path == "/job" {
					var job directMailerJob
					if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
						t.Error(err)
					}
					sent = append(sent, job)
					_, _ = w.Write([]byte(`{"success":true,"code":200}`))
					return
				}
				t.Errorf("unexpected mailer path %s", r.URL.Path)
			}))
			defer mailer.Close()
			server := NewServer(ServerConfig{BaseURL: "https://insider.example", TrackingSecret: []byte("digest-test-secret"), DemoMode: true, MailerEndpoint: mailer.URL, MailerSecret: "test", MailerFrom: "insider@example.test", MailerDomain: "example.test"}, store, log.New(io.Discard, "", 0))
			if err := store.GenerateWeeklyDigests(ctx, now, "https://insider.example"); err != nil {
				t.Fatal(err)
			}
			digest := allTestDigests(t, store)[0]
			claims, err := store.ClaimDeliveries(ctx, "digest-worker", time.Now(), 2*time.Minute, 10)
			if err != nil || len(claims) != 1 {
				t.Fatalf("claims %v %v", claims, err)
			}
			claim := claims[0]
			audience, err := server.freezeCampaignAudience(ctx, digest, claim)
			if err != nil {
				t.Fatal(err)
			}
			if audience.DeliveryMode != DeliveryWeeklyDigest || len(audience.Recipients) != 1 || audience.Recipients[0].SubscriberID != weekly.ID {
				t.Fatalf("wrong recipients %+v", audience)
			}
			payload := server.publisher.campaignPayload(digest, claim, audience, server.config.TrackingSecret)
			if payload.DeliveryMode != "weekly_digest" || len(payload.Jobs) != 1 || !strings.Contains(payload.Jobs[0].Text, "/auth/subscriber?token=") {
				t.Fatal("digest payload missing scoped subscriber access")
			}
			body, _ := json.Marshal(payload)
			claim.Payload, err = store.FreezeEmailPayload(ctx, claim, body)
			if err != nil {
				t.Fatal(err)
			}
			original := append([]byte(nil), claim.Payload...)
			if _, err := server.publisher.DeliverCampaign(ctx, digest, claim, audience, server.config.TrackingSecret); err != nil {
				t.Fatal(err)
			}
			digest.Markdown = "Changed after original send"
			different, _ := json.Marshal(server.publisher.campaignPayload(digest, claim, audience, []byte("rotated-secret")))
			frozen, err := store.FreezeEmailPayload(ctx, claim, different)
			if err != nil || !bytes.Equal(original, frozen) {
				t.Fatal("retry changed frozen email")
			}
			if _, err := server.publisher.DeliverCampaign(ctx, digest, claim, audience, []byte("rotated-secret")); err != nil {
				t.Fatal(err)
			}
			if len(sent) != 2 || sent[0] != sent[1] {
				t.Fatal("retry changed mailer identity or content")
			}
			if err := store.UnsubscribeCampaign(ctx, weekly.ID, claim.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
			if allowed, err := store.MailerJobAllowed(ctx, sent[0].JobKey); err != nil || allowed {
				t.Fatal("unsubscribe failed to suppress queued digest")
			}
			if _, err := server.publisher.DeliverCampaign(ctx, digest, claim, audience, server.config.TrackingSecret); err != nil {
				t.Fatal(err)
			}
			if len(sent) != 2 {
				t.Fatal("unsubscribed reader was requeued")
			}
			if err := store.CancelDelivery(ctx, digest.ID, DestinationEmail); err != nil {
				t.Fatal(err)
			}
			if _, err := store.FreezeEmailPayload(ctx, claim, body); !errors.Is(err, ErrNotFound) {
				t.Fatalf("canceled lease persisted payload: %v", err)
			}
		})
	}
}

func TestStudioFiltersAndDigestPermissions(t *testing.T) {
	server, store, owned, other := editorialFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	later := now.Add(24 * time.Hour)
	other.Status = StatusScheduled
	other.PublishAt = &later
	other.EmailSendAt = &later
	other.Destinations = []Destination{DestinationWeb, DestinationEmail}
	other.EmailStreams = []string{SeriesDeepDives.NewsletterStream()}
	if err := store.Save(ctx, other); err != nil {
		t.Fatal(err)
	}
	reporter := editorialUser("reporter", "insider-reporter")
	for _, tc := range []struct{ path, want, absent string }{{"/studio?status=draft", owned.Title, other.Title}, {"/studio?status=scheduled", other.Title, owned.Title}, {"/studio?q=Assigned", owned.Title, ""}} {
		response := editorialRequest(t, server, reporter, "GET", tc.path, nil)
		if response.Code != 200 || !strings.Contains(response.Body.String(), tc.want) || (tc.absent != "" && strings.Contains(response.Body.String(), tc.absent)) {
			t.Fatalf("filter %s: %d %s", tc.path, response.Code, response.Body.String())
		}
	}
	contributor := editorialUser("contributor", "insider-contributor")
	response := editorialRequest(t, server, contributor, "GET", "/studio?status=scheduled", nil)
	if strings.Contains(response.Body.String(), other.Title) {
		t.Fatal("unassigned scheduled story exposed")
	}
	form := url.Values{"stream": {SeriesDeepDives.NewsletterStream()}, "enabled": {"1"}, "weekday": {"5"}, "time": {"09:00"}, "version": {"0"}}
	for _, user := range []*User{contributor, reporter} {
		if response := editorialRequest(t, server, user, "POST", "/studio/digests", form); response.Code != 403 {
			t.Fatalf("non-editor changed digest schedule: %d", response.Code)
		}
	}
	editor := editorialUser("editor", "insider-editor")
	if response := editorialRequest(t, server, editor, "POST", "/studio/digests", form); response.Code != 303 {
		t.Fatalf("schedule save: %d %s", response.Code, response.Body.String())
	}
	if response := editorialRequest(t, server, editor, "POST", "/studio/digests", form); response.Code != 409 {
		t.Fatal("stale settings overwrite")
	}
	response = editorialRequest(t, server, editor, "GET", "/studio/digests", nil)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "Next send:") {
		t.Fatalf("settings render: %d %s", response.Code, response.Body.String())
	}
	if response := editorialRequest(t, server, reporter, "GET", "/studio?status=scheduled", nil); !strings.Contains(response.Body.String(), "Automatic weekly digest") {
		t.Fatal("recurring send missing from upcoming view")
	}
}
