package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// Provider facts are independent: delivery can later be followed by a complaint.
// Unknown queue status must never be interpreted as a failed delivery.
type directMailerResult struct {
	JobKey            string `json:"job_key"`
	QueueState        string `json:"queue_state"`
	ProviderDomain    string `json:"provider_domain"`
	ProviderMessageID string `json:"provider_message_id"`
	AcceptedAt        int64  `json:"accepted_at"`
	DeliveredAt       int64  `json:"delivered_at"`
	FailedAt          int64  `json:"failed_at"`
	BouncedAt         int64  `json:"bounced_at"`
	ComplainedAt      int64  `json:"complained_at"`
	Erased            bool   `json:"erased"`
}

func (s DirectMailer) Results(ctx context.Context, keys []string) ([]directMailerResult, error) {
	invalid := errors.New("invalid direct mailer results")
	if len(keys) == 0 || len(keys) > 100 {
		return nil, invalid
	}
	requested := make(map[string]bool, len(keys))
	for _, key := range keys {
		if key == "" || len(key) > 512 || strings.TrimSpace(key) != key || strings.ContainsAny(key, "\r\n\x00") || requested[key] {
			return nil, invalid
		}
		requested[key] = true
	}
	payload, err := json.Marshal(struct {
		Keys []string `json:"job_keys"`
	}{keys})
	if err != nil {
		return nil, err
	}
	// A hundred full provider identities exceed the ordinary 4 KiB queue ACK.
	raw, err := s.request(ctx, http.MethodPost, "/job-status", payload)
	if err != nil {
		return nil, err
	}
	var response struct {
		Success bool                 `json:"success"`
		Code    int                  `json:"code"`
		Jobs    []directMailerResult `json:"jobs"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if decoder.Decode(&response) != nil || decoder.Decode(new(any)) != io.EOF || !response.Success || response.Code != 200 || len(response.Jobs) != len(keys) {
		return nil, invalid
	}
	latest := time.Now().Add(5 * time.Minute).Unix()
	for _, job := range response.Jobs {
		// Insider keys identify exactly one immutable message. Legacy mailer callers
		// may reuse keys; ambiguity must not inflate our campaign counters.
		if !requested[job.JobKey] {
			return nil, invalid
		}
		delete(requested, job.JobKey)
		if job.QueueState == "" || len(job.QueueState) > 64 || strings.ContainsAny(job.QueueState, "\r\n\x00") {
			return nil, invalid
		}
		for _, stamp := range []int64{job.AcceptedAt, job.DeliveredAt, job.FailedAt, job.BouncedAt, job.ComplainedAt} {
			if stamp < 0 || stamp > latest {
				return nil, invalid
			}
		}
		hasOutcome := job.DeliveredAt != 0 || job.FailedAt != 0 || job.BouncedAt != 0 || job.ComplainedAt != 0
		if job.AcceptedAt == 0 {
			if hasOutcome || job.ProviderDomain != "" || job.ProviderMessageID != "" {
				return nil, invalid
			}
		} else {
			if job.QueueState == "unknown" || job.ProviderDomain == "" || len(job.ProviderDomain) > 253 || strings.ContainsAny(job.ProviderDomain, " \t\r\n\x00") || strings.TrimSpace(job.ProviderMessageID) == "" || len(job.ProviderMessageID) > 512 || strings.ContainsAny(job.ProviderMessageID, "\r\n\x00") {
				return nil, invalid
			}
		}
	}
	return response.Jobs, nil
}
