package insider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testPublicationTemplates(t *testing.T, store Store) {
	ctx := context.Background()
	owner := editorialUser("reporter", "insider-reporter")
	template := defaultPublicationTemplate()
	template.Name = "Monday edition"
	if err := store.SavePublicationTemplate(ctx, template, owner, 0); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.PublicationTemplate(ctx, template.ID)
	if err != nil || loaded.Content.Markdown != template.Content.Markdown || loaded.Version != 1 {
		t.Fatal(loaded, err)
	}
	loaded.Content.Markdown = "Changed structure"
	if err = store.SavePublicationTemplate(ctx, loaded, editorialUser("other", "insider-reporter"), 1); !errors.Is(err, ErrEditorialForbidden) {
		t.Fatal("another reporter changed the shared template", err)
	}
	if err = store.SavePublicationTemplate(ctx, loaded, owner, 1); err != nil {
		t.Fatal(err)
	}
	if err = store.SavePublicationTemplate(ctx, template, owner, 1); !errors.Is(err, ErrEditorialConflict) {
		t.Fatal("stale template replaced new structure", err)
	}
	loaded, _ = store.PublicationTemplate(ctx, template.ID)
	draft := loaded.Content.Draft(editorialUser("next-reporter", "insider-reporter"))
	if draft.Status != StatusDraft || draft.ID != "" || draft.PublishAt != nil || draft.PublishedAt != nil || draft.PublicAt != nil || draft.EmailSendAt != nil || draft.PendingRevision != nil || draft.Authors[0].PersonID != "next-reporter" {
		t.Fatal("issue inherited publication state", draft)
	}
	draft.Markdown = "This week's story"
	still, _ := store.PublicationTemplate(ctx, template.ID)
	if still.Content.Markdown != "Changed structure" {
		t.Fatal("new issue changed template")
	}
}
func TestPublicationTemplatesMemory(t *testing.T)   { testPublicationTemplates(t, NewMemoryStore()) }
func TestPublicationTemplatesPostgres(t *testing.T) { testPublicationTemplates(t, sessionTestStore(t)) }

func TestPublicationTemplateFromEditorAndNewIssue(t *testing.T) {
	server, store, p, _ := editorialFixture(t)
	user := editorialUser("reporter", "insider-reporter")
	form := editorialForm(p, "template")
	form.Set("template_name", "Monday newsletter")
	form.Set("source_publication_id", p.ID)
	form.Add("destinations", "email")
	form.Add("email_streams", SeriesLastWeekInBitcoin.NewsletterStream())
	form.Set("email_subject", "Weekly reporting")
	form.Set("publish_at", time.Now().Add(time.Hour).Format("2006-01-02T15:04"))
	w := editorialRequest(t, server, user, http.MethodPost, "/studio/templates/from-editor", form)
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	items, err := store.PublicationTemplates(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	item := items[0]
	if item.Content.EmailSubject != "Weekly reporting" || len(item.Content.EmailStreams) != 1 {
		t.Fatal("newsletter settings were lost")
	}
	w = editorialRequest(t, server, user, http.MethodGet, "/studio/templates/"+item.ID, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Newsletter structure") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = editorialRequest(t, server, user, http.MethodPost, "/studio/templates/"+item.ID+"/draft", nil)
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	location, _ := url.Parse(w.Header().Get("Location"))
	parts := strings.Split(location.Path, "/")
	draft, _ := store.GetByID(context.Background(), parts[3])
	if draft.ID == p.ID || draft.PublishAt != nil || draft.EmailSendAt != nil || draft.Status != StatusDraft || draft.Authors[0].PersonID != user.PersonID {
		t.Fatal("invalid new issue", draft)
	}
	if deliveries, _ := store.Deliveries(context.Background(), draft.ID); len(deliveries) != 0 {
		t.Fatal("template scheduled a send")
	}
	w = editorialRequest(t, server, editorialUser("contributor", "insider-contributor"), http.MethodPost, "/studio/templates/"+item.ID+"/draft", nil)
	if w.Code != 403 {
		t.Fatal("contributor created an unassigned issue", w.Code)
	}
}

func TestPublicationTemplatesAPI(t *testing.T) {
	store := NewMemoryStore()
	server, _ := newAPITestServer(t, store)
	template := defaultPublicationTemplate()
	body, _ := json.Marshal(map[string]any{"name": "Monday issue", "description": "Weekly", "content": template.Content})
	w := apiTestRequest(t, server, "reporter", "POST", "/api/v1/templates", string(body), "")
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct{ Data PublicationTemplate }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	saved := result.Data
	path := "/api/v1/templates/" + saved.ID
	for _, token := range []string{"other", "read-only", "contributor"} {
		w = apiTestRequest(t, server, token, "PATCH", path, `{"name":"Changed","version":1}`, "")
		if w.Code != 403 {
			t.Fatal("unauthorized template change", token, w.Code, w.Body.String())
		}
	}
	w = apiTestRequest(t, server, "reporter", "PATCH", path, `{"name":"Renamed","version":1}`, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	loaded, _ := store.PublicationTemplate(context.Background(), saved.ID)
	if loaded.Content.Markdown != saved.Content.Markdown || loaded.Description != "Weekly" {
		t.Fatal("PATCH cleared omitted settings")
	}
	if w = apiTestRequest(t, server, "editor", "PATCH", path, `{"archived":true,"version":1}`, ""); w.Code != 412 {
		t.Fatal("stale template mutation", w.Code)
	}
	w = apiTestRequest(t, server, "other", "POST", path+"/draft", `{}`, "")
	draft := apiTestData(t, w, 201)
	publication, _ := store.GetByID(context.Background(), draft.ID)
	if publication.Status != StatusDraft || publication.Authors[0].PersonID != "other" || publication.PublishAt != nil {
		t.Fatal("template issue was not a fresh draft")
	}
	if w = apiTestRequest(t, server, "editor", "PATCH", path, `{"archived":true,"version":2}`, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = apiTestRequest(t, server, "reporter", "POST", path+"/draft", `{}`, ""); w.Code != 404 {
		t.Fatal("archived template used", w.Code)
	}
	if w = apiTestRequest(t, server, "reporter", "POST", "/api/v1/templates", `{"name":"Injected","content":{"publish_at":"2099-01-01T00:00:00Z"}}`, ""); w.Code != 400 {
		t.Fatal("unsupported state accepted", w.Code)
	}
}
