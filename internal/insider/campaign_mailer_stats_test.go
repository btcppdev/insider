package insider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCampaignMailerStatsBatchAndDistinguishDelivery(t *testing.T) {
	calls := 0
	queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/job-status" {
			t.Error("wrong status route")
		}
		var request struct {
			Keys []string `json:"job_keys"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if len(request.Keys) > 100 || len(request.Keys) == 0 {
			t.Error("invalid batch")
		}
		jobs := []map[string]any{}
		for _, key := range request.Keys {
			job := map[string]any{"job_key": key, "queue_state": "sent", "accepted_at": 1, "provider_domain": "example.test", "provider_message_id": key + "@example.test"}
			if key != "job-100" {
				job["delivered_at"] = 2
			}
			jobs = append(jobs, job)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "code": 200, "jobs": jobs})
	}))
	defer queue.Close()
	manifest := campaignRequest{PublicationID: "publication", IdempotencyKey: "key"}
	for i := 0; i < 101; i++ {
		manifest.Jobs = append(manifest.Jobs, directMailerJob{JobKey: fmt.Sprintf("job-%d", i)})
		manifest.Recipients = append(manifest.Recipients, campaignRecipientRequest{})
	}
	payload, _ := json.Marshal(manifest)
	publisher := Publisher{Mailer: testCampaignMailer(queue.URL)}
	stats, err := publisher.FetchCampaignStats(context.Background(), &Delivery{PublicationID: "publication", IdempotencyKey: "key", Payload: payload})
	if err != nil || calls != 2 || stats.RecipientCount != 101 || stats.SentCount != 101 || stats.DeliveredCount != 100 || stats.Status == "delivered" {
		t.Fatalf("stats=%#v calls=%d err=%v", stats, calls, err)
	}
}

func TestCampaignMailerStatsRejectMissingOrDuplicateResults(t *testing.T) {
	for _, jobs := range []string{`[]`, `[{"job_key":"other","queue_state":"sent"}]`, `[{"job_key":"one"},{"job_key":"one"}]`} {
		t.Run(jobs, func(t *testing.T) {
			queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = fmt.Fprintf(w, `{"success":true,"code":200,"jobs":%s}`, jobs)
			}))
			defer queue.Close()
			payload, _ := json.Marshal(campaignRequest{PublicationID: "p", IdempotencyKey: "key", Jobs: []directMailerJob{{JobKey: "one"}}, Recipients: []campaignRecipientRequest{{}}})
			publisher := Publisher{Mailer: testCampaignMailer(queue.URL)}
			if _, err := publisher.FetchCampaignStats(context.Background(), &Delivery{PublicationID: "p", IdempotencyKey: "key", Payload: payload}); err == nil {
				t.Fatal("ambiguous status accepted")
			}
		})
	}
}
