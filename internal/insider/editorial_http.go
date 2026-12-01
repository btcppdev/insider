package insider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func (server *Server) withPublicationAccess(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := server.requireWriter(w, r)
		if user == nil {
			return
		}
		publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
		if err != nil || !user.CanViewPublication(publication) {
			http.NotFound(w, r)
			return
		}
		next(w, r)
	}
}

func (server *Server) requireReporter(w http.ResponseWriter, r *http.Request) *User {
	user := server.requireWriter(w, r)
	if user != nil && !user.CanReport() {
		http.Error(w, "Reporter access required to create posts.", http.StatusForbidden)
		return nil
	}
	return user
}

func (server *Server) requireEditingContext(w http.ResponseWriter, r *http.Request) *User {
	user := server.requireWriter(w, r)
	if user == nil || user.CanReport() {
		return user
	}
	id := strings.TrimSpace(r.Header.Get("X-Insider-Publication"))
	publication, err := server.store.GetByID(r.Context(), id)
	if id == "" || err != nil || !user.CanViewPublication(publication) {
		http.Error(w, "An assigned post is required.", http.StatusForbidden)
		return nil
	}
	return user
}

func (server *Server) editorialSaveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrEditorialForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, ErrEditorialConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		server.internalError(w, err)
	}
}

func (server *Server) contributorDirectory(ctx context.Context) ([]Author, error) {
	if server.config.DemoMode {
		return []Author{{PersonID: "demo-contributor", Name: "Demo Contributor"}}, nil
	}
	if server.config.CommerceToken == "" {
		return nil, errors.New("contributor directory is not configured")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(server.config.BitcoinPlusPlus, "/")+"/api/internal/insider/contributors", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+server.config.CommerceToken)
	response, err := server.httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("contributor directory: %s", response.Status)
	}
	var people []struct {
		PersonID string `json:"person_id"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&people); err != nil {
		return nil, err
	}
	result := make([]Author, 0, len(people))
	for _, person := range people {
		if person.PersonID != "" && person.Name != "" {
			result = append(result, Author{PersonID: person.PersonID, Name: person.Name})
		}
	}
	return result, nil
}

func (server *Server) applyContributorAssignments(r *http.Request, publication *Publication, user *User) error {
	if r.FormValue("contributors_present") == "" {
		return nil
	}
	if !user.CanAssignContributors(publication) {
		return ErrEditorialForbidden
	}
	ids := r.Form["contributors"]
	if len(ids) > 100 {
		return errors.New("a post can have at most 100 contributors")
	}
	if len(ids) == 0 {
		publication.Contributors = nil
		return nil
	}
	people, err := server.contributorDirectory(r.Context())
	if err != nil {
		return errors.New("could not verify contributors; try again")
	}
	known := map[string]Author{}
	for _, person := range people {
		known[person.PersonID] = person
	}
	// Retain an existing assignment even if their global role was removed;
	// the assignment alone never grants Studio access.
	for _, person := range publication.Contributors {
		if _, ok := known[person.PersonID]; !ok {
			known[person.PersonID] = person
		}
	}
	assigned := make([]Author, 0, len(ids))
	seen := map[string]bool{}
	for _, id := range ids {
		person, ok := known[id]
		if !ok {
			return errors.New("choose contributors from the bitcoin++ directory")
		}
		if !seen[id] {
			assigned = append(assigned, person)
			seen[id] = true
		}
	}
	publication.Contributors = assigned
	return nil
}

func (server *Server) reviewRevision(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !user.CanEditPublication(publication) {
		http.Error(w, "Only the original author or an editor can approve changes.", http.StatusForbidden)
		return
	}
	if publication.PendingRevision == nil {
		http.Error(w, "There are no pending changes.", http.StatusConflict)
		return
	}
	expected, err := time.Parse(time.RFC3339Nano, r.FormValue("version"))
	if err != nil || !expected.Equal(publication.UpdatedAt) {
		server.editorialSaveError(w, ErrEditorialConflict)
		return
	}
	message := "Pending changes discarded."
	switch r.FormValue("action") {
	case "approve":
		revision := publicationForEditing(publication)
		revision.Status = publication.Status
		if revision.Status == StatusScheduled {
			revision.Status = StatusReview
		}
		publication = revision
		if publication.Status == StatusPublished {
			if err := publication.ValidatePublicationPolicy(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		campaign, err := server.store.OpenAccessCampaign(r.Context(), publication.ID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			server.internalError(w, err)
			return
		}
		if campaign != nil && ((campaign.State == OpenAccessFunding && (publication.Access != AccessMembers || publication.PublicAt != nil)) || (campaign.State == OpenAccessUnlocked && publication.Access != AccessPublic)) {
			http.Error(w, "The revision conflicts with the post's open-access campaign.", http.StatusConflict)
			return
		}
		message = "Changes approved."
		if publication.Status == StatusReview {
			message += " Review the schedule and Nostr approval before scheduling again."
		}
	case "discard":
	default:
		http.Error(w, "invalid review action", http.StatusBadRequest)
		return
	}
	publication.PendingRevision, publication.RevisionAuthor, publication.ReviewNote, publication.RevisionAuthorID = nil, "", "", ""
	if err := server.store.SaveEditorial(r.Context(), publication, user, expected); err != nil {
		server.editorialSaveError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape(message), http.StatusSeeOther)
}
