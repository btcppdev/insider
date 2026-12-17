package insider

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const profileAuthorID = "0dfc3dc8-bea3-4de4-9568-e31e43861040"

func publicAuthorJSON(name, avatar string) string {
	return fmt.Sprintf(`{"data":{"id":%q,"public_id":"tuma","name":%q,"avatar_url":%q,"profile_url":"/whois/tuma","roles":["admin"],"emails":[{"email":"private@example.com"}]}}`, profileAuthorID, name, avatar)
}

func profileTestServer(base string, store Store) *Server {
	return NewServer(ServerConfig{BaseURL: "http://insider.test", BitcoinPlusPlus: base}, store, log.New(io.Discard, "", 0))
}

func expireAuthorProfile(server *Server) {
	server.authorProfiles.mu.Lock()
	entry := server.authorProfiles.entries[profileAuthorID]
	entry.Expires = time.Now().Add(-time.Second)
	server.authorProfiles.entries[profileAuthorID] = entry
	server.authorProfiles.mu.Unlock()
}

func TestAuthorProfilesRenderWithoutChangingPublication(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/v1/people/"+profileAuthorID || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected public lookup: %s, auth=%q, cookie=%q", r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Cookie"))
		}
		_, _ = io.WriteString(w, publicAuthorJSON("Tuma", "/photos/tuma.jpg"))
	}))
	defer provider.Close()
	publication := testPublication()
	publication.Authors = []Author{{PersonID: profileAuthorID, PublicID: "old-tuma", Name: "Original Substack credit", ProfileURL: "https://substack.com/@tumatb"}}
	publication.Authors = append(publication.Authors, Author{LegacyID: "substack:guest", Name: "Historical Guest"})
	store := NewMemoryStore(publication)
	server := profileTestServer(provider.URL, store)
	before, _ := store.GetByID(context.Background(), publication.ID)
	beforeEvent := publicationNostrEvent(before, server.config.BaseURL, time.Now())
	for _, route := range []string{"/p/relay-policy", "/", "/podcasts"} {
		response := httptest.NewRecorder()
		server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, route, nil))
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, "Tuma") || !strings.Contains(body, "Historical Guest") {
			t.Fatalf("%s did not render current and historical authors: status=%d", route, response.Code)
		}
		if route != "/podcasts" && !strings.Contains(body, `src="`+provider.URL+`/photos/tuma.jpg"`) {
			t.Fatalf("%s omitted the current avatar", route)
		}
		if strings.Contains(body, "private@example.com") {
			t.Fatalf("%s exposed unrelated profile data", route)
		}
	}
	response := httptest.NewRecorder()
	server.render(response, httptest.NewRequest(http.MethodGet, "/studio/articles/"+publication.ID, nil), "editor.tmpl", pageData{
		Publication: publication,
		User:        &User{Author: publication.Authors[0], Roles: []string{"insider-editor"}},
	})
	if !strings.Contains(response.Body.String(), `src="`+provider.URL+`/photos/tuma.jpg"`) {
		t.Fatal("editor omitted the current avatar")
	}
	after, _ := store.GetByID(context.Background(), publication.ID)
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeEvent, publicationNostrEvent(after, server.config.BaseURL, time.Unix(beforeEvent.CreatedAt, 0))) {
		t.Fatal("display refresh changed the stored article or signed event source")
	}
	if calls.Load() != 1 {
		t.Fatalf("lookups across pages = %d, want one cached lookup", calls.Load())
	}
}

func TestAuthorProfilesRefreshAndRespectRemovedAvatar(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, publicAuthorJSON("Tuma", "/first.jpg"))
		} else {
			_, _ = io.WriteString(w, publicAuthorJSON("Updated name", ""))
		}
	}))
	defer provider.Close()
	server := profileTestServer(provider.URL, NewMemoryStore())
	saved := Author{PersonID: profileAuthorID, Name: "Old name", PhotoURL: "https://example.test/old.jpg"}
	first := server.displayAuthor(context.Background(), saved)
	if first.Name != "Tuma" || first.PhotoURL != provider.URL+"/first.jpg" || first.ProfileURL != provider.URL+"/whois/tuma" {
		t.Fatalf("current profile not applied: %#v", first)
	}
	if cached := server.displayAuthor(context.Background(), saved); cached != first || calls.Load() != 1 {
		t.Fatal("fresh profile was not reused")
	}
	expireAuthorProfile(server)
	if refreshed := server.displayAuthor(context.Background(), saved); refreshed.Name != "Updated name" || refreshed.PhotoURL != "" || refreshed.PersonID != saved.PersonID {
		t.Fatalf("profile update/removal was ignored: %#v", refreshed)
	}
}

