package insider

import (
	"context"
	"encoding/json"
	"errors"
)

// FetchCampaignStats reads only jobs from this campaign's immutable manifest.
// Queue acceptance and provider acceptance are not inbox delivery.
func (publisher *Publisher) FetchCampaignStats(ctx context.Context, delivery *Delivery) (CampaignStats, error) {
	if publisher.Mailer == nil || publisher.Mailer.Validate() != nil {
		return CampaignStats{}, ErrDestinationNotConfigured
	}
	var manifest campaignRequest
	if delivery == nil || json.Unmarshal(delivery.Payload, &manifest) != nil || manifest.PublicationID != delivery.PublicationID || manifest.IdempotencyKey != delivery.IdempotencyKey || len(manifest.Jobs) != len(manifest.Recipients) {
		return CampaignStats{}, errors.New("invalid frozen campaign")
	}
	stats := CampaignStats{Status: "queued", RecipientCount: len(manifest.Jobs)}
	unknown := false
	seen := map[string]bool{}
	for start := 0; start < len(manifest.Jobs); start += 100 {
		end := start + 100
		if end > len(manifest.Jobs) {
			end = len(manifest.Jobs)
		}
		keys := make([]string, 0, end-start)
		expected := map[string]bool{}
		for _, job := range manifest.Jobs[start:end] {
			if seen[job.JobKey] {
				return CampaignStats{}, errors.New("duplicate campaign job")
			}
			keys = append(keys, job.JobKey)
			expected[job.JobKey] = true
			seen[job.JobKey] = true
		}
		jobs, err := publisher.Mailer.Results(ctx, keys)
		if err != nil {
			return CampaignStats{}, err
		}
		if publisher.MergeMailerResults != nil {
			jobs, err = publisher.MergeMailerResults(ctx, jobs)
			if err != nil {
				return CampaignStats{}, err
			}
		}
		for _, job := range jobs {
			if !expected[job.JobKey] {
				return CampaignStats{}, errors.New("unexpected or duplicate mailer job status")
			}
			delete(expected, job.JobKey)
			if job.AcceptedAt > 0 {
				stats.SentCount++
			}
			if job.DeliveredAt > 0 {
				stats.DeliveredCount++
			}
			if job.BouncedAt > 0 {
				stats.BouncedCount++
			}
			if job.ComplainedAt > 0 {
				stats.ComplainedCount++
			}
			switch job.QueueState {
			case "unsent", "inprog", "sending":
				stats.ScheduledCount++
			case "sent", "cancelled":
			case "failed":
				stats.LastError = "Some campaign messages failed."
			default:
				unknown = true
			}
			if job.FailedAt > 0 {
				stats.LastError = "Some campaign messages failed."
			}
		}
		if len(expected) > 0 {
			return CampaignStats{}, errors.New("missing mailer job status")
		}
	}
	if stats.DeliveredCount == stats.RecipientCount {
		stats.Status = "delivered"
	} else if unknown {
		stats.Status = "delivery_unknown"
	} else if stats.ScheduledCount == 0 {
		stats.Status = "processed"
	}
	return stats, nil
}
