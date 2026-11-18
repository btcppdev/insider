package insider

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type storyPatch struct {
	Title      *string `json:"title"`
	Brief      *string `json:"brief"`
	Notes      *string `json:"notes"`
	Assignee   *string `json:"assignee"`
	AssigneeID *string `json:"assignee_id"`
	DueDate    *string `json:"due_date"`
	Stage      *string `json:"stage"`
	Archived   *bool   `json:"archived"`
}

func (p *storyPatch) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return errors.New("changes must be an object")
	}
	for name, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return errors.New(name + " cannot be null; use an empty string to clear it")
		}
	}
	type plain storyPatch
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode((*plain)(p))
}

func (patch storyPatch) apply(c *StoryCard) {
	for _, pair := range []struct {
		value  *string
		target *string
	}{{patch.Title, &c.Title}, {patch.Brief, &c.Brief}, {patch.Notes, &c.Notes}, {patch.Assignee, &c.Assignee}, {patch.AssigneeID, &c.AssigneeID}, {patch.DueDate, &c.DueDate}, {patch.Stage, &c.Stage}} {
		if pair.value != nil {
			*pair.target = strings.TrimSpace(*pair.value)
		}
	}
	if patch.Assignee != nil && patch.AssigneeID == nil {
		c.AssigneeID = ""
	}
	if patch.Archived != nil {
		c.Archived = *patch.Archived
	}
	if c.Publication == nil && patch.Assignee != nil && patch.Stage == nil {
		if c.Assignee == "" {
			c.Stage = "idea"
		} else {
			c.Stage = "assigned"
		}
	}
}

type storyAPIView struct {
	*StoryCard
	ETag  string            `json:"etag"`
	Links map[string]string `json:"links"`
}

func storyView(c *StoryCard) storyAPIView {
	v := storyAPIView{StoryCard: c, ETag: c.ETag(), Links: map[string]string{"self": "/api/v1/stories/" + c.ID, "studio": "/studio/board/" + c.ID}}
	if c.Publication != nil {
		v.Links["publication"] = "/api/v1/publications/" + c.Publication.ID
		v.Links["editor"] = "/studio/articles/" + c.Publication.ID + "/edit"
	}
	return v
}

func apiStoryJSON(w http.ResponseWriter, status int, c *StoryCard) {
	w.Header().Set("ETag", c.ETag())
	apiJSON(w, status, storyView(c))
}

func (server *Server) storyAPIError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrStoryConflict):
		apiError(w, 412, "version_conflict", err.Error())
	case errors.Is(err, ErrStoryTransition), errors.Is(err, ErrStoryLinked), errors.Is(err, ErrStoryArchived):
		apiError(w, 409, "story_conflict", err.Error())
	case errors.Is(err, ErrNotFound):
		apiError(w, 404, "not_found", "Story not found.")
	case errors.Is(err, ErrEditorialForbidden):
		apiError(w, 403, "forbidden", "An Insider reporter or editor role is required.")
	default:
		server.logger.Printf("story board: %v", err)
		apiError(w, 500, "internal_error", "Unable to save the story.")
	}
}

func (server *Server) apiStory(w http.ResponseWriter, r *http.Request) *StoryCard {
	c, err := server.store.Story(r.Context(), r.PathValue("id"))
	if err != nil {
		server.storyAPIError(w, err)
		return nil
	}
	return c
}

func storyVersion(w http.ResponseWriter, r *http.Request, c *StoryCard) bool {
	if r.Header.Get("If-Match") == "" {
		apiError(w, 428, "version_required", "Send the story's ETag in If-Match.")
		return false
	}
	if r.Header.Get("If-Match") != c.ETag() {
		apiError(w, 412, "version_conflict", ErrStoryConflict.Error())
		return false
	}
	return true
}

func (server *Server) apiGetStory(w http.ResponseWriter, r *http.Request, user *User) {
	if c := server.apiStory(w, r); c != nil {
		apiStoryJSON(w, 200, c)
	}
}

