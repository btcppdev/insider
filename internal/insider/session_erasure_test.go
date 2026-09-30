package insider

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIdleSessionsErasedOnEveryReplica(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	subscriber, err := store.GetOrCreateSubscriber(ctx, "deleted@example.com", "deleted-person")
	if err != nil {
		t.Fatal(err)
	}
	first := NewServer(ServerConfig{}, store, log.New(io.Discard, "", 0))
	second := NewServer(ServerConfig{}, store, log.New(io.Discard, "", 0))
	for _, server := range []*Server{first, second} {
		for _, user := range []*User{
			{Author: Author{PersonID: "deleted-person", Name: "Private name", PhotoURL: "https://example.com/photo"}, Email: "deleted@example.com", AccessToken: "private-access-token"},
			{SubscriberID: subscriber.ID, Email: "deleted@example.com", Subscriber: true},
			{Author: Author{PersonID: "unrelated-person"}, Email: "other@example.com"},
		} {
			if err := server.sessions.CreateContext(ctx, httptest.NewRecorder(), user); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := store.BeginAccountDeletion(ctx, "deleted-person", "account-deleted:deleted-person", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	// Neither replica receives a browser request for the deleted sessions.
	for _, server := range []*Server{first, second} {
		server.pruneSessions(ctx)
		server.sessions.mu.Lock()
		if len(server.sessions.sessions) != 1 {
			t.Fatalf("inactive sessions retained: %d", len(server.sessions.sessions))
		}
		for _, item := range server.sessions.sessions {
			if item.User.PersonID != "unrelated-person" {
				t.Fatal("deleted session data retained")
			}
		}
		server.sessions.mu.Unlock()
		if err := server.sessions.CreateContext(ctx, httptest.NewRecorder(), &User{SubscriberID: subscriber.ID}); !errors.Is(err, ErrAccountDeleted) {
			t.Fatalf("late session recreated: %v", err)
		}
	}
}

func TestSessionCreationRechecksDeletionAndCopiesProfile(t *testing.T) {
	manager := NewSessionManager(false)
	checks := 0
	manager.UserAllowed = func(context.Context, *User) (bool, error) { checks++; return checks == 1, nil }
	response := httptest.NewRecorder()
	if err := manager.CreateContext(context.Background(), response, &User{Author: Author{PersonID: "deleted"}}); !errors.Is(err, ErrAccountDeleted) {
		t.Fatalf("creation crossed deletion: %v", err)
	}
	if len(response.Result().Cookies()) != 0 || len(manager.sessions) != 0 {
		t.Fatal("revoked session or cookie survived creation")
	}
	manager.UserAllowed = nil
	original := &User{Author: Author{PersonID: "live", Name: "Original"}, Roles: []string{"reader"}}
	response = httptest.NewRecorder()
	manager.Create(response, original)
	original.Name = "Mutated"
	original.Roles[0] = "editor"
	req := httptest.NewRequest("GET", "/account", nil)
	req.AddCookie(response.Result().Cookies()[0])
	current, _ := manager.Current(req)
	if current.Name != "Original" || current.Roles[0] != "reader" {
		t.Fatal("caller mutated stored session")
	}
	current.Name = "Returned mutation"
	current, _ = manager.Current(req)
	if current.Name != "Original" {
		t.Fatal("session read exposed mutable profile")
	}
	manager.UserAllowed = func(context.Context, *User) (bool, error) { return false, io.ErrUnexpectedEOF }
	if err := manager.PruneUnavailable(context.Background()); err == nil || len(manager.sessions) != 1 {
		t.Fatal("outage erased a live session or hid cleanup failure")
	}
	manager.UserAllowed = func(context.Context, *User) (bool, error) { return true, nil }
	if err := manager.PruneUnavailable(context.Background()); err != nil || len(manager.sessions) != 1 {
		t.Fatal("session did not survive lookup recovery")
	}
	manager.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if err := manager.PruneUnavailable(context.Background()); err != nil || len(manager.sessions) != 0 {
		t.Fatal("expired idle session retained")
	}
}
