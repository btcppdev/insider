package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

func (server *Server) freezeCampaignAudience(ctx context.Context, publication *Publication, delivery *Delivery) (*CampaignAudience, error) {
	if existing, err := server.store.CampaignAudience(ctx, delivery.ID); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	mode := DeliveryAsPublished
	if publication.Kind == KindDigest {
		mode = DeliveryWeeklyDigest
	}
	eligible, err := server.store.EligibleSubscribers(ctx, publication.EmailStreams, mode, time.Now().UTC())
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
		Streams: append([]string(nil), publication.EmailStreams...), DeliveryMode: mode,
		Recipients: resolved, Suppressed: len(candidates) - len(resolved), FrozenAt: time.Now().UTC(),
	}
	return server.store.FreezeCampaignAudience(ctx, audience)
}

func (server *Server) resolveSharedSuppressions(ctx context.Context, publicationID, idempotencyKey string, candidates []CampaignRecipient) ([]CampaignRecipient, error) {
	mailer := server.publisher.Mailer
	if mailer == nil || mailer.Validate() != nil {
		if server.config.DemoMode {
			return append([]CampaignRecipient(nil), candidates...), nil
		}
		return nil, fmt.Errorf("%w: mailer recipient suppression", ErrDestinationNotConfigured)
	}
	resolved := make([]CampaignRecipient, 0, len(candidates))
	for _, candidate := range candidates {
		body, _ := json.Marshal(struct {
			Domain    string `json:"domain"`
			Recipient string `json:"recipient"`
		}{mailer.Domain, candidate.Email})
		raw, err := mailer.request(ctx, http.MethodPost, "/recipient-status", body)
		if err != nil {
			return nil, err
		}
		var status struct {
			Blocked *bool  `json:"blocked"`
			Reason  string `json:"reason"`
		}
		if json.Unmarshal(raw, &status) != nil || status.Blocked == nil {
			return nil, errors.New("missing mailer recipient status")
		}
		if (*status.Blocked && status.Reason != "hard_bounce" && status.Reason != "complaint") || (!*status.Blocked && status.Reason != "") {
			return nil, errors.New("invalid mailer recipient status")
		}
		if !*status.Blocked {
			resolved = append(resolved, candidate)
		}
	}
	return resolved, nil
}