func TestAuthorProfilesUnavailableOrInvalidPreserveEachSavedCredit(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"unavailable", 503, "down"},
		{"not public", 404, "not found"},
		{"redirect", 302, ""},
		{"malformed", 200, "not JSON"},
		{"wrong identity", 200, strings.ReplaceAll(publicAuthorJSON("Other", "/avatar.jpg"), profileAuthorID, "10000000-0000-4000-8000-000000000001")},
		{"missing name", 200, publicAuthorJSON("", "/avatar.jpg")},
		{"unsafe image", 200, publicAuthorJSON("Tuma", "javascript:alert(1)")},
		{"foreign profile", 200, strings.ReplaceAll(publicAuthorJSON("Tuma", "/avatar.jpg"), "/whois/tuma", "https://other.example/whois/tuma")},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Location", "/unexpected")
				w.WriteHeader(test.status)
				_, _ = io.WriteString(w, test.body)
			}))
			defer provider.Close()
			server := profileTestServer(provider.URL, NewMemoryStore())
			for _, name := range []string{"Original credit", "Another original credit"} {
				saved := Author{PersonID: profileAuthorID, Name: name, PhotoURL: "https://example.test/saved.jpg"}
				if got := server.displayAuthor(context.Background(), saved); got != saved {
					t.Fatalf("fallback changed saved credit: %#v", got)
				}
			}
			if calls.Load() != 1 {
				t.Fatalf("failed lookup was not cached: %d calls", calls.Load())
			}
			expireAuthorProfile(server)
			server.displayAuthor(context.Background(), Author{PersonID: profileAuthorID})
			if calls.Load() != 2 {
				t.Fatal("failed lookup was not retried after expiry")
			}
		})
	}
}

func TestAuthorProfilesShareConcurrentLookups(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, publicAuthorJSON("Tuma", "/avatar.jpg"))
	}))
	defer provider.Close()
	server := profileTestServer(provider.URL, NewMemoryStore())
	var wait sync.WaitGroup
	start := make(chan struct{})
	for range 20 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			got := server.displayAuthor(context.Background(), Author{PersonID: profileAuthorID})
			if got.Name != "Tuma" {
				t.Errorf("concurrent result = %#v", got)
			}
		}()
	}
	close(start)
	wait.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent lookups = %d, want one", calls.Load())
	}
}

func TestAuthorProfilesSkipHistoricalDemoAndCancelledRequests(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected profile request") }))
	defer provider.Close()
	server := profileTestServer(provider.URL, NewMemoryStore())
	for _, saved := range []Author{{LegacyID: "substack:guest", Name: "Guest"}, {Name: "Deleted author"}, {PersonID: "demo-author", Name: "Demo"}} {
		if server.displayAuthor(context.Background(), saved) != saved {
			t.Fatal("unlinked author changed")
		}
	}
	saved := Author{PersonID: profileAuthorID, Name: "Saved"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if server.displayAuthor(ctx, saved) != saved {
		t.Fatal("cancelled request changed author")
	}
	server.config.DemoMode = true
	if server.displayAuthor(context.Background(), saved) != saved {
		t.Fatal("demo mode fetched a real profile")
	}
}

func TestLegacyBitcoinPlusPlusPhotos(t *testing.T) {
	const correct = "https://btcpp.nyc3.digitaloceanspaces.com/speakers/c8419c5f337f.jpg"
	for _, test := range []struct{ input, want string }{
		{"c8419c5f337f.jpg", correct},
		{"/c8419c5f337f.jpg", correct},
		{"https://btcpp.dev/c8419c5f337f.jpg", correct},
		{correct, correct},
		{"https://images.example/avatar.jpg", "https://images.example/avatar.jpg"},
		{"/media/person.jpg", "https://btcpp.dev/media/person.jpg"},
		{"https://btcpp.dev/assets/person.jpg?version=2", "https://btcpp.dev/assets/person.jpg?version=2"},
		{"javascript:alert(1)", ""}, {"", ""},
	} {
		if got := bitcoinPlusPlusPhotoURL("https://btcpp.dev", test.input); got != test.want {
			t.Errorf("%q: got %q, want %q", test.input, got, test.want)
		}
	}
}

func TestAuthorAvatarFallbackRepairsSavedURLWithoutEditingArticle(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "temporarily unavailable", 503) }))
	defer provider.Close()
	p := testPublication()
	p.Authors = []Author{{PersonID: profileAuthorID, Name: "Tuma", PhotoURL: "https://btcpp.dev/c8419c5f337f.jpg"}}
	store := NewMemoryStore(p)
	server := profileTestServer(provider.URL, store)
	w := httptest.NewRecorder()
	server.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/p/"+p.Slug, nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `src="https://btcpp.nyc3.digitaloceanspaces.com/speakers/c8419c5f337f.jpg"`) || strings.Contains(w.Body.String(), `src="https://btcpp.dev/c8419c5f337f.jpg"`) {
		t.Fatal("failed lookup restored broken root image", w.Code)
	}
	after, _ := store.GetByID(context.Background(), p.ID)
	if !reflect.DeepEqual(after.Authors, p.Authors) {
		t.Fatal("display repair changed saved authors")
	}
}

