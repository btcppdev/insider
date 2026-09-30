package insider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func assertDirectMailerAuth(t *testing.T, r *http.Request, secret string) {
	t.Helper()
	stamp := r.Header.Get("X-Base58-Timestamp")
	parsed, err := strconv.ParseInt(stamp, 10, 64)
	if err != nil || time.Since(time.Unix(parsed, 0)).Abs() > time.Minute {
		t.Errorf("invalid authentication timestamp")
	}
	digest := sha256.Sum256([]byte(secret + stamp + r.URL.Path + r.Method))
	if r.Header.Get("Authorization") != hex.EncodeToString(digest[:]) || r.Method != http.MethodPut || r.URL.Path != "/job" {
		t.Errorf("invalid direct mailer authentication or route")
	}
}

func TestDirectMailerRequiresQueueAcknowledgementAndPreservesRetryIdentity(t *testing.T) {
	var jobs []directMailerJob
	responses := []string{`{"success":false,"code":200}`, `{"success":true,"code":200}`, `{"success":true,"code":200}`}
	queue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertDirectMailerAuth(t, r, "secret")
		var job directMailerJob
		if err := json.NewDecoder(r.Body).Decode(&job); err != nil {
			t.Error(err)
		}
		jobs = append(jobs, job)
		_, _ = io.WriteString(w, responses[len(jobs)-1])
	}))
	defer queue.Close()
	client := DirectMailer{Endpoint: queue.URL, Secret: "secret", From: "Insider <insider@example.com>", Domain: "example.com"}
	message := directMailerMessage{ID: "receipt:one", To: "reader@example.com", Subject: "Receipt", Text: "Your receipt", HTML: "<p>Your receipt</p>"}
	if _, err := client.Send(context.Background(), message); err == nil {
		t.Fatal("false acknowledgement accepted")
	}
	first, err := client.Send(context.Background(), message)
	if err != nil {
		t.Fatal(err)
	}
	second, err := client.Send(context.Background(), message)
	if err != nil || first != second || first == "" {
		t.Fatalf("retry identity changed: %q %q %v", first, second, err)
	}
	for _, job := range jobs {
		if job.JobKey != "insider:receipt:one" || job.HTML != message.HTML || job.Text != message.Text || job.FromName != "Insider" || job.To != message.To {
			t.Fatalf("job lost content: %#v", job)
		}
	}
}

func TestDirectMailerDoesNotFollowRedirects(t *testing.T) {
	contacted := false
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { contacted = true }))
	defer destination.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	client := DirectMailer{Endpoint: redirect.URL, Secret: "secret", From: "insider@example.com", Domain: "example.com"}
	if _, err := client.Send(context.Background(), directMailerMessage{ID: "one", To: "reader@example.com", Subject: "Receipt", Text: "receipt"}); err == nil || contacted {
		t.Fatal("redirect accepted or credentials forwarded")
	}
}
