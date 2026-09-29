package insider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func TestPostgresPublicationOutboxIntegration(t *testing.T) {
	databaseURL := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	publication := testPublication()
	publication.ID = ""
	publication.Slug = "outbox-integration-" + randomID()
	publication.Kind = KindArticle
	publication.Media = nil
	publication.Status = StatusDraft
	publication.PublishedAt = nil
	publication.PublishAt = nil
	publication.Destinations = []Destination{DestinationWeb, DestinationEmail, DestinationNostr}
	publication.EmailStreams = []string{SeriesDeepDives.NewsletterStream()}
	publication.PermanentPaywallAcknowledged = true
	emailAt := time.Now().UTC().Add(time.Hour)
	publication.EmailSendAt = &emailAt
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	defer store.pool.Exec(ctx, "DELETE FROM insider_publications WHERE id=$1::uuid", publication.ID)
	loaded, err := store.GetByID(ctx, publication.ID)
	if err != nil || !loaded.PermanentPaywallAcknowledged {
		t.Fatalf("persisted editorial acknowledgement = %#v, %v", loaded, err)
	}
	event := publicationNostrEvent(loaded, "https://insider.btcpp.dev", time.Now().UTC().Truncate(time.Second))
	signedEvent := toNostrEvent(event)
	if err := signedEvent.Sign(nostr.Generate()); err != nil {
		t.Fatal(err)
	}
	signing := &NostrSigning{
		PublicationID: publication.ID, RequestID: randomUUID(), State: NostrSigningRequesting,
		SourceDigest: nostrSourceDigest(event), UnsignedEvent: event, RequestedBy: "postgres-editor",
		RequestedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := store.BeginNostrSigning(ctx, signing); err != nil {
		t.Fatal(err)
	}
	loadedSigning, err := store.NostrSigning(ctx, publication.ID)
	if err != nil || loadedSigning.RequestID != signing.RequestID || loadedSigning.State != NostrSigningRequesting {
		t.Fatalf("stored signing request: got request=%q state=%q, want request=%q state=%q, err=%v", loadedSigning.RequestID, loadedSigning.State, signing.RequestID, NostrSigningRequesting, err)
	}
	signedAt := time.Now().UTC()
	loadedSigning.State = NostrSigningSigned
	loadedSigning.SignedEvent = fromNostrEvent(signedEvent)
	loadedSigning.EventID = signedEvent.ID.Hex()
	loadedSigning.SignerPubKey = signedEvent.PubKey.Hex()
	loadedSigning.SignedAt = &signedAt
	loadedSigning.UpdatedAt = signedAt
	if err := store.UpdateNostrSigning(ctx, loadedSigning); err != nil {
		t.Fatal(err)
	}
	loadedSigning, err = store.NostrSigning(ctx, publication.ID)
	if err != nil || loadedSigning.SignedEvent == nil || loadedSigning.SignedEvent.ID != signedEvent.ID.Hex() {
		t.Fatalf("stored signed event: %#v, %v", loadedSigning, err)
	}
	if err := store.PublishNow(ctx, publication); err != nil {
		t.Fatal(err)
	}
	deliveries, err := store.Deliveries(ctx, publication.ID)
	if err != nil || len(deliveries) != 3 {
		t.Fatalf("planned deliveries: %#v %v", deliveries, err)
	}
	claimed, err := store.ClaimDeliveries(ctx, "integration-worker", time.Now().UTC(), time.Minute, 10)
	if err != nil || len(claimed) != 1 || claimed[0].Destination != DestinationNostr {
		t.Fatalf("claim skipped the deferred email: %#v %v", claimed, err)
	}
	claimed[0].Status = DeliveryFailed
	claimed[0].LastError = "relay unavailable"
	claimed[0].Payload = json.RawMessage(`{"relays":[{"relay":"wss://relay.example","status":"failed"}]}`)
	claimed[0].AvailableAt = time.Now().UTC().Add(-time.Second)
	if err := store.UpdateDelivery(ctx, claimed[0]); err != nil {
		t.Fatal(err)
	}
	retried, err := store.ClaimDeliveries(ctx, "integration-worker-2", time.Now().UTC(), time.Minute, 10)
	if err != nil || len(retried) != 1 || retried[0].Attempts != 2 || !json.Valid(retried[0].Payload) || !strings.Contains(string(retried[0].Payload), "relay.example") {
		t.Fatalf("failed delivery was not retried: %#v %v", retried, err)
	}
	if err := store.CancelDelivery(ctx, publication.ID, DestinationNostr); err != nil {
		t.Fatal(err)
	}
	retried[0].Status = DeliveryPublished
	if err := store.UpdateDelivery(ctx, retried[0]); err != ErrNotFound {
		t.Fatalf("canceled leased delivery completed: %v", err)
	}
}

func TestPostgresStandaloneMembershipAndReceiptIntegration(t *testing.T) {
	databaseURL := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	suffix := strings.ToLower(randomID())
	event := MembershipCommerceEvent{
		EventID: "integration-membership-" + suffix, Kind: OpenAccessSettled, ProductCode: monthlyMembershipProduct,
		SourceReference: "integration-purchase-" + suffix, PersonID: "integration-person-" + suffix,
		AmountCents: MonthlyMembershipCents, OccurredAt: now, AccessStartsAt: now, AccessEndsAt: now.AddDate(0, 1, 0),
	}
	if err := store.ApplyMembershipEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyMembershipEvent(ctx, event); err != nil {
		t.Fatalf("membership replay: %v", err)
	}
	if active, err := store.HasMembershipAccess(ctx, event.PersonID, now.Add(time.Hour)); err != nil || !active {
		t.Fatalf("membership access = %v, %v", active, err)
	}
	receipt := &Receipt{
		SourceReference: event.SourceReference, OrderPublicID: "order-" + suffix, PersonID: event.PersonID,
		BuyerEmail: suffix + "@example.test", ProductCode: event.ProductCode, Description: "Insider one-month membership",
		Provider: "stripe", ProviderReference: "cs_" + suffix, MerchantName: "Bitcoin++ Test Merchant",
		AmountCents: event.AmountCents, Currency: "USD", QuotedAt: now.Add(-time.Minute), PaidAt: now,
		AccessEndsAt: &event.AccessEndsAt,
	}
	if created, err := store.SaveReceipt(ctx, receipt); err != nil || !created {
		t.Fatalf("save receipt = %v, %v", created, err)
	}
	if created, err := store.SaveReceipt(ctx, receipt); err != nil || created {
		t.Fatalf("receipt replay = %v, %v", created, err)
	}
	adjustment := &ReceiptAdjustment{
		SourceReference: "stripe:refund-" + suffix, ReceiptSourceReference: receipt.SourceReference,
		PersonID: event.PersonID, ProviderReference: "re_" + suffix, AmountCents: 700,
		Currency: "USD", Reason: "requested_by_customer", AdjustedAt: now.Add(time.Hour),
	}
	if created, err := store.SaveReceiptAdjustment(ctx, adjustment); err != nil || !created {
		t.Fatalf("save adjustment = %v, %v", created, err)
	}
	if created, err := store.SaveReceiptAdjustment(ctx, adjustment); err != nil || created {
		t.Fatalf("adjustment replay = %v, %v", created, err)
	}
	changed := *adjustment
	changed.AmountCents++
	if _, err := store.SaveReceiptAdjustment(ctx, &changed); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("changed adjustment replay = %v", err)
	}
	overRefund := &ReceiptAdjustment{
		SourceReference: "stripe:refund-over-" + suffix, ReceiptSourceReference: receipt.SourceReference,
		PersonID: event.PersonID, ProviderReference: "re_over_" + suffix, AmountCents: event.AmountCents,
		Currency: "USD", Reason: "invalid cumulative amount", AdjustedAt: now.Add(2 * time.Hour),
	}
	if _, err := store.SaveReceiptAdjustment(ctx, overRefund); err == nil {
		t.Fatal("accepted adjustments exceeding original payment")
	}
	receipts, err := store.ReceiptsByPerson(ctx, event.PersonID)
	if err != nil || len(receipts) != 1 || receipts[0].ReceiptNumber == "" || len(receipts[0].Adjustments) != 1 ||
		receipts[0].RefundedCents() != 700 || receipts[0].NetPaidCents() != MonthlyMembershipCents-700 {
		t.Fatalf("receipts = %#v, %v", receipts, err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE insider_receipt_adjustments SET reason='rewritten' WHERE id=$1::uuid`, adjustment.ID); err == nil {
		t.Fatal("receipt adjustment was mutable")
	}
	if _, err := store.pool.Exec(ctx, `DELETE FROM insider_receipt_adjustments WHERE id=$1::uuid`, adjustment.ID); err == nil {
		t.Fatal("receipt adjustment was deletable")
	}
	job := &TransactionalEmailJob{Message: testTransactionalMessage("postgres-receipt:" + suffix)}
	if created, err := store.EnqueueTransactionalEmail(ctx, job); err != nil || !created {
		t.Fatalf("enqueue transactional email = %v, %v", created, err)
	}
	replay := &TransactionalEmailJob{Message: testTransactionalMessage("postgres-receipt:" + suffix)}
	if created, err := store.EnqueueTransactionalEmail(ctx, replay); err != nil || created || replay.ID != job.ID {
		t.Fatalf("transactional email replay = %#v, %v, %v", replay, created, err)
	}
	claimAt := time.Now().UTC().Add(time.Minute)
	claimed, err := store.ClaimTransactionalEmails(ctx, "postgres-worker", claimAt, time.Minute, 10)
	if err != nil || len(claimed) != 1 || claimed[0].ID != job.ID {
		t.Fatalf("claim transactional email = %#v, %v", claimed, err)
	}
	acceptedAt := claimAt.Add(time.Second)
	claimed[0].State, claimed[0].AcceptedAt = transactionalEmailSent, &acceptedAt
	if err := store.UpdateTransactionalEmail(ctx, claimed[0]); err != nil {
		t.Fatalf("complete transactional email: %v", err)
	}
	if again, err := store.ClaimTransactionalEmails(ctx, "postgres-worker-two", claimAt.Add(time.Hour), time.Minute, 10); err != nil || len(again) != 0 {
		t.Fatalf("sent transactional email was claimable: %#v, %v", again, err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE insider_transactional_email_outbox SET subject='rewritten' WHERE id=$1::uuid`, job.ID); err == nil {
		t.Fatal("transactional email content was mutable")
	}
	if _, err := store.pool.Exec(ctx, `DELETE FROM insider_transactional_email_outbox WHERE id=$1::uuid`, job.ID); err == nil {
		t.Fatal("sent transactional email was deletable")
	}
}

func TestPostgresPolicyAccessGrantIntegration(t *testing.T) {
	databaseURL := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	endsAt := now.Add(30 * 24 * time.Hour)
	grant := &AccessGrant{
		PersonID: "policy-person-" + randomID(), Benefit: BenefitMembership,
		SourceKind: AccessSourceLegacyImport, SourceReference: "substack-row-" + randomID(), PolicyKey: AccessPolicySubstackImport,
		StartsAt: now, EndsAt: &endsAt, CreatedBy: "integration-editor", Reason: "Imported paid-through date from the reviewed Substack export.",
	}
	if created, err := store.CreatePolicyAccessGrant(ctx, grant); err != nil || !created {
		t.Fatalf("create policy grant = %v, %v", created, err)
	}
	replay := cloneAccessGrant(grant)
	replay.ID, replay.CreatedAt = "", time.Time{}
	if created, err := store.CreatePolicyAccessGrant(ctx, replay); err != nil || created || replay.ID != grant.ID {
		t.Fatalf("replay policy grant = %#v, %v, %v", replay, created, err)
	}
	conflict := cloneAccessGrant(replay)
	conflict.ID, conflict.CreatedAt, conflict.PersonID = "", time.Time{}, "different-person"
	if _, err := store.CreatePolicyAccessGrant(ctx, conflict); !errors.Is(err, ErrAccessGrantConflict) {
		t.Fatalf("conflicting policy grant = %v", err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE insider_access_grants SET reason='rewritten history' WHERE id=$1::uuid`, grant.ID); err == nil {
		t.Fatal("database allowed an access grant audit record to be rewritten")
	}
	if changed, err := store.RevokePolicyAccessGrant(ctx, grant.ID, "integration-editor-2", "Imported term was canceled at the source.", now.Add(time.Hour)); err != nil || !changed {
		t.Fatalf("revoke policy grant = %v, %v", changed, err)
	}
	if active, err := store.HasMembershipAccess(ctx, grant.PersonID, now.Add(2*time.Hour)); err != nil || active {
		t.Fatalf("revoked policy access = %v, %v", active, err)
	}
}

func TestPostgresStandaloneArticlePurchaseIntegration(t *testing.T) {
	databaseURL := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	publication := testPublication()
	publication.ID = ""
	publication.Slug = "standalone-purchase-" + strings.ToLower(randomID())
	publication.Access = AccessMembers
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	defer store.pool.Exec(ctx, "DELETE FROM insider_publications WHERE id=$1::uuid", publication.ID)

	now := time.Now().UTC().Truncate(time.Microsecond)
	settlement := ArticlePurchaseCommerceEvent{
		EventID: "integration-article-" + randomID(), Kind: OpenAccessSettled, ProductCode: openAccessArticleProduct,
		PublicationID: publication.ID, SourceReference: "integration-purchase-" + randomID(), PersonID: "integration-reader-" + randomID(),
		AmountCents: DefaultArticleUnlockCents, OccurredAt: now,
	}
	if err := store.ApplyArticlePurchaseEvent(ctx, settlement); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyArticlePurchaseEvent(ctx, settlement); err != nil {
		t.Fatalf("article purchase replay: %v", err)
	}
	if allowed, err := store.HasPaidAccess(ctx, settlement.PersonID, publication.ID, now.Add(time.Minute)); err != nil || !allowed {
		t.Fatalf("article access = %v, %v", allowed, err)
	}
	reversal := settlement
	reversal.EventID = "integration-article-reversal-" + randomID()
	reversal.Kind = OpenAccessReversed
	reversal.ReversesEventID = settlement.EventID
	reversal.OccurredAt = now.Add(time.Hour)
	reversal.AccessAction = "retain"
	if err := store.ApplyArticlePurchaseEvent(ctx, reversal); err != nil {
		t.Fatal(err)
	}
	if err := store.ApplyArticlePurchaseEvent(ctx, reversal); err != nil {
		t.Fatal("retain replay", err)
	}
	if allowed, err := store.HasPaidAccess(ctx, settlement.PersonID, publication.ID, now.Add(2*time.Hour)); err != nil || !allowed {
		t.Fatal("retain refund revoked article", allowed, err)
	}
	reversal.AccessAction = "revoke"
	if err := store.ApplyArticlePurchaseEvent(ctx, reversal); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatal("article access decision rewritten", err)
	}
	reversal.EventID += "-second"
	if err := store.ApplyArticlePurchaseEvent(ctx, reversal); err != nil {
		t.Fatal(err)
	}
	if allowed, err := store.HasPaidAccess(ctx, settlement.PersonID, publication.ID, now.Add(2*time.Hour)); err != nil || allowed {
		t.Fatalf("reversed article access = %v, %v", allowed, err)
	}
}

func TestPostgresOpenAccessAndEarningsIntegration(t *testing.T) {
	databaseURL := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	publication := testPublication()
	publication.ID = ""
	publication.Slug = "open-access-integration-" + randomID()
	publication.Access = AccessMembers
	publication.PublicAt = nil
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	campaign, err := NewOpenAccessCampaign(publication.ID, DefaultArticleUnlockCents, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ConfigureOpenAccessCampaign(ctx, publication.ID, campaign); err != nil {
		t.Fatalf("configure campaign: %#v, %v", campaign, err)
	}

	articleEvent := OpenAccessContributionEvent{
		EventID: "article-" + randomID(), PublicationID: publication.ID,
		Kind: OpenAccessSettled, Source: OpenAccessArticleUnlock,
		SourceReference: "order-item-" + randomID(), PersonID: "postgres-reader",
		AmountCents: DefaultArticleUnlockCents, OccurredAt: time.Now().UTC(),
	}
	current, unlocked, err := store.ApplyOpenAccessEvent(ctx, articleEvent)
	if err != nil || unlocked || current.FundedCents != DefaultArticleUnlockCents {
		t.Fatalf("article settlement: %#v, unlocked %v, %v", current, unlocked, err)
	}
	allowed, err := store.HasPaidAccess(ctx, articleEvent.PersonID, publication.ID, time.Now().UTC())
	if err != nil || !allowed {
		t.Fatalf("article grant = %v, %v", allowed, err)
	}

	_, _, err = store.ApplyOpenAccessEvent(ctx, OpenAccessContributionEvent{
		EventID: "reversal-" + randomID(), PublicationID: publication.ID,
		Kind: OpenAccessReversed, Source: articleEvent.Source,
		SourceReference: articleEvent.SourceReference, PersonID: articleEvent.PersonID,
		AmountCents: articleEvent.AmountCents, ReversesEventID: articleEvent.EventID,
		OccurredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	allowed, err = store.HasPaidAccess(ctx, articleEvent.PersonID, publication.ID, time.Now().UTC())
	if err != nil || allowed {
		t.Fatalf("reversed article grant = %v, %v", allowed, err)
	}

	credit := &PublicAccessCredit{PersonID: "public-funder", PublicID: "public-funder", Name: "Public Funder", ProfileURL: "https://btcpp.dev/whois/public-funder"}
	current, unlocked, err = store.ApplyOpenAccessEvent(ctx, OpenAccessContributionEvent{
		EventID: "release-" + randomID(), PublicationID: publication.ID,
		Kind: OpenAccessSettled, Source: OpenAccessDirectFunding,
		SourceReference: "order-item-" + randomID(), PersonID: credit.PersonID,
		AmountCents: campaign.TargetCents, PublicCredit: credit, OccurredAt: time.Now().UTC(),
	})
	if err != nil || !unlocked || current.State != OpenAccessUnlocked {
		t.Fatalf("public release: %#v, unlocked %v, %v", current, unlocked, err)
	}
	opened, err := store.GetByID(ctx, publication.ID)
	if err != nil || opened.Access != AccessPublic || opened.AccessLabel(time.Now().UTC()) != "Open access · Funded by Public Funder" {
		t.Fatalf("opened publication: %#v, %v", opened, err)
	}

	preference := &AuthorEarningsPreference{
		PersonID: publication.Authors[0].PersonID, Destination: EarningsToCharity,
		CharityID: "opensats", AllocationBPS: 10_000,
	}
	if err := store.SaveAuthorEarningsPreference(ctx, preference); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.AuthorEarningsPreference(ctx, preference.PersonID)
	if err != nil || loaded.ID != preference.ID || loaded.CharityID != "opensats" {
		t.Fatalf("earnings preference: %#v, %v", loaded, err)
	}
}

func TestPostgresSubscriberConsentIntegration(t *testing.T) {
	databaseURL := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	store, err := OpenPostgres(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	email := "subscriber-" + strings.ToLower(randomID()) + "@example.com"
	subscriber, err := store.GetOrCreateSubscriber(ctx, email, randomUUID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = store.pool.Exec(ctx, `DELETE FROM insider_subscription_events WHERE subscriber_id=$1::uuid`, subscriber.ID)
		_, _ = store.pool.Exec(ctx, `DELETE FROM insider_subscribers WHERE id=$1::uuid`, subscriber.ID)
	}()
	if len(subscriber.Preferences) != len(NewsletterStreams()) || subscriber.Active(time.Now().UTC()) {
		t.Fatalf("initial subscriber = %#v", subscriber)
	}
	rawConfirmation, confirmation, err := NewSubscriberToken(subscriber.ID, SubscriberTokenConfirmation, SeriesDeepDives.NewsletterStream(), "integration-confirmation", time.Now().UTC(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSubscriberToken(ctx, confirmation); err != nil {
		t.Fatal(err)
	}
	digest, _ := subscriberTokenDigest(rawConfirmation)
	subscriber, err = store.ConfirmSubscription(ctx, digest, time.Now().UTC())
	if err != nil || !subscriber.Active(time.Now().UTC()) {
		t.Fatalf("confirmed subscriber = %#v, %v", subscriber, err)
	}
	if _, err := store.ConfirmSubscription(ctx, digest, time.Now().UTC()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reused confirmation = %v", err)
	}
	projections, err := store.ClaimSubscriberProjections(ctx, "integration-projection", time.Now().UTC(), time.Minute, 10)
	var subscriberProjection *SubscriberProjection
	for _, projection := range projections {
		if projection.SubscriberID == subscriber.ID {
			subscriberProjection = projection
			break
		}
	}
	if err != nil || subscriberProjection == nil || subscriberProjection.SubscriberTier != "free" || subscriberProjection.NewsletterStatus != "subscribed" || subscriberProjection.Version != 1 {
		t.Fatalf("initial subscriber projection = %#v, %v", projections, err)
	}
	subscriberProjection.State = "sent"
	if err := store.UpdateSubscriberProjection(ctx, subscriberProjection); err != nil {
		t.Fatal(err)
	}

	preferences := append([]SubscriptionPreference(nil), subscriber.Preferences...)
	for index := range preferences {
		if preferences[index].Stream == SeriesDeepDives.NewsletterStream() {
			preferences[index].DeliveryMode = DeliveryWeeklyDigest
		}
		if preferences[index].Stream == SeriesPodcasts.NewsletterStream() {
			preferences[index].Status = SubscriptionSubscribed
			preferences[index].DeliveryMode = DeliveryAsPublished
		}
	}
	if err := store.SaveSubscriberPreferences(ctx, subscriber.ID, preferences, nil, "integration-preferences", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	digestAudience, err := store.EligibleSubscribers(ctx, []string{SeriesDeepDives.NewsletterStream()}, DeliveryWeeklyDigest, time.Now().UTC())
	if err != nil || len(digestAudience) != 1 || digestAudience[0].ID != subscriber.ID {
		t.Fatalf("digest audience = %#v, %v", digestAudience, err)
	}
	immediateAudience, err := store.EligibleSubscribers(ctx, []string{SeriesDeepDives.NewsletterStream(), SeriesPodcasts.NewsletterStream()}, DeliveryAsPublished, time.Now().UTC())
	if err != nil || len(immediateAudience) != 1 || immediateAudience[0].ID != subscriber.ID {
		t.Fatalf("deduplicated immediate audience = %#v, %v", immediateAudience, err)
	}

	publication := testPublication()
	publication.ID = ""
	publication.Slug = "audience-integration-" + strings.ToLower(randomID())
	publication.Kind, publication.Media = KindArticle, nil
	publication.Status, publication.PublishedAt = StatusDraft, nil
	publication.Destinations = []Destination{DestinationWeb, DestinationEmail}
	publication.EmailStreams = []string{SeriesPodcasts.NewsletterStream()}
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	defer store.pool.Exec(ctx, `DELETE FROM insider_publications WHERE id=$1::uuid`, publication.ID)
	if err := store.PublishNow(ctx, publication); err != nil {
		t.Fatal(err)
	}
	deliveries, err := store.Deliveries(ctx, publication.ID)
	if err != nil {
		t.Fatal(err)
	}
	var emailDelivery *Delivery
	for _, delivery := range deliveries {
		if delivery.Destination == DestinationEmail {
			emailDelivery = delivery
		}
	}
	if emailDelivery == nil {
		t.Fatal("email delivery was not planned")
	}
	frozen, err := store.FreezeCampaignAudience(ctx, &CampaignAudience{
		DeliveryID: emailDelivery.ID, PublicationID: publication.ID, IdempotencyKey: emailDelivery.IdempotencyKey,
		Streams: publication.EmailStreams, DeliveryMode: DeliveryAsPublished,
		Recipients: []CampaignRecipient{{SubscriberID: subscriber.ID, Email: subscriber.Email}}, FrozenAt: time.Now().UTC(),
	})
	if err != nil || len(frozen.Recipients) != 1 {
		t.Fatalf("freeze campaign audience = %#v, %v", frozen, err)
	}
	loadedAudience, err := store.CampaignAudience(ctx, emailDelivery.ID)
	if err != nil || loadedAudience.IdempotencyKey != emailDelivery.IdempotencyKey || len(loadedAudience.Recipients) != 1 {
		t.Fatalf("load campaign audience = %#v, %v", loadedAudience, err)
	}
}
