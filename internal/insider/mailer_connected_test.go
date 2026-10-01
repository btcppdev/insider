package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The fixture runs the actual mailer API and SQLite queue, never a provider.
func TestConnectedMailerCampaignRetryAndUnsubscribe(t *testing.T) {
	testConnectedMailerCancellation(t, false)
}

func TestConnectedMailerCampaignClosure(t *testing.T) {
	testConnectedMailerCancellation(t, true)
}

func testConnectedMailerCancellation(t *testing.T, closed bool) {
	binary := os.Getenv("INSIDER_MAILER_FIXTURE_BINARY")
	if binary == "" {
		t.Skip("INSIDER_MAILER_FIXTURE_BINARY required")
	}
	ctx := context.Background()
	directory := t.TempDir()
	sqlite := filepath.Join(directory, "mailer.db")
	secret := "local-insider-queue-fixture"
	start := func(name string) (string, func()) {
		ready := filepath.Join(directory, name)
		cmd := exec.Command(binary, "-db", sqlite, "-ready-file", ready)
		cmd.Env = append(os.Environ(), "FIXTURE_MAILER_SECRET="+secret)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		stopped := false
		stop := func() {
			if stopped {
				return
			}
			stopped = true
			cmd.Process.Signal(os.Interrupt)
			select {
			case err := <-done:
				if err != nil {
					t.Error("mailer fixture exit", err)
				}
			case <-time.After(5 * time.Second):
				cmd.Process.Kill()
				<-done
				t.Error("mailer fixture shutdown timed out")
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if body, err := os.ReadFile(ready); err == nil {
				return string(body), stop
			}
			select {
			case err := <-done:
				stopped = true
				t.Fatal("mailer fixture exited before ready", err)
			default:
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("mailer fixture never became ready")
		return "", stop
	}

	address, stop := start("first-ready")
	var upstream atomic.Value
	upstream.Store(address)
	var submits, suppressions, erasures atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request, err := http.NewRequestWithContext(r.Context(), r.Method, upstream.Load().(string)+r.URL.Path, r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		request.Header = r.Header.Clone()
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			w.WriteHeader(503)
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		if (r.URL.Path == "/job" && submits.Add(1) == 1) || (r.URL.Path == "/suppression" && suppressions.Add(1) == 1) || (r.URL.Path == "/erasure" && erasures.Add(1) == 1) {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(response.StatusCode)
		_, _ = w.Write(body)
	}))
	defer proxy.Close()
	store := NewMemoryStore()
	subscriber := activateSubscriberForStream(t, store, "reader@example.com", SeriesDeepDives.NewsletterStream())
	publication := testPublication()
	publication.Destinations = []Destination{DestinationWeb, DestinationEmail}
	publication.EmailStreams = []string{SeriesDeepDives.NewsletterStream()}
	if err := store.PublishNow(ctx, publication); err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BaseURL: "https://insider.example.com", TrackingSecret: []byte("local-signing-secret"), MailerEndpoint: proxy.URL, MailerSecret: secret, MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com"}, store, log.New(io.Discard, "", 0))
	claims, err := store.ClaimDeliveries(ctx, "fixture-worker", time.Now().UTC().Add(time.Second), time.Minute, 10)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claims %v %v", claims, err)
	}
	server.processDelivery(ctx, claims[0])
	deliveries, _ := store.Deliveries(ctx, publication.ID)
	var email *Delivery
	for _, candidate := range deliveries {
		if candidate.Destination == DestinationEmail {
			email = candidate
		}
	}
	if email == nil || email.Status != DeliveryFailed {
		t.Fatalf("ambiguous acceptance was completed: %#v", email)
	}
	claims, err = store.ClaimDeliveries(ctx, "retry-worker", time.Now().UTC().Add(time.Hour), time.Minute, 10)
	if err != nil || len(claims) != 1 {
		t.Fatalf("retry claims %v %v", claims, err)
	}
	server.processDelivery(ctx, claims[0])
	deliveries, _ = store.Deliveries(ctx, publication.ID)
	for _, candidate := range deliveries {
		if candidate.Destination == DestinationEmail {
			email = candidate
		}
	}
	if email.Status != DeliveryAccepted || submits.Load() != 2 {
		t.Fatalf("retry status %s attempts %d", email.Status, submits.Load())
	}
	var manifest campaignRequest
	if err = json.Unmarshal(email.Payload, &manifest); err != nil || len(manifest.Jobs) != 1 {
		t.Fatal("missing frozen job", err)
	}
	key := campaignJobKey(email.ID, subscriber.ID)
	checkState := func(want string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"job_keys": []string{key}})
		raw, err := server.publisher.Mailer.request(ctx, http.MethodPost, "/job-status", body)
		if err != nil {
			t.Fatal(err)
		}
		var status struct {
			Jobs []struct {
				Key   string `json:"job_key"`
				State string `json:"queue_state"`
			} `json:"jobs"`
		}
		if err = json.Unmarshal(raw, &status); err != nil || len(status.Jobs) != 1 || status.Jobs[0].State != want {
			t.Fatalf("queue status %s err %v", raw, err)
		}
	}
	checkState("unsent")
	stats, err := server.publisher.FetchCampaignStats(ctx, email)
	if err != nil || stats.RecipientCount != 1 || stats.ScheduledCount != 1 || stats.SentCount != 0 || stats.DeliveredCount != 0 {
		t.Fatalf("queued campaign stats %#v %v", stats, err)
	}
	if closed {
		cutoff := time.Now().UTC().Truncate(time.Second)
		if err := store.SaveServiceClosure(ctx, ServiceClosure{Service: "insider", AsOf: cutoff, ClosesAt: &cutoff}, cutoff); err != nil {
			t.Fatal(err)
		}
		// The consent remains active: service closure itself must cancel delivery.
		if allowed, err := store.MailerJobAllowed(ctx, key); err != nil || allowed {
			t.Fatal("closure allowed campaign", allowed, err)
		}
	} else {
		unsubscribe, err := url.Parse(manifest.Jobs[0].UnsubscribeURL)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, unsubscribe.RequestURI(), strings.NewReader("List-Unsubscribe=One-Click"))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, request)
		if response.Code != 200 {
			t.Fatalf("unsubscribe %d %s", response.Code, response.Body.String())
		}
	}
	server.processMailerSuppressions(ctx, 100)
	pending, err := store.PendingMailerSuppressions(ctx, time.Now().Add(time.Hour), 100)
	if err != nil || len(pending) != 1 {
		t.Fatalf("lost ambiguous suppression %v %v", pending, err)
	}
	stop()
	address, stop = start("second-ready")
	upstream.Store(address)
	defer stop()
	store.mu.Lock()
	store.mailerSuppressions[key].AvailableAt = time.Now().Add(-time.Second)
	store.mu.Unlock()
	server.processMailerSuppressions(ctx, 100)
	pending, err = store.PendingMailerSuppressions(ctx, time.Now().Add(time.Hour), 100)
	if err != nil || len(pending) != 0 {
		t.Fatalf("suppression retry not acknowledged %v %v", pending, err)
	}
	checkState("cancelled")
	stats, err = server.publisher.FetchCampaignStats(ctx, email)
	if err != nil || stats.ScheduledCount != 0 || stats.DeliveredCount != 0 {
		t.Fatalf("canceled campaign stats %#v %v", stats, err)
	}
	// A stale worker replays the original message after unsubscribe and restart.
	if _, err = server.publisher.Mailer.sendJob(ctx, manifest.Jobs[0]); err != nil {
		t.Fatal(err)
	}
	checkState("cancelled")
	inspect := exec.Command(binary, "-db", sqlite, "-inspect")
	raw, err := inspect.Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	raw = []byte(lines[len(lines)-1])
	var counts struct {
		Content int `json:"jobs_with_content"`
		Erased  int `json:"erased"`
		Jobs    int `json:"jobs"`
	}
	if err = json.Unmarshal(raw, &counts); err != nil || counts.Jobs != 1 {
		t.Fatalf("retry created duplicate queue rows: %s %v", raw, err)
	}
	if closed {
		return
	}
	// Link this subscriber to an account, then delete it after unsubscribe.
	confirmation := testTransactionalMessage("connected-confirmation:" + subscriber.ID)
	confirmation.Kind = "insider.subscription_confirmation"
	confirmation.SubscriberID = subscriber.ID
	confirmation.Recipient.Email = subscriber.Email
	if err := server.enqueueTransactionalEmail(ctx, confirmation); err != nil {
		t.Fatal(err)
	}
	server.processTransactionalEmails(ctx, 100)
	person := randomUUID()
	if _, err := store.GetOrCreateSubscriber(ctx, subscriber.Email, person); err != nil {
		t.Fatal(err)
	}
	receipt := testTransactionalMessage("connected-receipt:" + person)
	receipt.PersonID = person
	receipt.Recipient.Email = normalizeEmail(receipt.Recipient.Email)
	if err := server.enqueueTransactionalEmail(ctx, receipt); err != nil {
		t.Fatal(err)
	}
	server.processTransactionalEmails(ctx, 100)
	if err := store.BeginAccountDeletion(ctx, person, "account-deleted:"+person, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	server.processMailerErasures(ctx, 100)
	erasePending, err := store.PendingMailerErasures(ctx, time.Now().Add(time.Hour), 100)
	if err != nil || len(erasePending) != 1 {
		t.Fatalf("ambiguous erasure was lost: %#v %v", erasePending, err)
	}
	if complete, err := store.CompleteAccountDeletion(ctx, person, "account-deleted:"+person, time.Now().UTC()); err != nil || complete {
		t.Fatalf("ambiguous remote erasure completed deletion: %v %v", complete, err)
	}
	stop()
	address, stop = start("third-ready")
	upstream.Store(address)
	defer stop()
	store.mu.Lock()
	for _, job := range store.mailerErasures {
		job.AvailableAt = time.Now().Add(-time.Second)
	}
	store.mu.Unlock()
	server.processMailerErasures(ctx, 100)
	erasePending, err = store.PendingMailerErasures(ctx, time.Now().Add(time.Hour), 100)
	if err != nil || len(erasePending) != 0 {
		t.Fatalf("erasure retry not acknowledged: %#v %v", erasePending, err)
	}
	if complete, err := store.CompleteAccountDeletion(ctx, person, "account-deleted:"+person, time.Now().UTC()); err != nil || !complete {
		t.Fatalf("verified remote erasure did not complete deletion: %v %v", complete, err)
	}
	if _, err = server.publisher.Mailer.sendJob(ctx, manifest.Jobs[0]); err != nil {
		t.Fatal(err)
	}
	if _, err = server.publisher.Mailer.Send(ctx, directMailerMessage{ID: receipt.IdempotencyKey, To: receipt.Recipient.Email, Subject: receipt.Subject, Text: receipt.Text, HTML: receipt.HTML}); err != nil {
		t.Fatal(err)
	}
	if _, err = server.publisher.Mailer.Send(ctx, directMailerMessage{ID: confirmation.IdempotencyKey, To: confirmation.Recipient.Email, Subject: confirmation.Subject, Text: confirmation.Text, HTML: confirmation.HTML}); err != nil {
		t.Fatal(err)
	}
	raw, err = exec.Command(binary, "-db", sqlite, "-inspect").Output()
	if err != nil {
		t.Fatal(err)
	}
	lines = strings.Split(strings.TrimSpace(string(raw)), "\n")
	raw = []byte(lines[len(lines)-1])
	if err = json.Unmarshal(raw, &counts); err != nil || counts.Jobs != 3 || counts.Content != 0 || counts.Erased != 3 {
		t.Fatalf("deleted message content remained or replay restored it: %s %v", raw, err)
	}

}
