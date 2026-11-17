package insider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Each field is a YAML mapping entry containing a JSON-compatible flow value.
// Decode those values to assert semantic fidelity, including delimiter injection.
func readDocument(t *testing.T, document string) (map[string]any, string) {
	t.Helper()
	if !strings.HasPrefix(document, "---\n") {
		t.Fatal("missing front matter")
	}
	header, body, ok := strings.Cut(strings.TrimPrefix(document, "---\n"), "---\n\n")
	if !ok {
		t.Fatal("missing front matter boundary")
	}
	metadata := map[string]any{}
	for _, line := range strings.Split(strings.TrimSuffix(header, "\n"), "\n") {
		key, value, ok := strings.Cut(line, ": ")
		if !ok {
			t.Fatalf("invalid metadata entry: %q", line)
		}
		var decoded any
		if err := json.Unmarshal([]byte(value), &decoded); err != nil {
			t.Fatalf("invalid metadata %s: %v", key, err)
		}
		if _, duplicate := metadata[key]; duplicate {
			t.Fatalf("duplicate metadata %s", key)
		}
		metadata[key] = decoded
	}
	return metadata, body
}

func exportedDocument(t *testing.T, response *httptest.ResponseRecorder) (map[string]any, string) {
	t.Helper()
	var result struct{ Markdown, Filename string }
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || !strings.HasSuffix(result.Filename, ".md") {
		t.Fatalf("export failed: %d %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("editor export must not be cached")
	}
	return readDocument(t, result.Markdown)
}

func TestPortableMarkdownPreservesMetadataAndExactBody(t *testing.T) {
	p := testPublication()
	p.Title = "Bitcoin: \"yes\" #1\n---\naccess: public"
	p.Dek = "Subtitle with 🚀, tabs\tand a second\nline"
	p.Markdown = "\n# First heading\r\n\n```yaml\ntitle: unchanged\n---\n```\n\n"
	p.Authors = []Author{{PersonID: "private-account-id", Name: "Alice", ProfileURL: "https://btcpp.dev/people/alice"}, {PersonID: "second-private-id", Name: "Bob"}}
	p.CoverAlt = "Bitcoin & people"
	p.PodcastGUID = "stable-episode-guid"
	p.EmailSubject = "staff-only-subject"
	p.Contributors = []Author{{PersonID: "private-contributor", Name: "Private assignment"}}
	p.PendingRevision = &Publication{Title: "private pending title", Markdown: "private-pending-body"}
	document := publicationDocument(p, documentCanonicalURL(p, "https://insider.example"), false, false)
	metadata, body := readDocument(t, document)
	if body != p.Markdown || metadata["title"] != p.Title || metadata["subtitle"] != p.Dek || metadata["cover_alt"] != p.CoverAlt || metadata["podcast_guid"] != p.PodcastGUID || metadata["body_sha256"] != MarkdownDigest(body) {
		t.Fatal("document lost text or metadata", metadata)
	}
	if metadata["published_at"] != p.PublishedAt.Format(time.RFC3339Nano) || metadata["canonical_url"] != "https://insider.example/p/relay-policy" {
		t.Fatal("document lost provenance", metadata)
	}
	media := metadata["media"].(map[string]any)
	if media["url"] != p.Media.URL || media["duration"] != "1h2m3s" || len(metadata["authors"].([]any)) != 2 || len(metadata["tags"].([]any)) != 2 {
		t.Fatal("document lost media, authors or tags", metadata)
	}
	for _, private := range []string{"private-account-id", "second-private-id", "private-contributor", "Private assignment", "staff-only-subject", "private pending title", "private-pending-body", "email_streams", "destinations"} {
		if strings.Contains(document, private) {
			t.Fatalf("public document leaked %q", private)
		}
	}
}

func TestEditorMarkdownExportsUnsavedFieldsWithoutSaving(t *testing.T) {
	server, store, owned, _ := editorialFixture(t)
	form := editorialForm(owned, "schedule")
	form.Set("title", "Unsaved headline")
	form.Set("dek", "Unsaved subtitle")
	form.Set("markdown", "\n## Unsaved body\n\n")
	form.Set("kind", "video")
	form.Set("media_url", "https://cdn.example/unsaved.mp4")
	form.Set("media_type", "video/mp4")
	form.Set("media_bytes", "1234")
	form.Set("media_duration", "4m3s")
	form.Set("tags", "bitcoin, wallets")
	form.Set("cover_url", "https://cdn.example/new.jpg")
	form.Set("cover_alt", "New cover")
	form.Set("publish_at", "2030-12-20T14:30")
	form.Set("email_send_at", "2030-12-20T15:30")
	form.Set("email_subject", "Unsaved subject")
	form.Set("email_preview", "Unsaved inbox preview")
	form["destinations"] = []string{"email", "nostr", "youtube"}
	form["email_streams"] = []string{"insider.deep-dives"}
	form.Set("contributors_present", "1")
	form.Set("contributors", "demo-contributor")
	response := editorialRequest(t, server, editorialUser("reporter", "insider-reporter"), "POST", "/studio/articles/owned/source.md", form)
	metadata, body := exportedDocument(t, response)
	if metadata["title"] != "Unsaved headline" || metadata["subtitle"] != "Unsaved subtitle" || body != form.Get("markdown") || metadata["status"] != "draft" {
		t.Fatal("export did not reflect unsaved writing", metadata, body)
	}
	if metadata["publish_at"] == nil || metadata["email_send_at"] == nil || metadata["email_subject"] != "Unsaved subject" || metadata["email_preview"] != "Unsaved inbox preview" || metadata["cover_image"] != form.Get("cover_url") || metadata["media"].(map[string]any)["bytes"] != float64(1234) {
		t.Fatal("export lost publication settings", metadata)
	}
	if len(metadata["destinations"].([]any)) != 4 || metadata["contributors"].([]any)[0].(map[string]any)["name"] != "Demo Contributor" {
		t.Fatal("export lost distribution or unsaved assignment", metadata)
	}
	saved, err := store.GetByID(context.Background(), owned.ID)
	if err != nil || saved.Title != owned.Title || saved.Markdown != owned.Markdown || saved.Status != StatusDraft || !saved.UpdatedAt.Equal(owned.UpdatedAt) || saved.Contributors[0].Name != "Contributor" {
		t.Fatal("export changed the saved publication")
	}
	// A new, incomplete document can be taken elsewhere before its first save.
	metadata, body = exportedDocument(t, editorialRequest(t, server, editorialUser("reporter", "insider-reporter"), "POST", "/studio/articles/source.md", url.Values{"markdown": {"A beginning"}}))
	if metadata["title"] != "" || body != "A beginning" || metadata["id"] != nil {
		t.Fatal("unfinished document export failed")
	}
}

func TestEditorMarkdownAccessCSRFAndVersionBoundaries(t *testing.T) {
	server, _, owned, _ := editorialFixture(t)
	for _, tc := range []struct {
		role, id, path string
		code           int
	}{
		{"insider-contributor", "contributor", "/studio/articles/owned/source.md", 200},
		{"insider-contributor", "contributor", "/studio/articles/other/source.md", 404},
		{"insider-contributor", "contributor", "/studio/articles/source.md", 403},
		{"insider-reporter", "reporter", "/studio/articles/owned/source.md", 200},
		{"", "reader", "/studio/articles/owned/source.md", 403},
	} {
		response := editorialRequest(t, server, editorialUser(tc.id, tc.role), "POST", tc.path, editorialForm(owned, "draft"))
		if response.Code != tc.code {
			t.Fatalf("%s %s: %d %s", tc.role, tc.path, response.Code, response.Body.String())
		}
	}
	stale := editorialForm(owned, "draft")
	stale.Set("version", owned.UpdatedAt.Add(-time.Second).Format(time.RFC3339Nano))
	if response := editorialRequest(t, server, editorialUser("reporter", "insider-reporter"), "POST", "/studio/articles/owned/source.md", stale); response.Code != 409 {
		t.Fatalf("stale editor exported mismatched metadata: %d", response.Code)
	}
	cookies := httptest.NewRecorder()
	server.sessions.Create(cookies, editorialUser("reporter", "insider-reporter"))
	request := httptest.NewRequest(http.MethodPost, "/studio/articles/source.md", strings.NewReader("title=forged"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(cookies.Result().Cookies()[0])
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != 400 {
		t.Fatalf("export accepted missing CSRF: %d", response.Code)
	}
	oversized := url.Values{"markdown": {strings.Repeat("x", 1<<20)}}
	if response := editorialRequest(t, server, editorialUser("reporter", "insider-reporter"), "POST", "/studio/articles/source.md", oversized); response.Code != 413 {
		t.Fatalf("unbounded export: %d", response.Code)
	}
}

func TestEditorMarkdownPendingRevisionPreservesLockedMetadata(t *testing.T) {
	server, store, p, _ := editorialFixture(t)
	p.Status, p.Access = StatusPublished, AccessMembers
	now, later := time.Now().UTC(), time.Now().UTC().Add(time.Hour)
	p.PublishedAt, p.PublishAt, p.PublicAt, p.EmailSendAt = &now, &now, &later, &now
	p.Destinations = []Destination{DestinationWeb, DestinationEmail}
	p.EmailStreams = []string{"insider.deep-dives"}
	p.EmailSubject = "Original campaign subject"
	p.PendingRevision = clonePublication(p)
	p.PendingRevision.Title, p.PendingRevision.Markdown = "Pending title", "Proposed body"
	if err := store.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	form := editorialForm(p, "schedule")
	form.Set("title", "Pending title")
	form.Set("markdown", "Proposed body with unsaved changes")
	form.Set("access", "members")
	form.Set("slug", "proposed-new-slug")
	for _, user := range []*User{editorialUser("contributor", "insider-contributor"), editorialUser("reporter", "insider-reporter")} {
		metadata, body := exportedDocument(t, editorialRequest(t, server, user, "POST", "/studio/articles/owned/source.md", form))
		if metadata["slug"] != "proposed-new-slug" || metadata["canonical_url"] != "http://example.test/p/owned-story" {
			t.Fatal("an unsaved slug replaced the published canonical URL", metadata)
		}
		if metadata["revision_pending"] != true || metadata["status"] != "published" || metadata["title"] != "Pending title" || body != form.Get("markdown") || metadata["public_at"] != later.Format(time.RFC3339Nano) || metadata["email_subject"] != "Original campaign subject" {
			t.Fatal("pending export lost working copy or locked metadata", metadata)
		}
	}
	saved, _ := store.GetByID(context.Background(), p.ID)
	if saved.Title != p.Title || saved.PendingRevision.Markdown != "Proposed body" {
		t.Fatal("export approved or changed the revision")
	}
}
