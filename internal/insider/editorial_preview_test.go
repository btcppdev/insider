package insider

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestXPreview(t *testing.T) {
	if os.Getenv("X_PREVIEW") != "1" {
		t.Skip("local preview only")
	}
	const base = "http://127.0.0.1:8892"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/authorize":
			query := r.URL.Query()
			query.Set("code", "preview-code")
			http.Redirect(w, r, base+"/auth/x/callback?"+query.Encode(), 303)
		case "/token":
			json.NewEncoder(w).Encode(xOAuthToken{AccessToken: "preview-access", RefreshToken: "preview-refresh", TokenType: "bearer", Scope: xOAuthScopes, ExpiresIn: 7200})
		case "/2/users/me":
			io.WriteString(w, `{"data":{"id":"12345","username":"btcinsider__","name":"bitcoin++ Insider"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	server := NewServer(ServerConfig{BaseURL: base, DemoMode: true, X: xTestConfig()}, NewMemoryStore(), log.New(io.Discard, "", 0))
	server.xAuthorization.apiBase = provider.URL
	server.xAuthorization.tokenEndpoint = provider.URL + "/token"
	server.xAuthorization.authEndpoint = base + "/preview/authorize"
	routes := server.Routes()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview/authorize" {
			query := r.URL.Query()
			query.Set("code", "preview-code")
			http.Redirect(w, r, base+"/auth/x/callback?"+query.Encode(), 303)
			return
		}
		if r.URL.Path == "/preview/login" {
			server.sessions.Create(w, editorialUser("editor", "insider-editor"))
			http.Redirect(w, r, "/studio/x", 303)
			return
		}
		routes.ServeHTTP(w, r)
	})
	t.Log("Synthetic X preview: " + base + "/preview/login")
	t.Fatal(http.ListenAndServe("127.0.0.1:8892", handler))
}

func TestPodcastPreview(t *testing.T) {
	if os.Getenv("PODCAST_PREVIEW") != "1" {
		t.Skip("local preview only")
	}
	const base = "http://127.0.0.1:8874"
	assets, err := NewLocalAssetStorage(t.TempDir(), base)
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(ServerConfig{BaseURL: base, DemoMode: true, AssetStorage: assets}, NewMemoryStore(), log.New(io.Discard, "", 0))
	routes := server.Routes()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview/login" {
			role := "insider-editor"
			if r.URL.Query().Get("role") == "reporter" {
				role = "insider-reporter"
			}
			server.sessions.Create(w, editorialUser("podcast-editor", role))
			http.Redirect(w, r, "/studio/podcasts", 303)
			return
		}
		// Advance only the local publication state. Never run delivery workers
		// or contact an external publishing service in this preview.
		if _, err := server.store.PublishDue(r.Context(), time.Now().UTC(), 50); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		routes.ServeHTTP(w, r)
	})
	t.Log("Podcast preview: " + base + "/preview/login")
	t.Fatal(http.ListenAndServe("127.0.0.1:8874", handler))
}

func TestYouTubePreview(t *testing.T) {
	if os.Getenv("YOUTUBE_PREVIEW") != "1" {
		t.Skip("local preview only")
	}
	server, store, p, _ := youtubeFixture(t)
	p.ID, p.Slug, p.Title = "", "youtube-preview", "Inside Bitcoin: the people building what comes next"
	p.Status, p.PublishedAt = StatusDraft, nil
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	routes := server.Routes()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview/login" {
			server.sessions.Create(w, editorialUser("editor", "insider-editor"))
			http.Redirect(w, r, "/studio", http.StatusSeeOther)
			return
		}
		routes.ServeHTTP(w, r)
	})
	t.Log("YouTube preview: http://127.0.0.1:8126/preview/login")
	t.Fatal(http.ListenAndServe("127.0.0.1:8126", handler))
}

// A local-only preview uses synthetic people and never runs delivery workers.
func TestEditorialPreview(t *testing.T) {
	if os.Getenv("EDITORIAL_PREVIEW") != "1" {
		t.Skip("local preview only")
	}
	server, _, _, _ := editorialFixture(t)
	routes := server.Routes()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview/login" {
			role := r.URL.Query().Get("role")
			var user *User
			switch role {
			case "reporter":
				user = editorialUser("reporter", "insider-reporter")
			case "contributor":
				user = editorialUser("contributor", "insider-contributor")
			case "editor":
				user = editorialUser("editor", "insider-editor")
			default:
				http.NotFound(w, r)
				return
			}
			server.sessions.Create(w, user)
			http.Redirect(w, r, "/studio", http.StatusSeeOther)
			return
		}
		routes.ServeHTTP(w, r)
	})
	address := os.Getenv("EDITORIAL_PREVIEW_ADDR")
	if address == "" {
		address = "127.0.0.1:8123"
	}
	t.Log("Editorial preview: http://" + address + "/preview/login?role=reporter")
	t.Fatal(http.ListenAndServe(address, handler))
}
