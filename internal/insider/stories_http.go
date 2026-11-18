package insider

import (
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type storyColumn struct {
	ID, Name string
	Cards    []*StoryCard
}
type storyBoardPage struct {
	Columns                   []storyColumn
	Query, Assignee, Archived string
	Total                     int
	People                    []string
}

func storyColumns() []storyColumn {
	return []storyColumn{{ID: "idea", Name: "Ideas"}, {ID: "assigned", Name: "Assigned"}, {ID: "draft", Name: "Drafting"}, {ID: "in_review", Name: "In review"}, {ID: "scheduled", Name: "Scheduled"}, {ID: "published", Name: "Published"}}
}

func (server *Server) storyBoard(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	items, err := server.store.Stories(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	q := r.URL.Query()
	if len(q.Get("q")) > 500 || !storyStageValid(q.Get("stage")) {
		http.Error(w, "Invalid story filter.", 400)
		return
	}
	page := &storyBoardPage{Columns: storyColumns(), Query: q.Get("q"), Assignee: q.Get("assignee"), Archived: q.Get("archived")}
	people := map[string]bool{user.Name: true}
	for _, c := range items {
		if c.Assignee != "" {
			people[c.Assignee] = true
		}
		if !storyMatches(c, q, user) {
			continue
		}
		page.Total++
		for i := range page.Columns {
			if page.Columns[i].ID == c.Stage {
				page.Columns[i].Cards = append(page.Columns[i].Cards, c)
			}
		}
	}
	for person := range people {
		page.People = append(page.People, person)
	}
	sort.Strings(page.People)
	for _, col := range page.Columns {
		sort.SliceStable(col.Cards, func(i, j int) bool {
			a, b := col.Cards[i], col.Cards[j]
			if a.DueDate != b.DueDate {
				if a.DueDate == "" {
					return false
				}
				if b.DueDate == "" {
					return true
				}
				return a.DueDate < b.DueDate
			}
			return a.UpdatedAt.After(b.UpdatedAt)
		})
	}
	server.render(w, r, "board.tmpl", pageData{Title: "Story board · Insider Studio", User: user, StoryBoard: page, Notice: q.Get("notice")})
}

func (server *Server) storyDetails(w http.ResponseWriter, r *http.Request) {
	user := server.requireReporter(w, r)
	if user == nil {
		return
	}
	c := &StoryCard{Stage: "idea"}
	if id := r.PathValue("id"); id != "" {
		var err error
		c, err = server.store.Story(r.Context(), id)
		if err != nil {
			server.storyHTTPError(w, err)
			return
		}
	}
	server.renderStoryDetails(w, r, user, c, "")
}

func (server *Server) renderStoryDetails(w http.ResponseWriter, r *http.Request, user *User, c *StoryCard, message string) {
	items, err := server.store.Stories(r.Context())
	if err != nil {
		server.internalError(w, err)
		return
	}
	people := map[string]bool{user.Name: true}
	for _, item := range items {
		if item.Assignee != "" {
			people[item.Assignee] = true
		}
	}
	page := &storyBoardPage{}
	for name := range people {
		page.People = append(page.People, name)
	}
	sort.Strings(page.People)
	title := "New story idea"
	if c.ID != "" {
		title = c.Title
	}
	server.render(w, r, "story.tmpl", pageData{Title: title + " · Story board", User: user, Story: c, StoryBoard: page, FormError: message, Notice: r.URL.Query().Get("notice")})
}

func (server *Server) storyHTTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, "Story not found.", 404)
	case errors.Is(err, ErrStoryConflict), errors.Is(err, ErrStoryTransition), errors.Is(err, ErrStoryLinked), errors.Is(err, ErrStoryArchived):
		http.Error(w, err.Error(), 409)
	case errors.Is(err, ErrEditorialForbidden):
		http.Error(w, "Reporter or editor access required.", 403)
	default:
		server.internalError(w, err)
	}
}

