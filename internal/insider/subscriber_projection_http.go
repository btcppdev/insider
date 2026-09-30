package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type subscriberProjectionRequest struct {
	PersonID         string    `json:"person_id"`
	SubscriberTier   string    `json:"subscriber_tier"`
	NewsletterStatus string    `json:"newsletter_status"`
	Version          int64     `json:"version"`
	AsOf             time.Time `json:"as_of"`
}

func (server *Server) processSubscriberProjections(ctx context.Context, maximum int) {
	if strings.TrimSpace(server.config.ProjectionEndpoint) == "" || strings.TrimSpace(server.config.ProjectionToken) == "" || maximum <= 0 {
		return
	}
	projections, err := server.store.ClaimSubscriberProjections(ctx, server.workerID, time.Now().UTC(), 2*time.Minute, maximum)
	if err != nil {
		server.logger.Printf("claim subscriber projections: %v", err)
		return
	}
	for _, projection := range projections {
		err := server.deliverSubscriberProjection(ctx, projection)
		if err == nil {
			projection.State, projection.LastError = "sent", ""
		} else {
			projection.State, projection.LastError = "pending", err.Error()
			projection.AvailableAt = time.Now().UTC().Add(deliveryRetryDelay(projection.Attempts))
		}
		if updateErr := server.store.UpdateSubscriberProjection(ctx, projection); updateErr != nil && !errors.Is(updateErr, ErrNotFound) {
			server.logger.Printf("update subscriber projection %s: %v", projection.SubscriberID, updateErr)
		}
	}
}

func (server *Server) deliverSubscriberProjection(ctx context.Context, projection *SubscriberProjection) error {
	deleted, err := server.store.AccountDeleted(ctx, projection.PersonID)
	if err != nil {
		return err
	}
	if deleted {
		return ErrAccountDeleted
	}
	payload, err := json.Marshal(subscriberProjectionRequest{
		PersonID: projection.PersonID, SubscriberTier: projection.SubscriberTier,
		NewsletterStatus: projection.NewsletterStatus, Version: projection.Version, AsOf: projection.AsOf,
	})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.config.ProjectionEndpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(server.config.ProjectionToken))
	response, err := server.httpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("subscriber projection endpoint returned %s", response.Status)
	}
	return nil
}
