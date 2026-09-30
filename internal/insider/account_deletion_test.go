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
	"os"
	"testing"
	"time"
)

func TestMemoryDeletionRetainsNamesWithoutProfileAttribution(t *testing.T) {
	store := NewMemoryStore()
	testDeletionRetainsNamesWithoutProfileAttribution(t, store)
	testTokenCreationRacesDeletion(t, store)
	testFrozenRecipientErasure(t, store)
}
func TestPostgresDeletionRetainsNamesWithoutProfileAttribution(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	store, err := OpenPostgres(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testDeletionRetainsNamesWithoutProfileAttribution(t, store)
	testTokenCreationRacesDeletion(t, store)
	testFrozenRecipientErasure(t, store)
}
func testDeletionRetainsNamesWithoutProfileAttribution(t *testing.T, store Store) {
	ctx := context.Background()
	person := randomUUID()
	other := randomUUID()
	now := time.Now().UTC()
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "deleted-attribution-" + randomID()
	publication.Authors = []Author{{PersonID: person, Name: "Original author", PublicID: "author-public", PhotoURL: "https://example.com/photo.jpg", ProfileURL: "https://example.com/author"}, {PersonID: other, Name: "Other author", PublicID: "other-public", PhotoURL: "https://example.com/other.jpg", ProfileURL: "https://example.com/other"}}
	publication.PublicAccessCredit = &PublicAccessCredit{PersonID: person, Name: "Original supporter", PublicID: "supporter-public", ProfileURL: "https://example.com/supporter"}
	publication.PublicAccessCredits = []PublicAccessCredit{*publication.PublicAccessCredit, {PersonID: other, Name: "Other supporter", ProfileURL: "https://example.com/other"}}
	publication.PublicAccessContributorCount = 2
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		defer pg.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, publication.ID)
	}
	grant := &AccessGrant{PersonID: person, Benefit: BenefitMembership, SourceKind: AccessSourceManual, SourceReference: "delete-test-" + person, PolicyKey: AccessPolicyComplimentary, StartsAt: now.Add(-time.Hour), EndsAt: pointerTime(now.Add(time.Hour)), CreatedBy: "test-editor", Reason: "Deletion access test"}
	if _, err := store.CreatePolicyAccessGrant(ctx, grant); err != nil {
		t.Fatal(err)
	}
	if allowed, err := store.HasMembershipAccess(ctx, person, now); err != nil || !allowed {
		t.Fatalf("initial membership %v %v", allowed, err)
	}
	subscriber, err := store.GetOrCreateSubscriber(ctx, "deleted-session-"+person+"@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	anonymousConfirmation := &TransactionalEmailJob{Message: testTransactionalMessage("anonymous-confirmation:" + person)}
	anonymousConfirmation.Message.Kind = "insider.subscription_confirmation"
	anonymousConfirmation.Message.SubscriberID = subscriber.ID
	anonymousConfirmation.Message.Recipient.Email = subscriber.Email
	if _, err := store.EnqueueTransactionalEmail(ctx, anonymousConfirmation); err != nil {
		t.Fatal(err)
	}
	subscriber, err = store.GetOrCreateSubscriber(ctx, subscriber.Email, person)
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{}, store, log.New(io.Discard, "", 0))
	requests := []*http.Request{}
	for _, user := range []*User{{Author: Author{PersonID: person}, Roles: []string{"insider-editor"}}, {Subscriber: true, SubscriberID: subscriber.ID}} {
		writer := httptest.NewRecorder()
		server.sessions.Create(writer, user)
		request := httptest.NewRequest(http.MethodGet, "/studio", nil)
		request.AddCookie(writer.Result().Cookies()[0])
		requests = append(requests, request)
		if current, _ := server.sessions.Current(request); current == nil {
			t.Fatal("live session rejected")
		}
	}
	preferences := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	for i := range preferences {
		if preferences[i].Stream == SeriesDeepDives.NewsletterStream() {
			preferences[i].Status = SubscriptionSubscribed
		}
	}
	if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, preferences, nil, "test", now); err != nil {
		t.Fatal(err)
	}
	freeze := func(publicationID string, rejected bool) string {
		t.Helper()
		delivery := &Delivery{ID: randomUUID(), PublicationID: publicationID, Destination: DestinationEmail, Status: DeliveryAccepted, IdempotencyKey: randomUUID(), AvailableAt: now}
		if err := store.ReplaceDeliveries(ctx, publicationID, []*Delivery{delivery}); err != nil {
			t.Fatal(err)
		}
		_, err := store.FreezeCampaignAudience(ctx, &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publicationID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesDeepDives.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, FrozenAt: now, Recipients: []CampaignRecipient{{SubscriberID: subscriber.ID, Email: subscriber.Email}}})
		if rejected {
			if err == nil {
				t.Fatal("stale campaign restored erased contact")
			}
			if _, err := store.CampaignAudience(ctx, delivery.ID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("rejected campaign persisted audience: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		return campaignJobKey(delivery.ID, subscriber.ID)
	}
	queuedKey := freeze(publication.ID, false)
	if allowed, err := store.MailerJobAllowed(ctx, queuedKey); err != nil || !allowed {
		t.Fatalf("live account mail stopped %v %v", allowed, err)
	}
	transactional := &TransactionalEmailJob{Message: testTransactionalMessage("deletion-receipt:" + person)}
	transactional.Message.PersonID = person
	if _, err := store.EnqueueTransactionalEmail(ctx, transactional); err != nil {
		t.Fatal(err)
	}
	// Exercise erasure of an already accepted transactional message too.
	preclaims, err := store.ClaimTransactionalEmails(ctx, "pre-deletion-worker", now.Add(time.Second), time.Minute, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var acceptedClaim *TransactionalEmailJob
	for _, job := range preclaims {
		if job.Message.IdempotencyKey == transactional.Message.IdempotencyKey {
			acceptedClaim = job
			job.State = transactionalEmailSent
			job.AcceptedAt = &now
			if err := store.UpdateTransactionalEmail(ctx, job); err != nil {
				t.Fatal(err)
			}
		}
	}
	if acceptedClaim == nil {
		t.Fatal("receipt was not claimed before deletion")
	}
	var deletionTokens []*SubscriberToken
	for _, purpose := range []SubscriberTokenPurpose{SubscriberTokenConfirmation, SubscriberTokenPreferences} {
		stream := ""
		if purpose == SubscriberTokenConfirmation {
			stream = SeriesDeepDives.NewsletterStream()
		}
		_, token, err := NewSubscriberToken(subscriber.ID, purpose, stream, "deletion-test", now, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SaveSubscriberToken(ctx, token); err != nil {
			t.Fatal(err)
		}
		deletionTokens = append(deletionTokens, token)
	}
	projections, err := store.ClaimSubscriberProjections(ctx, "deletion-test", now.Add(time.Second), time.Minute, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var staleProjection *SubscriberProjection
	for _, projection := range projections {
		if projection.SubscriberID == subscriber.ID {
			staleProjection = projection
		}
	}
	if staleProjection == nil {
		t.Fatal("subscriber projection was not claimed")
	}
	stale := clonePublication(publication)
	if err := store.BeginAccountDeletion(ctx, person, "wrong-event", now); err == nil {
		t.Fatal("mismatched deletion event accepted")
	}
	for i := 0; i < 2; i++ {
		if err := store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, now.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ConfirmSubscription(ctx, deletionTokens[0].TokenHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted confirmation remains usable: %v", err)
	}
	if _, err := store.SubscriberByPreferenceToken(ctx, deletionTokens[1].TokenHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted preference token remains usable: %v", err)
	}
	for _, token := range deletionTokens {
		if err := store.SaveSubscriberToken(ctx, token); !errors.Is(err, ErrAccountDeleted) {
			t.Fatalf("deleted token recreated: %v", err)
		}
	}
	if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, preferences, nil, "stale", now); !errors.Is(err, ErrAccountDeleted) {
		t.Fatalf("deleted preferences rewritten: %v", err)
	}
	staleProjection.State = "sent"
	if err := store.UpdateSubscriberProjection(ctx, staleProjection); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale projection update accepted: %v", err)
	}
	projectionServer := NewServer(ServerConfig{ProjectionEndpoint: "http://invalid.invalid"}, store, log.New(io.Discard, "", 0))
	if err := projectionServer.deliverSubscriberProjection(ctx, staleProjection); !errors.Is(err, ErrAccountDeleted) {
		t.Fatalf("deleted projection attempted delivery: %v", err)
	}
	projections, err = store.ClaimSubscriberProjections(ctx, "after-deletion", now.Add(time.Hour), time.Minute, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, projection := range projections {
		if projection.SubscriberID == subscriber.ID {
			t.Fatal("deleted projection recreated")
		}
	}
	if pg, ok := store.(*PostgresStore); ok {
		var tokens, projections int
		if err := pg.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM insider_subscriber_tokens WHERE subscriber_id=$1::uuid), (SELECT count(*) FROM insider_subscriber_projection_outbox WHERE subscriber_id=$1::uuid)`, subscriber.ID).Scan(&tokens, &projections); err != nil || tokens != 0 || projections != 0 {
			t.Fatalf("deleted subscriber jobs retained: tokens=%d projections=%d err=%v", tokens, projections, err)
		}
	}
	if allowed, err := store.MailerJobAllowed(ctx, queuedKey); err != nil || allowed {
		t.Fatalf("deleted account mail not stopped %v %v", allowed, err)
	}
	eligible, err := store.EligibleSubscribers(ctx, []string{SeriesDeepDives.NewsletterStream()}, DeliveryAsPublished, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range eligible {
		if candidate.ID == subscriber.ID {
			t.Fatal("deleted account selected for new campaign")
		}
	}
	// A stale selection cannot freeze the erased email into a new audience.
	later := clonePublication(publication)
	later.ID = ""
	later.Slug += "-later"
	if err := store.Save(ctx, later); err != nil {
		t.Fatal(err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		defer pg.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, later.ID)
	}
	freeze(later.ID, true)
	pending, err := store.PendingMailerSuppressions(ctx, now.Add(24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, job := range pending {
		found[job.JobKey] = true
	}
	if !found[queuedKey] {
		t.Fatal("deletion stop markers not durable")
	}
	erasures, err := store.PendingMailerErasures(ctx, now.Add(24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	eraseFound := map[string]bool{}
	for _, job := range erasures {
		eraseFound[job.JobKey] = true
	}
	if !eraseFound[queuedKey] {
		t.Fatal("remote erasure jobs missing")
	}
	if err := store.FinishMailerErasure(ctx, queuedKey, now, "unavailable"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishMailerErasure(ctx, queuedKey, now, ""); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishMailerErasure(ctx, queuedKey, now, "late failure"); err != nil {
		t.Fatal(err)
	}
	erasures, err = store.PendingMailerErasures(ctx, now.Add(24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range erasures {
		if job.JobKey == queuedKey {
			t.Fatal("late failure revived acknowledged erasure")
		}
	}
	anonKey := "insider:" + anonymousConfirmation.Message.IdempotencyKey
	anonErasures, err := store.PendingMailerErasures(ctx, now.Add(24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	anonFound := false
	for _, job := range anonErasures {
		if job.JobKey == anonKey {
			anonFound = true
		}
	}
	if !anonFound {
		t.Fatal("pre-link confirmation erasure missing")
	}
	if _, err := store.EnqueueTransactionalEmail(ctx, anonymousConfirmation); !errors.Is(err, ErrAccountDeleted) {
		t.Fatalf("deleted subscriber confirmation accepted: %v", err)
	}
	if err := server.sendTransactionalEmail(ctx, anonymousConfirmation.Message); !errors.Is(err, ErrAccountDeleted) {
		t.Fatalf("pre-link stale confirmation not stopped: %v", err)
	}
	erasedSubscriber, err := store.SubscriberByID(ctx, subscriber.ID)
	if err != nil || erasedSubscriber.Email != "" || erasedSubscriber.SharedContactID != "" || erasedSubscriber.PausedUntil != nil || erasedSubscriber.PersonID != person || erasedSubscriber.Active(now) {
		t.Fatalf("subscriber contact not erased: %+v %v", erasedSubscriber, err)
	}
	fresh, err := store.GetOrCreateSubscriber(ctx, subscriber.Email, "")
	if err != nil || fresh.ID == subscriber.ID || fresh.PersonID != "" || fresh.Active(now) {
		t.Fatalf("new signup inherited deleted subscriber: %+v %v", fresh, err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		for _, query := range []string{
			`UPDATE insider_subscribers SET email='restored@example.com' WHERE id=$1::uuid`,
			`UPDATE insider_subscribers SET shared_contact_id='restored' WHERE id=$1::uuid`,
			`UPDATE insider_subscribers SET person_id='' WHERE id=$1::uuid`,
		} {
			if _, err := pg.pool.Exec(ctx, query, subscriber.ID); err == nil {
				t.Fatal("deleted subscriber contact/identity restored")
			}
		}
	}
	if _, err := store.GetOrCreateSubscriber(ctx, "new-"+person+"@example.com", person); !errors.Is(err, ErrAccountDeleted) {
		t.Fatalf("deleted person linked to new email: %v", err)
	}
	transactionalKey := "insider:" + transactional.Message.IdempotencyKey
	erasures, err = store.PendingMailerErasures(ctx, now.Add(24*time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	receiptErasure := false
	for _, job := range erasures {
		if job.JobKey == transactionalKey {
			receiptErasure = true
		}
	}
	if !receiptErasure {
		t.Fatal("transactional erasure missing")
	}
	lateMessage := &TransactionalEmailJob{Message: testTransactionalMessage("deletion-receipt-late:" + person)}
	lateMessage.Message.PersonID = person
	if _, err := store.EnqueueTransactionalEmail(ctx, lateMessage); !errors.Is(err, ErrAccountDeleted) {
		t.Fatalf("late transactional mail accepted: %v", err)
	}
	if err := server.sendTransactionalEmail(ctx, transactional.Message); !errors.Is(err, ErrAccountDeleted) {
		t.Fatalf("stale transactional worker not stopped: %v", err)
	}
	claimed, err := store.ClaimTransactionalEmails(ctx, "deleted-account-test", now.Add(time.Hour), time.Minute, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range claimed {
		if job.Message.PersonID == person {
			t.Fatal("deleted recipient mail was claimable")
		}
	}
	for _, key := range []string{transactional.Message.IdempotencyKey, anonymousConfirmation.Message.IdempotencyKey} {
		var stored *TransactionalEmailJob
		switch target := store.(type) {
		case *MemoryStore:
			target.mu.RLock()
			stored = cloneTransactionalEmail(target.transactionalEmails[key])
			target.mu.RUnlock()
		case *PostgresStore:
			stored, err = scanTransactionalEmail(target.pool.QueryRow(ctx, transactionalEmailSelect+` WHERE idempotency_key=$1`, key))
			if err != nil {
				t.Fatal(err)
			}
		}
		if stored == nil || stored.ErasedAt == nil || stored.State != transactionalEmailErased || stored.Message.Recipient.Email != "" || stored.Message.Subject != "" || stored.Message.Text != "" || stored.Message.HTML != "" || stored.LastError != "" || stored.LeaseUntil != nil || stored.LeasedBy != "" {
			t.Fatalf("local content or active lease remains: %#v", stored)
		}
		if stored.Message.IdempotencyKey != key {
			t.Fatal("deduplication identity lost")
		}
	}
	acceptedClaim.State = transactionalEmailSent
	if err := store.UpdateTransactionalEmail(ctx, acceptedClaim); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stale worker rewrote erased mail: %v", err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		if _, err := pg.pool.Exec(ctx, `UPDATE insider_transactional_email_outbox SET text_body='restored private content' WHERE idempotency_key=$1`, transactional.Message.IdempotencyKey); err == nil {
			t.Fatal("database allowed erased message resurrection")
		}
	}
	for _, request := range requests {
		if current, _ := server.sessions.Current(request); current != nil {
			t.Fatal("deleted account session remained valid")
		}
	}
	if allowed, err := store.HasMembershipAccess(ctx, person, now); err != nil || allowed {
		t.Fatalf("deleted membership allowed %v %v", allowed, err)
	}
	if allowed, err := store.HasPaidAccess(ctx, person, publication.ID, now); err != nil || allowed {
		t.Fatalf("deleted article access allowed %v %v", allowed, err)
	}
	// Preserve accounting/grant history, but late grants must not reactivate access.
	late := cloneAccessGrant(grant)
	late.SourceReference += "-late"
	late.ID = ""
	if _, err := store.CreatePolicyAccessGrant(ctx, late); err != nil {
		t.Fatal(err)
	}
	if allowed, err := store.HasMembershipAccess(ctx, person, now); err != nil || allowed {
		t.Fatalf("late grant restored deleted account %v %v", allowed, err)
	}
	check := func() {
		t.Helper()
		saved, err := store.GetByID(ctx, publication.ID)
		if err != nil {
			t.Fatal(err)
		}
		author := saved.Authors[0]
		if author.Name != "Original author" || author.PersonID != person || author.PhotoURL != "" || author.ProfileURL != "" || author.PublicID != "" {
			t.Fatalf("author attribution %#v", author)
		}
		if saved.Authors[1].ProfileURL == "" || saved.Authors[1].PhotoURL == "" {
			t.Fatal("other author changed")
		}
		if saved.PublicAccessCredit.Name != "Original supporter" || saved.PublicAccessCredit.ProfileURL != "" || saved.PublicAccessCredit.PublicID != "" || saved.PublicAccessCredits[0].ProfileURL != "" || saved.PublicAccessCredits[1].ProfileURL == "" || saved.PublicAccessContributorCount != 2 {
			t.Fatalf("credit attribution %#v", saved.PublicAccessCredits)
		}
	}
	check()
	// A stale editor/import snapshot must not restore removed links or photos.
	if err := store.Save(ctx, stale); err != nil {
		t.Fatal(err)
	}
	check()
	if pg, ok := store.(*PostgresStore); ok {
		var requested time.Time
		var complete *time.Time
		if err := pg.pool.QueryRow(ctx, `SELECT requested_at,completed_at FROM insider_account_deletions WHERE person_id=$1`, person).Scan(&requested, &complete); err != nil || !requested.Equal(now.Truncate(time.Microsecond)) || complete != nil {
			t.Fatalf("deletion incorrectly acknowledged or replay changed timestamp: %v %v %v", requested, complete, err)
		}
	}
}

func TestSessionDeletionLookupFailureDeniesAccessUntilRecovery(t *testing.T) {
	manager := NewSessionManager(false)
	writer := httptest.NewRecorder()
	manager.Create(writer, &User{Author: Author{PersonID: "reader"}})
	request := httptest.NewRequest(http.MethodGet, "/account", nil)
	request.AddCookie(writer.Result().Cookies()[0])
	manager.UserAllowed = func(context.Context, *User) (bool, error) { return false, io.ErrUnexpectedEOF }
	if user, _ := manager.Current(request); user != nil {
		t.Fatal("failed deletion lookup granted session access")
	}
	manager.UserAllowed = func(context.Context, *User) (bool, error) { return true, nil }
	if user, _ := manager.Current(request); user == nil {
		t.Fatal("temporary lookup failure permanently removed a valid session")
	}
	manager.UserAllowed = func(context.Context, *User) (bool, error) { return false, nil }
	if user, _ := manager.Current(request); user != nil {
		t.Fatal("deleted session granted access")
	}
	manager.UserAllowed = func(context.Context, *User) (bool, error) { return true, nil }
	if user, _ := manager.Current(request); user != nil {
		t.Fatal("revoked session was resurrected")
	}
}

// Regardless of which transaction wins, deletion must remove a saved token or
// reject the writer after it obtains the subscriber lock.
func testTokenCreationRacesDeletion(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 8; i++ {
		person := randomUUID()
		subscriber, err := store.GetOrCreateSubscriber(ctx, "race-"+person+"@example.com", person)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		_, token, err := NewSubscriberToken(subscriber.ID, SubscriberTokenConfirmation, SeriesDeepDives.NewsletterStream(), "race-test", now, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		saved := make(chan error, 1)
		deleted := make(chan error, 1)
		go func() { <-start; saved <- store.SaveSubscriberToken(ctx, token) }()
		go func() { <-start; deleted <- store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, now) }()
		close(start)
		saveErr, deleteErr := <-saved, <-deleted
		if deleteErr != nil || (saveErr != nil && !errors.Is(saveErr, ErrAccountDeleted)) {
			t.Fatalf("token/deletion race: save=%v deletion=%v", saveErr, deleteErr)
		}
		if _, err := store.ConfirmSubscription(ctx, token.TokenHash, now); !errors.Is(err, ErrNotFound) {
			t.Fatalf("concurrent token survived deletion: %v", err)
		}
	}
}

func testFrozenRecipientErasure(t *testing.T, store Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "recipient-erasure-" + randomID()
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		defer pg.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, publication.ID)
	}
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryAccepted, IdempotencyKey: randomUUID(), AvailableAt: now}
	if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
		t.Fatal(err)
	}
	audience := &CampaignAudience{DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Streams: []string{SeriesDeepDives.NewsletterStream()}, DeliveryMode: DeliveryAsPublished, FrozenAt: now}
	var subscribers []*Subscriber
	for i := 0; i < 2; i++ {
		person := randomUUID()
		subscriber, err := store.GetOrCreateSubscriber(ctx, person+"@example.com", person)
		if err != nil {
			t.Fatal(err)
		}
		subscribers = append(subscribers, subscriber)
		audience.Recipients = append(audience.Recipients, CampaignRecipient{SubscriberID: subscriber.ID, Email: subscriber.Email, SharedContactID: "contact-" + person})
	}
	if _, err := store.FreezeCampaignAudience(ctx, audience); err != nil {
		t.Fatal(err)
	}
	payload := campaignRequest{PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey, Subject: "Unchanged article"}
	for _, subscriber := range subscribers {
		payload.Recipients = append(payload.Recipients, campaignRecipientRequest{SubscriberID: subscriber.ID, Email: subscriber.Email, PreferencesURL: "signed-preferences-" + subscriber.ID, ArticleURL: "signed-article-" + subscriber.ID})
		payload.Jobs = append(payload.Jobs, directMailerJob{JobKey: campaignJobKey(delivery.ID, subscriber.ID), To: subscriber.Email, Subject: "Newsletter", Text: "Private links for " + subscriber.ID, HTML: "<p>" + subscriber.ID + "</p>", UnsubscribeURL: "signed-unsubscribe-" + subscriber.ID})
	}
	originalPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	delivery.Payload = originalPayload
	if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
		t.Fatal(err)
	}
	assertPayload := func(deleted int) {
		t.Helper()
		deliveries, err := store.Deliveries(ctx, publication.ID)
		if err != nil || len(deliveries) != 1 {
			t.Fatalf("payload reload: %v", err)
		}
		var remaining campaignRequest
		if err := json.Unmarshal(deliveries[0].Payload, &remaining); err != nil {
			t.Fatal(err)
		}
		if len(remaining.Jobs) != 2-deleted || len(remaining.Recipients) != 2-deleted || remaining.Subject != payload.Subject {
			t.Fatalf("incorrect payload erasure: %s", deliveries[0].Payload)
		}
		for _, subscriber := range subscribers[:deleted] {
			if bytes.Contains(deliveries[0].Payload, []byte(subscriber.Email)) || bytes.Contains(deliveries[0].Payload, []byte(subscriber.ID)) {
				t.Fatal("rendered recipient data retained")
			}
		}
		if deleted == 1 {
			if remaining.Jobs[0] != payload.Jobs[1] || remaining.Recipients[0] != payload.Recipients[1] {
				t.Fatal("unrelated rendered message changed")
			}
		}
	}
	for index, subscriber := range subscribers {
		if pg, ok := store.(*PostgresStore); ok && index == 0 {
			testDeletionWithClaimedDelivery(t, pg, subscriber, delivery, originalPayload)
		} else if err := store.BeginAccountDeletion(ctx, subscriber.PersonID, "account-deleted:"+subscriber.PersonID, now); err != nil {
			t.Fatal(err)
		}
		assertPayload(index + 1)
		// A stale upsert must not restore rendered messages or signed links.
		delivery.Payload = originalPayload
		if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
			t.Fatal(err)
		}
		assertPayload(index + 1)
		// A first payload freeze after deletion must return sanitized data too.
		delivery.Payload = nil
		delivery.Status = DeliveryProcessing
		delivery.LeasedBy = "erasure-test"
		delivery.Attempts = 1
		until := time.Now().Add(time.Minute)
		delivery.LeaseUntil = &until
		if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
			t.Fatal(err)
		}
		frozen, err := store.FreezeEmailPayload(ctx, delivery, originalPayload)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(frozen, []byte(subscriber.ID)) {
			t.Fatal("freeze returned erased data to worker")
		}
		assertPayload(index + 1)
		current, err := store.CampaignAudience(ctx, delivery.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(current.Recipients) != 1-index {
			t.Fatalf("erased recipient exposed: %+v", current.Recipients)
		}
		if index == 0 {
			remaining := current.Recipients[0]
			if remaining.SubscriberID != subscribers[1].ID || remaining.Email != subscribers[1].Email || remaining.SharedContactID != "contact-"+subscribers[1].PersonID {
				t.Fatalf("unrelated recipient changed: %+v", remaining)
			}
		}
		replay, err := store.FreezeCampaignAudience(ctx, audience)
		if err != nil || len(replay.Recipients) != len(current.Recipients) {
			t.Fatalf("stale freeze restored recipient: %+v %v", replay, err)
		}
		if allowed, err := store.MailerJobAllowed(ctx, campaignJobKey(delivery.ID, subscriber.ID)); err != nil || allowed {
			t.Fatalf("erasure lost suppression: %v %v", allowed, err)
		}
	}
	if pg, ok := store.(*PostgresStore); ok {
		var count int
		if err := pg.pool.QueryRow(ctx, `SELECT count(*) FROM insider_campaign_audience_recipients WHERE delivery_id=$1::uuid AND email::text='' AND shared_contact_id=''`, delivery.ID).Scan(&count); err != nil || count != 2 {
			t.Fatalf("recipient tombstones missing: %d %v", count, err)
		}
		if _, err := pg.pool.Exec(ctx, `UPDATE insider_campaign_audience_recipients SET email=$3 WHERE delivery_id=$1::uuid AND subscriber_id=$2::uuid`, delivery.ID, subscribers[0].ID, subscribers[0].Email); err == nil {
			t.Fatal("erased recipient contact restored")
		}
	} else if memory, ok := store.(*MemoryStore); ok {
		memory.mu.RLock()
		defer memory.mu.RUnlock()
		for _, recipient := range memory.campaignAudiences[delivery.ID].Recipients {
			if recipient.Email != "" || recipient.SharedContactID != "" {
				t.Fatal("recipient contact retained in memory")
			}
		}
	}
}

// A worker may already hold the delivery lock when deletion starts. Its stale
// write must be sanitized after deletion markers commit, without a lock cycle.
func testDeletionWithClaimedDelivery(t *testing.T, store *PostgresStore, subscriber *Subscriber, delivery *Delivery, original json.RawMessage) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `SELECT id FROM insider_deliveries WHERE id=$1::uuid FOR UPDATE`, delivery.ID); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		finished <- store.BeginAccountDeletion(ctx, subscriber.PersonID, "account-deleted:"+subscriber.PersonID, time.Now().UTC())
	}()
	for {
		deleted, err := store.AccountDeleted(ctx, subscriber.PersonID)
		if err != nil {
			t.Fatal(err)
		}
		if deleted {
			break
		}
		select {
		case err := <-finished:
			t.Fatalf("deletion ended before markers committed: %v", err)
		case <-ctx.Done():
			t.Fatal("deletion could not commit while worker held delivery lock")
		case <-time.After(5 * time.Millisecond):
		}
	}
	var sanitized json.RawMessage
	if err := tx.QueryRow(ctx, `UPDATE insider_deliveries SET payload=$2::jsonb WHERE id=$1::uuid RETURNING payload`, delivery.ID, original).Scan(&sanitized); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sanitized, []byte(subscriber.ID)) {
		t.Fatal("concurrent worker restored deleted message")
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("deletion did not finish after worker released delivery")
	}
}