func TestAuthorProfilesRetainRecentSuccessDuringOutage(t *testing.T) {
	var failed atomic.Bool
	var removed atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failed.Load() {
			http.Error(w, "unavailable", 503)
			return
		}
		photo := "https://images.example/current.jpg"
		if removed.Load() {
			photo = ""
		}
		io.WriteString(w, publicAuthorJSON("Current name", photo))
	}))
	defer provider.Close()
	server := profileTestServer(provider.URL, NewMemoryStore())
	saved := Author{PersonID: profileAuthorID, Name: "Historical credit", PhotoURL: "https://btcpp.dev/c8419c5f337f.jpg"}
	current := server.displayAuthor(context.Background(), saved)
	failed.Store(true)
	expireAuthorProfile(server)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := server.displayAuthor(ctx, saved); got != current {
		t.Fatal("cancelled reader lost cached avatar", got)
	}
	if got := server.displayAuthor(context.Background(), saved); got != current {
		t.Fatal("outage lost cached avatar", got)
	}
	server.authorProfiles.mu.Lock()
	entry := server.authorProfiles.entries[profileAuthorID]
	entry.FetchedAt = time.Now().Add(-2 * authorProfileStaleTTL)
	entry.Expires = time.Now().Add(-time.Second)
	server.authorProfiles.entries[profileAuthorID] = entry
	server.authorProfiles.mu.Unlock()
	if got := server.displayAuthor(context.Background(), saved); got.Name != saved.Name || got.PhotoURL != "https://btcpp.nyc3.digitaloceanspaces.com/speakers/c8419c5f337f.jpg" {
		t.Fatal("stale cache retained indefinitely or bad fallback", got)
	}
	failed.Store(false)
	removed.Store(true)
	expireAuthorProfile(server)
	if got := server.displayAuthor(context.Background(), saved); got.PhotoURL != "" {
		t.Fatal("removed avatar resurrected", got)
	}
	failed.Store(true)
	expireAuthorProfile(server)
	if got := server.displayAuthor(context.Background(), saved); got.PhotoURL != "" {
		t.Fatal("outage resurrected removed avatar", got)
	}
}

func TestIdentityPhotoFilenameUsesSpeakerStorage(t *testing.T) {
	for _, avatar := range []string{"", "https://images.example/current.jpg"} {
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"data":{"id":%q,"name":"Tuma","photo":"c8419c5f337f.jpg","avatar_url":%q}}`, profileAuthorID, avatar)
		}))
		user, err := fetchBitcoinPlusPlusProfile(context.Background(), provider.Client(), provider.URL, "test-token")
		provider.Close()
		want := avatar
		if want == "" {
			want = "https://btcpp.nyc3.digitaloceanspaces.com/speakers/c8419c5f337f.jpg"
		}
		if err != nil || user.PhotoURL != want {
			t.Fatal("identity stored a broken avatar", user, err)
		}
	}
}
