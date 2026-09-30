package insider

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"mime"
	"net/http"
	"time"
)

// oneClickUnsubscribe uses only the signed capability and the RFC 8058 body;
// cookies, login sessions and GET requests cannot authorize this operation.
func (server *Server) oneClickUnsubscribe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	subscriberID, deliveryID, ok := parseSignedSubscriberLink(server.config.TrackingSecret, r.PathValue("token"), subscriberLinkUnsubscribe, time.Now().UTC())
	if !ok {
		http.Error(w, "Invalid or expired unsubscribe link.", http.StatusGone)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		http.Error(w, "Invalid unsubscribe request.", http.StatusBadRequest)
		return
	}
	switch mediaType {
	case "application/x-www-form-urlencoded":
		err = r.ParseForm()
	case "multipart/form-data":
		err = r.ParseMultipartForm(16 << 10)
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
	default:
		http.Error(w, "Unsupported request format.", http.StatusUnsupportedMediaType)
		return
	}
	if err != nil || len(r.PostForm["List-Unsubscribe"]) != 1 || r.PostForm.Get("List-Unsubscribe") != "One-Click" {
		http.Error(w, "Invalid unsubscribe request.", http.StatusBadRequest)
		return
	}
	if err = server.store.UnsubscribeCampaign(r.Context(), subscriberID, deliveryID, time.Now().UTC()); err != nil {
		if errors.Is(err, ErrNotFound) {
			http.Error(w, "Invalid unsubscribe link.", http.StatusGone)
			return
		}
		server.logger.Printf("one-click unsubscribe failed: %v", err)
		http.Error(w, "Unable to unsubscribe. Please retry.", http.StatusServiceUnavailable)
		return
	}
	select {
	case server.transactionalWake <- struct{}{}:
	default:
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("Unsubscribed from the newsletter streams associated with this email.\n"))
}

func (store *MemoryStore) UnsubscribeCampaign(_ context.Context, subscriberID, deliveryID string, now time.Time) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	audience := store.campaignAudiences[deliveryID]
	subscriber := store.subscribers[subscriberID]
	if audience == nil || subscriber == nil {
		return ErrNotFound
	}
	member := false
	for _, recipient := range audience.Recipients {
		if recipient.SubscriberID == subscriberID {
			member = true
		}
	}
	if !member {
		return ErrNotFound
	}
	for i, preference := range subscriber.Preferences {
		for _, stream := range audience.Streams {
			if preference.Stream != stream || preference.Status != SubscriptionSubscribed {
				continue
			}
			previous := preference.Status
			preference.Status = SubscriptionUnsubscribed
			preference.UnsubscribedAt = &now
			preference.UpdatedAt = now
			preference.Source = "one-click-unsubscribe"
			subscriber.Preferences[i] = preference
			store.subscriptionEvents = append(store.subscriptionEvents, SubscriptionEvent{ID: randomUUID(), SubscriberID: subscriberID, Stream: stream, PreviousStatus: previous, Status: preference.Status, DeliveryMode: preference.DeliveryMode, Source: preference.Source, OccurredAt: now})
		}
	}
	subscriber.UpdatedAt = now
	store.queueSubscriberSuppressionsLocked(subscriberID, now)
	return nil
}
func (store *PostgresStore) UnsubscribeCampaign(ctx context.Context, subscriberID, deliveryID string, now time.Time) error {
	tx, err := store.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, `SELECT id::text FROM insider_subscribers WHERE id=$1::uuid FOR UPDATE`, subscriberID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	var streams []string
	err = tx.QueryRow(ctx, `SELECT a.streams FROM insider_campaign_audiences a JOIN insider_campaign_audience_recipients r ON r.delivery_id=a.delivery_id WHERE a.delivery_id=$1::uuid AND r.subscriber_id=$2::uuid`, deliveryID, subscriberID).Scan(&streams)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH changed AS (
 UPDATE insider_subscription_preferences SET status='unsubscribed',unsubscribed_at=$3,updated_at=$3,source='one-click-unsubscribe'
 WHERE subscriber_id=$1::uuid AND stream=ANY($2::text[]) AND status='subscribed' RETURNING stream,delivery_mode
 ) INSERT INTO insider_subscription_events(subscriber_id,stream,previous_status,status,delivery_mode,source,occurred_at)
 SELECT $1::uuid,stream,'subscribed','unsubscribed',delivery_mode,'one-click-unsubscribe',$3 FROM changed`, subscriberID, streams, now)
	if err != nil {
		return err
	}
	if err = queueSubscriberSuppressionsTx(ctx, tx, subscriberID, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
