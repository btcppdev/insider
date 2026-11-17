package insider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestConnectedMailerCampaignResultsPostgres(t *testing.T) {
	binary := os.Getenv("INSIDER_MAILER_FIXTURE_BINARY")
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if binary == "" || database == "" {
		t.Skip("INSIDER_MAILER_FIXTURE_BINARY and INSIDER_TEST_DATABASE_URL required")
	}
	ctx := context.Background()
	store, err := openTestPostgres(t, ctx, database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	sqlite := filepath.Join(directory, "mailer.db")
	secret := "local-results-queue-secret"
	signing := "local-results-webhook-signing"
	start := func(name string) (string, func()) {
		ready := filepath.Join(directory, name)
		cmd := exec.Command(binary, "-db", sqlite, "-ready-file", ready)
		cmd.Env = append(os.Environ(), "FIXTURE_MAILER_SECRET="+secret, "FIXTURE_MAILGUN_SIGNING_KEY="+signing, "FIXTURE_MAILGUN_DOMAINS=actual.example")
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
	config := ServerConfig{MailerEndpoint: address, MailerSecret: secret, MailerFrom: "insider@example.test", MailerDomain: "actual.example"}
	server := NewServer(config, store, log.New(io.Discard, "", 0))
	job := directMailerJob{JobKey: "insider:results-" + randomUUID(), To: "reader@example.test", From: "insider@example.test", Subject: "Fixture", Text: "Public article", HTML: "<p>Public article</p>", Domain: "actual.example", SendAt: time.Now().Unix()}
	if _, err = server.publisher.Mailer.sendJob(ctx, job); err != nil {
		t.Fatal(err)
	}
	publication := testPublication()
	publication.ID, publication.Slug = "", "report-"+randomID()
	if err := store.Save(ctx, publication); err != nil {
		t.Fatal(err)
	}
	manifest, _ := json.Marshal(campaignRequest{PublicationID: publication.ID, IdempotencyKey: "campaign", Jobs: []directMailerJob{job}, Recipients: []campaignRecipientRequest{{}}})
	delivery := &Delivery{ID: randomUUID(), PublicationID: publication.ID, Destination: DestinationEmail, Status: DeliveryAccepted, ExternalID: "campaign", IdempotencyKey: "campaign", Payload: manifest, AvailableAt: time.Now().UTC()}
	if err := store.ReplaceDeliveries(ctx, publication.ID, []*Delivery{delivery}); err != nil {
		t.Fatal(err)
	}
	simulate := func(phase string) string {
		t.Helper()
		output, err := exec.Command(binary, "-db", sqlite, "-provider-job", job.JobKey, "-provider-phase", phase, "-provider-domain", "actual.example", "-provider-message-id", "<fixture@actual.example>").Output()
		if err != nil {
			t.Fatal("simulate provider", phase, err)
		}
		lines := bytes.Split(bytes.TrimSpace(output), []byte("\n"))
		var ack struct {
			QueueID string `json:"queue_id"`
		}
		if err = json.Unmarshal(lines[len(lines)-1], &ack); err != nil || len(ack.QueueID) != 64 {
			t.Fatal("fixture provider ack", err)
		}
		return ack.QueueID
	}
	queueID := simulate("begin")
	webhook := func(kind, token, id string, want int) {
		t.Helper()
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		token = strings.Repeat(token, 50)
		mac := hmac.New(sha256.New, []byte(signing))
		mac.Write([]byte(stamp + token))
		body, err := json.Marshal(map[string]any{
			"signature":  map[string]string{"timestamp": stamp, "token": token, "signature": hex.EncodeToString(mac.Sum(nil))},
			"event-data": map[string]any{"id": kind + token, "event": kind, "recipient": job.To, "domain": map[string]string{"name": "actual.example"}, "user-variables": map[string]string{"mailer_queue_id": queueID}, "message": map[string]any{"headers": map[string]string{"message-id": id}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.Post(address+"/webhooks/mailgun", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		io.Copy(io.Discard, response.Body)
		if response.StatusCode != want {
			t.Fatalf("%s callback: %d, want %d", kind, response.StatusCode, want)
		}
	}
	poll := func(sent, delivered, complained int) {
		t.Helper()
		if _, err := store.pool.Exec(ctx, `UPDATE insider_deliveries SET report_after=now() WHERE id=$1`, delivery.ID); err != nil {
			t.Fatal(err)
		}
		server.processCampaignReports(ctx)
		stats, err := store.Stats(ctx, publication.ID)
		if err != nil || stats.Sent != sent || stats.Delivered != delivered || stats.Complained != complained {
			t.Fatal("campaign results", stats, err)
		}
		if claimed, err := store.DueCampaignReports(ctx, time.Now().UTC()); err != nil || len(claimed) != 0 {
			t.Fatal("campaign immediately claimed again by another poller", claimed, err)
		}
	}
	webhook("delivered", "d", "fixture@actual.example", 200)
	poll(0, 0, 0) // An early callback alone is not enough to confirm provider identity.
	stop()
	address, stop = start("restart-ready")
	config.MailerEndpoint = address
	server = NewServer(config, store, log.New(io.Discard, "", 0))
	results, err := server.publisher.Mailer.Results(ctx, []string{job.JobKey})
	if err != nil || len(results) != 1 || results[0].QueueState != "delivery_unknown" {
		t.Fatal("interrupted send was not quarantined", results, err)
	}
	simulate("accept")
	poll(1, 1, 0) // The callback survives restart and joins the confirmed identity.
	webhook("complained", "x", "wrong@actual.example", 406)
	poll(1, 1, 0)
	webhook("complained", "c", "fixture@actual.example", 200)
	webhook("complained", "c", "fixture@actual.example", 200) // Provider replay is harmless.
	poll(1, 1, 1)
	if _, err = server.publisher.Mailer.request(ctx, http.MethodPut, "/erasure", []byte(`{"scope":"job","key":"`+job.JobKey+`"}`)); err != nil {
		t.Fatal(err)
	}
	stop()
	address, stop = start("erased-restart-ready")
	config.MailerEndpoint = address
	server = NewServer(config, store, log.New(io.Discard, "", 0))
	poll(1, 1, 1)
	results, err = server.publisher.Mailer.Results(ctx, []string{job.JobKey})
	if err != nil || !results[0].Erased {
		t.Fatal("erasure lost after restart", results, err)
	}
	stop()
	t.Log("real mailer: early callback, restart quarantine, provider identity, duplicate complaint and erasure preserve campaign facts")
}
