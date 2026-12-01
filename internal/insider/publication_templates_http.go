package insider

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type templatePage struct {
	Items     []*PublicationTemplate
	Template  *PublicationTemplate
	CanManage bool
}

func defaultPublicationTemplate() *PublicationTemplate {
	return &PublicationTemplate{Content: TemplateContent{Title: "Monday newsletter — [date]", Markdown: "## This week\n\n[Write your introduction.]\n\n## The main story\n\n[Add the week's reporting.]\n\n## Worth your time\n\n- [Link and a short explanation.]\n\n## Coming up\n\n[What readers should watch next.]", Kind: KindArticle, Series: SeriesLastWeekInBitcoin, Access: AccessPublic, Destinations: []Destination{DestinationWeb, DestinationEmail}, EmailStreams: []string{SeriesLastWeekInBitcoin.NewsletterStream()}}}
}

func (server *Server) templatesPage(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	page := &templatePage{}
	if id := r.PathValue("id"); id != "" {
		if id == "new" {
			page.Template = defaultPublicationTemplate()
			page.CanManage = true
		} else {
			var err error
			page.Template, err = server.store.PublicationTemplate(r.Context(), id)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			page.CanManage = page.Template.CanManage(user)
		}
	} else {
		var err error
		page.Items, err = server.store.PublicationTemplates(r.Context())
		if err != nil {
			server.internalError(w, err)
			return
		}
	}
	server.render(w, r, "publication_templates.tmpl", pageData{Title: "Templates", User: user, TemplatePage: page, Notice: r.URL.Query().Get("notice")})
}

func (server *Server) saveTemplateForm(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	t := defaultPublicationTemplate()
	expected := int64(0)
	if id := r.PathValue("id"); id != "" {
		var err error
		t, err = server.store.PublicationTemplate(r.Context(), id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		expected, err = strconv.ParseInt(r.FormValue("template_version"), 10, 64)
		if err != nil {
			http.Error(w, "reload the template before saving", 409)
			return
		}
	}
	t.Name, t.Description = r.FormValue("template_name"), r.FormValue("template_description")
	if r.FormValue("action") == "archive" {
		t.Archived = true
	} else if r.FormValue("action") == "restore" {
		t.Archived = false
	} else {
		t.Content.Title, t.Content.Subtitle, t.Content.Markdown = r.FormValue("title"), r.FormValue("dek"), r.FormValue("markdown")
		if r.Form.Has("series") {
			t.Content.Series = PublicationSeries(r.FormValue("series"))
		}
	}
	if err := t.Validate(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := server.store.SavePublicationTemplate(r.Context(), t, user, expected); err != nil {
		server.editorialSaveError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/templates/"+t.ID+"?notice="+url.QueryEscape("Template saved."), 303)
}

func (server *Server) saveEditorAsTemplate(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	var existing *Publication
	if id := r.FormValue("source_publication_id"); id != "" {
		var err error
		existing, err = server.store.GetByID(r.Context(), id)
		if err != nil || !user.CanViewPublication(existing) {
			http.NotFound(w, r)
			return
		}
		expected, err := time.Parse(time.RFC3339Nano, r.FormValue("version"))
		if err != nil || !expected.Equal(existing.UpdatedAt) {
			server.editorialSaveError(w, ErrEditorialConflict)
			return
		}
		existing = publicationForEditing(existing)
	}
	p, err := server.publicationFieldsFromForm(r, existing, user)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	t := &PublicationTemplate{Name: r.FormValue("template_name"), Description: r.FormValue("template_description"), Content: templateContent(p)}
	if err = t.Validate(); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err = server.store.SavePublicationTemplate(r.Context(), t, user, 0); err != nil {
		server.editorialSaveError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/templates/"+t.ID+"?notice="+url.QueryEscape("Template saved. Start a new issue whenever you are ready."), 303)
}

func (server *Server) newTemplateDraft(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", 400)
		return
	}
	t, err := server.store.PublicationTemplate(r.Context(), r.PathValue("id"))
	if err != nil || t.Archived {
		http.NotFound(w, r)
		return
	}
	p := t.Content.Draft(user)
	p.Slug = slugify(p.Title) + "-" + randomID()
	if err = server.store.SaveEditorial(r.Context(), p, user, time.Time{}); err != nil {
		server.editorialSaveError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/articles/"+p.ID+"/edit?notice="+url.QueryEscape("New draft from "+t.Name+". Fill in this week's details."), 303)
}

func (server *Server) apiTemplates(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.CanReport() {
		server.apiStoredError(w, ErrEditorialForbidden)
		return
	}
	if r.Method == http.MethodGet {
		if id := r.PathValue("id"); id != "" {
			t, err := server.store.PublicationTemplate(r.Context(), id)
			if err != nil {
				server.apiStoredError(w, err)
				return
			}
			apiJSON(w, 200, t)
		} else {
			items, err := server.store.PublicationTemplates(r.Context())
			if err != nil {
				server.apiStoredError(w, err)
				return
			}
			apiJSON(w, 200, items)
		}
		return
	}
	if strings.HasSuffix(r.URL.Path, "/draft") {
		t, err := server.store.PublicationTemplate(r.Context(), r.PathValue("id"))
		if err != nil || t.Archived {
			server.apiStoredError(w, ErrNotFound)
			return
		}
		p := t.Content.Draft(user)
		p.Slug = slugify(p.Title) + "-" + randomID()
		if err = server.store.SaveEditorial(r.Context(), p, user, time.Time{}); err != nil {
			server.apiStoredError(w, err)
			return
		}
		server.apiPublicationJSON(w, 201, p, user)
		return
	}
	var request struct {
		Name        *string          `json:"name"`
		Description *string          `json:"description"`
		Content     *TemplateContent `json:"content"`
		Version     int64            `json:"version"`
		Archived    *bool            `json:"archived"`
	}
	if !apiDecode(w, r, &request) {
		return
	}
	t := new(PublicationTemplate)
	if id := r.PathValue("id"); id != "" {
		var err error
		t, err = server.store.PublicationTemplate(r.Context(), id)
		if err != nil {
			server.apiStoredError(w, err)
			return
		}
	}
	if request.Name != nil {
		t.Name = *request.Name
	}
	if request.Description != nil {
		t.Description = *request.Description
	}
	if request.Content != nil {
		t.Content = *request.Content
	}
	if request.Archived != nil {
		t.Archived = *request.Archived
	}
	if t.ID != "" && request.Version < 1 {
		apiInvalid(w, errors.New("version is required when updating a template"))
		return
	}
	if err := t.Validate(); err != nil {
		apiInvalid(w, err)
		return
	}
	if err := server.store.SavePublicationTemplate(r.Context(), t, user, request.Version); err != nil {
		server.apiStoredError(w, err)
		return
	}
	status := 200
	if r.Method == http.MethodPost {
		status = 201
	}
	apiJSON(w, status, t)
}
