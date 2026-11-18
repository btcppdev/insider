package insider

import (
	"net/http"
	"net/url"
	"strings"
)

func (server *Server) sendEmailTest(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil || !validTipID(strings.TrimSpace(r.FormValue("request_id"))) {
		http.Error(w, "invalid test request", http.StatusBadRequest)
		return
	}
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil || publication == nil {
		http.NotFound(w, r)
		return
	}
	if strings.TrimSpace(user.Email) == "" {
		http.Error(w, "Your bitcoin++ account needs a verified primary email.", http.StatusUnprocessableEntity)
		return
	}
	publication = publicationForEditing(publication)
	recommendations, _ := Recommend(r.Context(), server.store, publication, 3)
	markup, err := RenderEmail(publication, recommendations, server.config.BaseURL, "", strings.TrimRight(server.config.BaseURL, "/")+"/account")
	if err != nil {
		server.internalError(w, err)
		return
	}
	subject := strings.TrimSpace(publication.EmailSubject)
	if subject == "" {
		subject = publication.Title
	}
	requestBody := transactionalEmailRequest{
		PersonID: user.PersonID, SchemaVersion: 1, Kind: "insider.editorial_test",
		IdempotencyKey: "insider-editorial-test:" + publication.ID + ":" + strings.TrimSpace(r.FormValue("request_id")),
		Subject:        "[TEST] " + subject,
		Text: "TEST EMAIL — only you received this copy.\n\n" + WithoutEditorPreviewBreak(publication.Markdown) +
			"\n\nSaved draft: " + strings.TrimRight(server.config.BaseURL, "/") + "/studio/articles/" + publication.ID + "/edit",
		HTML: markup,
	}
	requestBody.Recipient.Email = user.Email
	if err := server.enqueueTransactionalEmail(r.Context(), requestBody); err != nil {
		server.logger.Printf("send editorial test email: %v", err)
		http.Redirect(w, r, "/studio/articles/"+url.PathEscape(publication.ID)+"/edit?notice="+url.QueryEscape("The test email could not be queued."), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/studio/articles/"+url.PathEscape(publication.ID)+"/edit?notice="+url.QueryEscape("Test email queued for "+user.Email+"."), http.StatusSeeOther)
}
