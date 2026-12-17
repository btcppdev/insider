package insider

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func testTransactionalMessage(key string) transactionalEmailRequest {
	message := transactionalEmailRequest{
		SchemaVersion: 1, Kind: "insider.receipt", IdempotencyKey: key,
		Subject: "Your Insider receipt", Text: "Receipt text", HTML: "<p>Receipt HTML</p>",
	}
	message.Recipient.Email = "Reader@Example.COM"
	return message
}

func TestMemoryTransactionalEmailOutboxIsIdempotentAndLeased(t *testing.T) {
	store := NewMemoryStore()
	job := &TransactionalEmailJob{Message: testTransactionalMessage("receipt:one")}
	if created, err := store.EnqueueTransactionalEmail(context.Background(), job); err != nil || !created {
		t.Fatalf("enqueue = %v, %v", created, err)
	}
	if job.Message.Recipient.Email != "reader@example.com" || job.State != transactionalEmailPending {
		t.Fatalf("normalized job = %#v", job)
	}
	replay := &TransactionalEmailJob{Message: testTransactionalMessage("receipt:one")}
	if created, err := store.EnqueueTransactionalEmail(context.Background(), replay); err != nil || created || replay.ID != job.ID {
		t.Fatalf("exact replay = %#v, %v, %v", replay, created, err)
	}
	changed := &TransactionalEmailJob{Message: testTransactionalMessage("receipt:one")}
	changed.Message.Subject = "Changed receipt"
	if _, err := store.EnqueueTransactionalEmail(context.Background(), changed); !errors.Is(err, ErrOpenAccessConflict) {
		t.Fatalf("changed replay = %v", err)
	}

	now := time.Now().UTC().Add(time.Minute)
	claimed, err := store.ClaimTransactionalEmails(context.Background(), "worker-one", now, 2*time.Minute, 10)
	if err != nil || len(claimed) != 1 || claimed[0].Attempts != 1 || claimed[0].State != transactionalEmailProcessing {
		t.Fatalf("first claim = %#v, %v", claimed, err)
	}
	if duplicate, err := store.ClaimTransactionalEmails(context.Background(), "worker-two", now, 2*time.Minute, 10); err != nil || len(duplicate) != 0 {
		t.Fatalf("concurrent claim = %#v, %v", duplicate, err)
	}
	claimed[0].State, claimed[0].LastError, claimed[0].AvailableAt = transactionalEmailPending, "mailer unavailable", now.Add(time.Minute)
	if err := store.UpdateTransactionalEmail(context.Background(), claimed[0]); err != nil {
		t.Fatal(err)
	}
	if early, _ := store.ClaimTransactionalEmails(context.Background(), "worker-two", now.Add(30*time.Second), time.Minute, 10); len(early) != 0 {
		t.Fatalf("claimed before retry time: %#v", early)
	}
	retried, err := store.ClaimTransactionalEmails(context.Background(), "worker-two", now.Add(2*time.Minute), time.Minute, 10)
	if err != nil || len(retried) != 1 || retried[0].Attempts != 2 {
		t.Fatalf("retry claim = %#v, %v", retried, err)
	}
	accepted := now.Add(2 * time.Minute)
	retried[0].State, retried[0].LastError, retried[0].AcceptedAt = transactionalEmailSent, "", &accepted
	if err := store.UpdateTransactionalEmail(context.Background(), retried[0]); err != nil {
		t.Fatal(err)
	}
	if after, _ := store.ClaimTransactionalEmails(context.Background(), "worker-three", now.Add(24*time.Hour), time.Minute, 10); len(after) != 0 {
		t.Fatalf("sent email was claimable: %#v", after)
	}
}

func TestReceiptReplayPreservesEmailAcrossTemplateChanges(t *testing.T) {
	for _, kind := range []string{"insider.receipt", "insider.receipt_adjustment"} {
		t.Run(kind, func(t *testing.T) {
			store := NewMemoryStore()
			original := testTransactionalMessage("receipt:branding")
			original.Kind = kind
			job := &TransactionalEmailJob{Message: original}
			if _, err := store.EnqueueTransactionalEmail(t.Context(), job); err != nil {
				t.Fatal(err)
			}
			replay := &TransactionalEmailJob{Message: original}
			replay.Message.HTML = emailBrandHeader("https://beta.btcpp.dev") + "<p>Receipt HTML</p>"
			if created, err := store.EnqueueTransactionalEmail(t.Context(), replay); err != nil || created || replay.ID != job.ID || replay.Message.HTML != job.Message.HTML {
				t.Fatalf("branding update replaced or duplicated the receipt: created=%v err=%v", created, err)
			}
			replay.Message.Text = "Changed payment facts"
			if _, err := store.EnqueueTransactionalEmail(t.Context(), replay); !errors.Is(err, ErrOpenAccessConflict) {
				t.Fatalf("changed receipt facts accepted: %v", err)
			}
			claimed, err := store.ClaimTransactionalEmails(t.Context(), "test-worker", time.Now().Add(time.Minute), time.Minute, 1)
			if err != nil || len(claimed) != 1 {
				t.Fatal("could not claim original receipt", err)
			}
			claimed[0].Message.HTML = "replacement"
			if err := store.UpdateTransactionalEmail(t.Context(), claimed[0]); err == nil {
				t.Fatal("worker was allowed to replace frozen HTML")
			}
		})
	}
}

func TestTransactionalEmailWorkerRetriesWithoutBlockingEnqueue(t *testing.T) {
	attempts := 0
	mailer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		if attempts == 1 {
			http.Error(w, "try later", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	}))
	defer mailer.Close()
	store := NewMemoryStore()
	server := NewServer(ServerConfig{MailerFrom: "Insider <insider@example.com>", MailerDomain: "example.com", MailerSecret: "mail-secret", MailerEndpoint: mailer.URL}, store, log.New(io.Discard, "", 0))
	message := testTransactionalMessage("receipt:retry")
	if err := server.enqueueTransactionalEmail(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 {
		t.Fatal("enqueue synchronously contacted the mail service")
	}
	server.processTransactionalEmails(context.Background(), 10)
	job := store.transactionalEmails[message.IdempotencyKey]
	if attempts != 1 || job.State != transactionalEmailPending || job.LastError == "" {
		t.Fatalf("first attempt = %d, %#v", attempts, job)
	}
	store.mu.Lock()
	job.AvailableAt = time.Now().UTC().Add(-time.Second)
	store.mu.Unlock()
	server.processTransactionalEmails(context.Background(), 10)
	job = store.transactionalEmails[message.IdempotencyKey]
	if attempts != 2 || job.State != transactionalEmailSent || job.AcceptedAt == nil {
		t.Fatalf("successful retry = %d, %#v", attempts, job)
	}
}
