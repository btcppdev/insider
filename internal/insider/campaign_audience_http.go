package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type audienceResolutionRequest struct {
	SchemaVersion  int                 `json:"schema_version"`
	PublicationID  string              `json:"publication_id"`
	IdempotencyKey string              `json:"idempotency_key"`
	Candidates     []CampaignRecipient `json:"candidates"`
}

type audienceResolutionResponse struct {
	Recipients []CampaignRecipient `json:"recipients"`
}

func (server *Server) freezeCampaignAudience(ctx context.Context, publication *Publication, delivery *Delivery) (*CampaignAudience, error) {
	if existing, err := server.store.CampaignAudience(ctx, delivery.ID); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	eligible, err := server.store.EligibleSubscribers(ctx, publication.EmailStreams, DeliveryAsPublished, delivery.AvailableAt)
	if err != nil {
		return nil, fmt.Errorf("resolve local Insider consent: %w", err)
	}
	candidates := make([]CampaignRecipient, 0, len(eligible))
	for _, subscriber := range eligible {
		candidates = append(candidates, CampaignRecipient{
			SubscriberID: subscriber.ID, Email: subscriber.Email, SharedContactID: subscriber.SharedContactID,
		})
	}
	resolved, err := server.resolveSharedSuppressions(ctx, publication.ID, delivery.IdempotencyKey, candidates)
	if err != nil {
		return nil, err
	}
	audience := &CampaignAudience{
		DeliveryID: delivery.ID, PublicationID: publication.ID, IdempotencyKey: delivery.IdempotencyKey,
		Streams: append([]string(nil), publication.EmailStreams...), DeliveryMode: DeliveryAsPublished,
		Recipients: resolved, Suppressed: len(candidates) - len(resolved), FrozenAt: time.Now().UTC(),
	}
	return server.store.FreezeCampaignAudience(ctx, audience)
}

func (server *Server) resolveSharedSuppressions(ctx context.Context, publicationID, idempotencyKey string, candidates []CampaignRecipient) ([]CampaignRecipient, error) {
	endpoint := strings.TrimSpace(server.config.AudienceEndpoint)
	if endpoint == "" {
		if server.config.DemoMode {
			return append([]CampaignRecipient(nil), candidates...), nil
		}
		return nil, fmt.Errorf("%w: shared suppression resolver", ErrDestinationNotConfigured)
	}
	payload, err := json.Marshal(audienceResolutionRequest{
		SchemaVersion: 1, PublicationID: publicationID, IdempotencyKey: idempotencyKey, Candidates: candidates,
	})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey+":audience")
	if token := strings.TrimSpace(server.config.AudienceToken); token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := server.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("resolve shared email suppressions: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("shared suppression resolver returned %s", response.Status)
	}
	var resolved audienceResolutionResponse
	decoder := json.NewDecoder(io.LimitReader(response.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&resolved); err != nil {
		return nil, fmt.Errorf("decode shared suppression result: %w", err)
	}
	byID := make(map[string]CampaignRecipient, len(candidates))
	for _, candidate := range candidates {
		byID[candidate.SubscriberID] = candidate
	}
	seen := make(map[string]bool, len(resolved.Recipients))
	for index := range resolved.Recipients {
		recipient := &resolved.Recipients[index]
		candidate, ok := byID[strings.TrimSpace(recipient.SubscriberID)]
		if !ok || seen[candidate.SubscriberID] || normalizeEmail(recipient.Email) != normalizeEmail(candidate.Email) {
			return nil, errors.New("shared suppression result expanded or changed the Insider audience")
		}
		seen[candidate.SubscriberID] = true
		recipient.SubscriberID = candidate.SubscriberID
		recipient.Email = candidate.Email
		recipient.SharedContactID = strings.TrimSpace(recipient.SharedContactID)
	}
	return resolved.Recipients, nil
}
