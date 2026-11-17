package insider

import "errors"

func mergeCampaignResult(old directMailerResult, next *directMailerResult, key string) (directMailerResult, error) {
	if next == nil {
		return old, nil
	}
	if next.JobKey != key {
		return old, errors.New("campaign result key mismatch")
	}
	if old.AcceptedAt != 0 && next.AcceptedAt != 0 && (old.ProviderDomain != next.ProviderDomain || old.ProviderMessageID != next.ProviderMessageID) {
		return old, errors.New("campaign provider identity changed")
	}
	merged := *next
	if old.AcceptedAt != 0 {
		merged.ProviderDomain = old.ProviderDomain
		merged.ProviderMessageID = old.ProviderMessageID
		merged.AcceptedAt = old.AcceptedAt
	}
	if old.DeliveredAt != 0 {
		merged.DeliveredAt = old.DeliveredAt
	}
	if old.FailedAt != 0 {
		merged.FailedAt = old.FailedAt
	}
	if old.BouncedAt != 0 {
		merged.BouncedAt = old.BouncedAt
	}
	if old.ComplainedAt != 0 {
		merged.ComplainedAt = old.ComplainedAt
	}
	merged.Erased = old.Erased || merged.Erased
	if merged.QueueState == "unknown" && old.QueueState != "" {
		merged.QueueState = old.QueueState
	}
	return merged, nil
}
