package insider

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMemoryAccountDeletionReceiver(t *testing.T) {
	testAccountDeletionReceiver(t, NewMemoryStore())
}
func TestPostgresAccountDeletionReceiver(t *testing.T) {
	database := os.Getenv("INSIDER_TEST_DATABASE_URL")
	if database == "" {
		t.Skip("INSIDER_TEST_DATABASE_URL is not set")
	}
	store, err := OpenPostgres(context.Background(), database)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	testAccountDeletionReceiver(t, store)
}
func testAccountDeletionReceiver(t *testing.T, store Store) {
	t.Helper()
	secret := strings.Repeat("s", 32)
	person := randomUUID()
	eventID := "account-deleted:" + person
	payload := `{"schema_version":1,"event_id":"` + eventID + `","person_id":"` + person + `"}`
	server := NewServer(ServerConfig{AccountEventsToken: secret}, store, log.New(io.Discard, "", 0))
	send := func(method, token, contentType, key, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/api/internal/account-events", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, request)
		return response
	}
	for _, test := range []struct {
		name, method, token, contentType, key, body string
		status                                      int
	}{
		{"get", "GET", secret, "application/json", eventID, payload, 405},
		{"unauthorized", "POST", "wrong", "application/json", eventID, payload, 401},
		{"media type", "POST", secret, "text/plain", eventID, payload, 415},
		{"missing key", "POST", secret, "application/json", "", payload, 400},
		{"wrong key", "POST", secret, "application/json", "another-event", payload, 400},
		{"schema", "POST", secret, "application/json", eventID, strings.Replace(payload, ":1", ":2", 1), 400},
		{"wrong event", "POST", secret, "application/json", eventID, strings.Replace(payload, "account-deleted:", "other:", 1), 400},
		{"extra document", "POST", secret, "application/json", eventID, payload + `{}`, 400},
		{"unknown field", "POST", secret, "application/json", eventID, strings.TrimSuffix(payload, "}") + `,"unexpected":true}`, 400},
		{"oversized", "POST", secret, "application/json", eventID, strings.Repeat(" ", 4096) + payload, 400},
	} {
		response := send(test.method, test.token, test.contentType, test.key, test.body)
		if response.Code != test.status {
			t.Fatalf("%s: status=%d body=%s", test.name, response.Code, response.Body.String())
		}
		if deleted, err := store.AccountDeleted(context.Background(), person); err != nil || deleted {
			t.Fatalf("invalid request mutated deletion: %v %v", deleted, err)
		}
	}
	message := &TransactionalEmailJob{Message: testTransactionalMessage("deletion-http:" + person)}
	message.Message.PersonID = person
	if _, err := store.EnqueueTransactionalEmail(context.Background(), message); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		response := send("POST", secret, "application/json; charset=utf-8", eventID, payload)
		if response.Code != http.StatusAccepted || response.Body.String() != "{\"status\":\"pending\"}\n" || response.Header().Get("Retry-After") != "60" || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("pending/replay response: %d %s", response.Code, response.Body.String())
		}
	}
	if deleted, err := store.AccountDeleted(context.Background(), person); err != nil || !deleted {
		t.Fatalf("accepted event not durable: %v %v", deleted, err)
	}
	select {
	case <-server.transactionalWake:
	default:
		t.Fatal("mailer cleanup not awakened")
	}
	if pg, ok := store.(*PostgresStore); ok {
		var completed *time.Time
		if err := pg.pool.QueryRow(context.Background(), `SELECT completed_at FROM insider_account_deletions WHERE person_id=$1`, person).Scan(&completed); err != nil || completed != nil {
			t.Fatalf("premature completion: %v %v", completed, err)
		}
	}
	key := "insider:" + message.Message.IdempotencyKey
	// Suppression alone must not complete erasure.
	if err := store.FinishMailerSuppression(context.Background(), key, time.Now().UTC(), ""); err != nil {
		t.Fatal(err)
	}
	if complete, err := store.CompleteAccountDeletion(context.Background(), person, eventID, time.Now().UTC()); err != nil || complete {
		t.Fatalf("suppression acknowledged as erasure: %v %v", complete, err)
	}
	// Also verify a missing erasure obligation cannot disappear from the check.
	if pg, ok := store.(*PostgresStore); ok {
		if _, err := pg.pool.Exec(context.Background(), `DELETE FROM insider_mailer_erasures WHERE job_key=$1`, key); err != nil {
			t.Fatal(err)
		}
	} else if memory, ok := store.(*MemoryStore); ok {
		memory.mu.Lock()
		delete(memory.mailerErasures, key)
		memory.mu.Unlock()
	}
	if complete, err := store.CompleteAccountDeletion(context.Background(), person, eventID, time.Now().UTC()); err != nil || complete {
		t.Fatalf("missing erasure marker acknowledged: %v %v", complete, err)
	}
	if response := send("POST", secret, "application/json", eventID, payload); response.Code != http.StatusAccepted {
		t.Fatalf("missing marker recovery: %d", response.Code)
	}
	if err := store.FinishMailerErasure(context.Background(), key, time.Now().UTC(), ""); err != nil {
		t.Fatal(err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		if _, err := pg.pool.Exec(context.Background(), `UPDATE insider_account_deletions SET local_cleaned_at=NULL WHERE person_id=$1`, person); err != nil {
			t.Fatal(err)
		}
	} else if memory, ok := store.(*MemoryStore); ok {
		memory.mu.Lock()
		memory.accountDeletionJobs[person].LocalCleaned = false
		memory.mu.Unlock()
	}
	if complete, err := store.CompleteAccountDeletion(context.Background(), person, eventID, time.Now().UTC()); err != nil || complete {
		t.Fatalf("incomplete local cleanup acknowledged: %v %v", complete, err)
	}
	for i := 0; i < 2; i++ {
		response := send("POST", secret, "application/json", eventID, payload)
		if response.Code != http.StatusNoContent || response.Body.Len() != 0 {
			t.Fatalf("completed deletion replay: %d %s", response.Code, response.Body.String())
		}
	}
	if pg, ok := store.(*PostgresStore); ok {
		var completed *time.Time
		if err := pg.pool.QueryRow(context.Background(), `SELECT completed_at FROM insider_account_deletions WHERE person_id=$1`, person).Scan(&completed); err != nil || completed == nil {
			t.Fatalf("completion not persisted: %v %v", completed, err)
		}
	}

}

type failingDeletionStore struct{ Store }

func (s failingDeletionStore) BeginAccountDeletion(context.Context, string, string, time.Time) error {
	return errors.New("private database error")
}
func TestAccountDeletionReceiverFailureAndDisabled(t *testing.T) {
	for _, secret := range []string{"", "short", strings.Repeat("s", 32)} {
		server := NewServer(ServerConfig{AccountEventsToken: secret}, failingDeletionStore{NewMemoryStore()}, log.New(io.Discard, "", 0))
		req := httptest.NewRequest("POST", "/api/internal/account-events", strings.NewReader(`{"schema_version":1,"event_id":"account-deleted:person","person_id":"person"}`))
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "account-deleted:person")
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, req)
		expected := 401
		if len(secret) >= 32 {
			expected = 503
		}
		if response.Code != expected || strings.Contains(response.Body.String(), "private") {
			t.Fatalf("unsafe failure: %d %s", response.Code, response.Body.String())
		}
	}
}