func (server *Server) storyFormUser(w http.ResponseWriter, r *http.Request) *User {
	user := server.requireReporter(w, r)
	if user == nil {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	if !server.validCSRF(r) {
		http.Error(w, "Invalid CSRF token.", 400)
		return nil
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid story form.", 400)
		return nil
	}
	return user
}

func (server *Server) saveStoryForm(w http.ResponseWriter, r *http.Request) {
	user := server.storyFormUser(w, r)
	if user == nil {
		return
	}
	c := &StoryCard{Stage: "idea"}
	if id := r.PathValue("id"); id != "" {
		var err error
		c, err = server.store.Story(r.Context(), id)
		if err != nil {
			server.storyHTTPError(w, err)
			return
		}
		if r.PostForm.Get("version") != c.ETag() {
			server.storyHTTPError(w, ErrStoryConflict)
			return
		}
	}
	c.Title, c.Brief, c.Notes = r.PostForm.Get("title"), r.PostForm.Get("brief"), r.PostForm.Get("notes")
	assignee := strings.TrimSpace(r.PostForm.Get("assignee"))
	if assignee != c.Assignee {
		c.AssigneeID = ""
	}
	c.Assignee = assignee
	if assignee == user.Name {
		c.AssigneeID = user.PersonID
	}
	c.DueDate, c.Archived = r.PostForm.Get("due_date"), r.PostForm.Get("archived") == "1"
	if c.Publication == nil {
		c.Stage = r.PostForm.Get("stage")
		if c.Stage == "" {
			c.Stage = "idea"
		}
		if c.Stage == "idea" && c.ID == "" && c.Assignee != "" {
			c.Stage = "assigned"
		}
	}
	if err := c.Validate(); err != nil {
		server.renderStoryDetails(w, r, user, c, err.Error())
		return
	}
	if err := server.store.SaveStory(r.Context(), c, user, r.PostForm.Get("version")); err != nil {
		server.storyHTTPError(w, err)
		return
	}
	if r.PostForm.Get("return_board") == "1" {
		http.Redirect(w, r, "/studio/board?notice="+url.QueryEscape("Story added."), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/studio/board/"+c.ID+"?notice="+url.QueryEscape("Story saved."), http.StatusSeeOther)
}

func (server *Server) createStoryDraftForm(w http.ResponseWriter, r *http.Request) {
	user := server.storyFormUser(w, r)
	if user == nil {
		return
	}
	c, err := server.store.CreateStoryDraft(r.Context(), r.PathValue("id"), user, r.PostForm.Get("version"))
	if err != nil {
		server.storyHTTPError(w, err)
		return
	}
	http.Redirect(w, r, "/studio/articles/"+c.Publication.ID+"/edit?notice="+url.QueryEscape("Draft created. Its progress is tracked on the story board."), http.StatusSeeOther)
}

func (server *Server) moveStoryForm(w http.ResponseWriter, r *http.Request) {
	user := server.storyFormUser(w, r)
	if user == nil {
		return
	}
	c, err := server.store.Story(r.Context(), r.PathValue("id"))
	if err != nil {
		server.storyHTTPError(w, err)
		return
	}
	if c.Publication != nil {
		server.storyHTTPError(w, ErrStoryTransition)
		return
	}
	c.Stage = r.PostForm.Get("stage")
	if err := c.Validate(); err != nil {
		http.Error(w, err.Error(), 422)
		return
	}
	if err := server.store.SaveStory(r.Context(), c, user, r.PostForm.Get("version")); err != nil {
		server.storyHTTPError(w, err)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		apiStoryJSON(w, 200, c)
		return
	}
	http.Redirect(w, r, "/studio/board", http.StatusSeeOther)
}

func storyDeadline(c *StoryCard) string {
	if c.DueDate == "" {
		return ""
	}
	date, err := time.Parse("2006-01-02", c.DueDate)
	if err != nil {
		return ""
	}
	return date.Format("Jan 2, 2006")
}