func (server *Server) apiCreateStory(w http.ResponseWriter, r *http.Request, user *User) {
	var patch storyPatch
	if !apiDecode(w, r, &patch) {
		return
	}
	c := &StoryCard{Stage: "idea"}
	patch.apply(c)
	if err := c.Validate(); err != nil {
		apiInvalid(w, err)
		return
	}
	if err := server.store.SaveStory(r.Context(), c, user, ""); err != nil {
		server.storyAPIError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/stories/"+c.ID)
	apiStoryJSON(w, 201, c)
}

func (server *Server) apiUpdateStory(w http.ResponseWriter, r *http.Request, user *User) {
	c := server.apiStory(w, r)
	if c == nil || !storyVersion(w, r, c) {
		return
	}
	var patch storyPatch
	if !apiDecode(w, r, &patch) {
		return
	}
	if c.Publication != nil && patch.Stage != nil && *patch.Stage != c.Stage {
		server.storyAPIError(w, ErrStoryTransition)
		return
	}
	patch.apply(c)
	if err := c.Validate(); err != nil {
		apiInvalid(w, err)
		return
	}
	if err := server.store.SaveStory(r.Context(), c, user, r.Header.Get("If-Match")); err != nil {
		server.storyAPIError(w, err)
		return
	}
	apiStoryJSON(w, 200, c)
}

func (server *Server) apiCreateStoryDraft(w http.ResponseWriter, r *http.Request, user *User) {
	c := server.apiStory(w, r)
	if c == nil || !storyVersion(w, r, c) {
		return
	}
	var body struct{}
	if !apiDecode(w, r, &body) {
		return
	}
	c, err := server.store.CreateStoryDraft(r.Context(), c.ID, user, r.Header.Get("If-Match"))
	if err != nil {
		server.storyAPIError(w, err)
		return
	}
	w.Header().Set("Location", "/api/v1/publications/"+c.Publication.ID)
	apiStoryJSON(w, 201, c)
}

func storyStageValid(stage string) bool {
	switch stage {
	case "", "idea", "assigned", "draft", "in_review", "scheduled", "published":
		return true
	}
	return false
}

func storyMatches(c *StoryCard, q url.Values, user *User) bool {
	if q.Get("archived") != "all" && c.Archived != (q.Get("archived") == "true") {
		return false
	}
	if stage := q.Get("stage"); stage != "" && stage != c.Stage {
		return false
	}
	if assignee := q.Get("assignee"); assignee != "" {
		if assignee == "me" {
			if c.AssigneeID != user.PersonID && !strings.EqualFold(c.Assignee, user.Name) {
				return false
			}
		} else if !strings.EqualFold(c.Assignee, assignee) && c.AssigneeID != assignee {
			return false
		}
	}
	title := c.Title
	if c.Publication != nil {
		title += " " + c.Publication.Title
	}
	return strings.Contains(strings.ToLower(title+" "+c.Brief+" "+c.Notes+" "+c.Assignee), strings.ToLower(strings.TrimSpace(q.Get("q"))))
}

func (server *Server) apiListStories(w http.ResponseWriter, r *http.Request, user *User) {
	q := r.URL.Query()
	for key := range q {
		switch key {
		case "stage", "assignee", "archived", "q", "limit", "cursor":
		default:
			apiError(w, 400, "invalid_filter", "Unknown story filter: "+key)
			return
		}
	}
	if !storyStageValid(q.Get("stage")) || (q.Get("archived") != "" && q.Get("archived") != "true" && q.Get("archived") != "false" && q.Get("archived") != "all") || len(q.Get("q")) > 500 {
		apiError(w, 400, "invalid_filter", "Invalid stage, archived filter or search term.")
		return
	}
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		var err error
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 100 {
			apiError(w, 400, "invalid_filter", "limit must be between 1 and 100.")
			return
		}
	}
	items, err := server.store.Stories(r.Context())
	if err != nil {
		server.storyAPIError(w, err)
		return
	}
	cursor := ""
	if raw := q.Get("cursor"); raw != "" {
		value, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil || len(value) > 200 {
			apiError(w, 400, "invalid_cursor", "Invalid story cursor.")
			return
		}
		cursor = string(value)
	}
	start := cursor == ""
	found := start
	selected := []storyAPIView{}
	for _, c := range items {
		if !start {
			if c.ID == cursor {
				start, found = true, true
			}
			continue
		}
		if storyMatches(c, q, user) {
			selected = append(selected, storyView(c))
			if len(selected) > limit {
				break
			}
		}
	}
	if !found {
		apiError(w, 400, "invalid_cursor", "Story cursor was not found.")
		return
	}
	next := ""
	if len(selected) > limit {
		selected = selected[:limit]
		q.Set("cursor", base64.RawURLEncoding.EncodeToString([]byte(selected[len(selected)-1].ID)))
		next = "/api/v1/stories?" + q.Encode()
	}
	apiJSON(w, 200, map[string]any{"items": selected, "next": next})
}
