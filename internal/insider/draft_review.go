package insider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

var ErrDraftReviewConflict = errors.New("the draft changed in the same passage; update your suggestion before applying it")
var ErrDraftReviewState = errors.New("suggestions and restores can be applied only to an in-progress draft")

type DraftContent struct {
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Markdown string `json:"markdown"`
}

func draftContent(p *Publication) DraftContent {
	return (DraftContent{p.Title, p.Dek, p.Markdown}).normalized()
}
func (c DraftContent) normalized() DraftContent {
	c.Title = strings.ReplaceAll(c.Title, "\r\n", "\n")
	c.Subtitle = strings.ReplaceAll(c.Subtitle, "\r\n", "\n")
	c.Markdown = strings.ReplaceAll(c.Markdown, "\r\n", "\n")
	return c
}
func (c DraftContent) apply(p *Publication) {
	p.Title, p.Dek, p.Markdown = c.Title, c.Subtitle, c.Markdown
	p.HTML = string(RenderMarkdown(c.Markdown))
}
func (c DraftContent) hash() string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func (c DraftContent) field(name string) string {
	switch name {
	case "title":
		return c.Title
	case "subtitle":
		return c.Subtitle
	default:
		return c.Markdown
	}
}
func (c DraftContent) valid() bool {
	return strings.TrimSpace(c.Title) != "" && len(c.Title) <= 1000 && len(c.Subtitle) <= 10000 && len(c.Markdown) <= 512<<10
}

type ReviewActor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func reviewActor(u *User) ReviewActor { return ReviewActor{u.PersonID, u.Name} }

type DraftVersion struct {
	ID           string       `json:"id"`
	Content      DraftContent `json:"content"`
	Actor        ReviewActor  `json:"actor"`
	Action       string       `json:"action"`
	SuggestionID string       `json:"suggestion_id,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
}
type DraftSuggestion struct {
	ID        string       `json:"id"`
	Author    ReviewActor  `json:"author"`
	Base      DraftContent `json:"base"`
	Proposed  DraftContent `json:"proposed"`
	Note      string       `json:"note"`
	State     string       `json:"state"`
	Version   int64        `json:"version"`
	Reviewer  ReviewActor  `json:"reviewer"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}
type DraftComment struct {
	ID           string      `json:"id"`
	ThreadID     string      `json:"thread_id"`
	SuggestionID string      `json:"suggestion_id,omitempty"`
	Author       ReviewActor `json:"author"`
	Body         string      `json:"body"`
	Field        string      `json:"field,omitempty"`
	Quote        string      `json:"quote,omitempty"`
	ContentHash  string      `json:"content_hash,omitempty"`
	Resolved     bool        `json:"resolved"`
	ResolvedBy   ReviewActor `json:"resolved_by"`
	CreatedAt    time.Time   `json:"created_at"`
}
type DraftReview struct {
	Versions    []*DraftVersion    `json:"versions"`
	Suggestions []*DraftSuggestion `json:"suggestions"`
	Comments    []*DraftComment    `json:"comments"`
}
type DraftReviewCommand struct {
	Action             string       `json:"action"`
	ID                 string       `json:"id,omitempty"`
	Version            int64        `json:"version,omitempty"`
	PublicationVersion time.Time    `json:"publication_version,omitempty"`
	Content            DraftContent `json:"content"`
	Note               string       `json:"note,omitempty"`
	Body               string       `json:"body,omitempty"`
	ThreadID           string       `json:"thread_id,omitempty"`
	SuggestionID       string       `json:"suggestion_id,omitempty"`
	Field              string       `json:"field,omitempty"`
	Quote              string       `json:"quote,omitempty"`
}

func cloneDraftReview(s *DraftReview) *DraftReview {
	if s == nil {
		return &DraftReview{Versions: []*DraftVersion{}, Suggestions: []*DraftSuggestion{}, Comments: []*DraftComment{}}
	}
	body, _ := json.Marshal(s)
	copy := new(DraftReview)
	_ = json.Unmarshal(body, copy)
	return copy
}
func (s *DraftReview) record(p *Publication, user *User, action, suggestion string) {
	c := draftContent(p)
	if len(s.Versions) > 0 && s.Versions[len(s.Versions)-1].Content == c {
		return
	}
	actor := ReviewActor{Name: "Earlier draft"}
	if user != nil {
		actor = reviewActor(user)
	}
	s.Versions = append(s.Versions, &DraftVersion{ID: randomUUID(), Content: c, Actor: actor, Action: action, SuggestionID: suggestion, CreatedAt: time.Now().UTC()})
}
func (s *DraftReview) suggestion(id string) *DraftSuggestion {
	for _, v := range s.Suggestions {
		if v.ID == id {
			return v
		}
	}
	return nil
}
func (s *DraftReview) comment(id string) *DraftComment {
	for _, v := range s.Comments {
		if v.ID == id {
			return v
		}
	}
	return nil
}
func reviewableDraft(p *Publication) bool {
	return (p.Status == StatusDraft || p.Status == StatusReview || p.Status == StatusScheduled) && p.PendingRevision == nil && p.Kind != KindDigest
}

// Mutate a cloned review state while holding the publication lock. A rejected
// operation never reaches storage; comments/suggestions do not bump the draft's
// version or invalidate someone else's open editor.
func applyDraftReview(p *Publication, s *DraftReview, user *User, cmd DraftReviewCommand) (bool, error) {
	if user == nil || !user.CanViewPublication(p) || p.Kind == KindDigest {
		return false, ErrEditorialForbidden
	}
	cmd.Content = cmd.Content.normalized()
	now := time.Now().UTC()
	if len(cmd.Note) > 4000 || len(cmd.Body) > 10000 || len(cmd.Quote) > 4000 {
		return false, errors.New("review text is too long")
	}
	switch cmd.Action {
	case "suggest":
		if !reviewableDraft(p) {
			return false, ErrDraftReviewState
		}
		if !p.UpdatedAt.Equal(cmd.PublicationVersion) {
			return false, ErrEditorialConflict
		}
		if !cmd.Content.valid() {
			return false, errors.New("a suggestion needs a headline and a body of at most 512 KiB")
		}
		if cmd.Content == draftContent(p) {
			return false, errors.New("make a change before submitting a suggestion")
		}
		s.record(p, nil, "Starting version", "")
		s.Suggestions = append(s.Suggestions, &DraftSuggestion{ID: randomUUID(), Author: reviewActor(user), Base: draftContent(p), Proposed: cmd.Content, Note: strings.TrimSpace(cmd.Note), State: "open", Version: 1, CreatedAt: now, UpdatedAt: now})
	case "update_suggestion", "rebase_suggestion":
		v := s.suggestion(cmd.ID)
		if v == nil {
			return false, ErrNotFound
		}
		if v.Author.ID != user.PersonID {
			return false, ErrEditorialForbidden
		}
		if v.State != "open" || v.Version != cmd.Version {
			return false, ErrEditorialConflict
		}
		if !cmd.Content.valid() {
			return false, errors.New("invalid suggested content")
		}
		if cmd.Action == "rebase_suggestion" {
			if !p.UpdatedAt.Equal(cmd.PublicationVersion) {
				return false, ErrEditorialConflict
			}
			v.Base = draftContent(p)
		}
		v.Proposed, v.Note, v.Version, v.UpdatedAt = cmd.Content, strings.TrimSpace(cmd.Note), v.Version+1, now
	case "accept", "reject", "withdraw":
		v := s.suggestion(cmd.ID)
		if v == nil {
			return false, ErrNotFound
		}
		if cmd.Action == "withdraw" {
			if v.Author.ID != user.PersonID {
				return false, ErrEditorialForbidden
			}
		} else if !user.CanSchedule(p) {
			return false, ErrEditorialForbidden
		}
		if v.State != "open" || v.Version != cmd.Version {
			return false, ErrEditorialConflict
		}
		if cmd.Action == "accept" {
			if !reviewableDraft(p) {
				return false, ErrDraftReviewState
			}
			if !p.UpdatedAt.Equal(cmd.PublicationVersion) {
				return false, ErrEditorialConflict
			}
			merged, err := mergeDraftContent(v.Base, v.Proposed, draftContent(p))
			if err != nil {
				return false, err
			}
			s.record(p, nil, "Starting version", "")
			merged.apply(p)
			s.record(p, user, "Applied suggestion", v.ID)
		}
		v.State = map[string]string{"accept": "accepted", "reject": "rejected", "withdraw": "withdrawn"}[cmd.Action]
		v.Reviewer, v.UpdatedAt, v.Version = reviewActor(user), now, v.Version+1
		return cmd.Action == "accept", nil
	case "restore":
		if !user.CanSchedule(p) {
			return false, ErrEditorialForbidden
		}
		if !reviewableDraft(p) {
			return false, ErrDraftReviewState
		}
		if !p.UpdatedAt.Equal(cmd.PublicationVersion) {
			return false, ErrEditorialConflict
		}
		for _, v := range s.Versions {
			if v.ID == cmd.ID {
				s.record(p, nil, "Starting version", "")
				v.Content.apply(p)
				s.record(p, user, "Restored version", "")
				return true, nil
			}
		}
		return false, ErrNotFound
	case "comment":
		if strings.TrimSpace(cmd.Body) == "" {
			return false, errors.New("write a comment first")
		}
		comment := &DraftComment{ID: randomUUID(), Author: reviewActor(user), Body: strings.TrimSpace(cmd.Body), Field: cmd.Field, Quote: cmd.Quote, SuggestionID: cmd.SuggestionID, CreatedAt: now}
		content := draftContent(p)
		if cmd.ThreadID != "" {
			root := s.comment(cmd.ThreadID)
			if root == nil || root.ID != root.ThreadID {
				return false, ErrNotFound
			}
			comment.ThreadID, comment.SuggestionID = root.ID, root.SuggestionID
			comment.Field, comment.Quote = "", ""
		} else {
			if cmd.SuggestionID != "" {
				v := s.suggestion(cmd.SuggestionID)
				if v == nil {
					return false, ErrNotFound
				}
				content = v.Proposed
			}
			if cmd.Field != "" && cmd.Field != "title" && cmd.Field != "subtitle" && cmd.Field != "markdown" {
				return false, errors.New("invalid comment location")
			}
			if cmd.Quote != "" && (cmd.Field == "" || !strings.Contains(content.field(cmd.Field), cmd.Quote)) {
				v := s.suggestion(cmd.SuggestionID)
				if cmd.Field == "" || v == nil || !strings.Contains(v.Base.field(cmd.Field), cmd.Quote) {
					return false, ErrDraftReviewConflict
				}
				content = v.Base
			}
			comment.ThreadID, comment.ContentHash = comment.ID, content.hash()
		}
		s.Comments = append(s.Comments, comment)
	case "resolve", "reopen":
		root := s.comment(cmd.ID)
		if root == nil || root.ID != root.ThreadID {
			return false, ErrNotFound
		}
		if root.Author.ID != user.PersonID && !user.CanSchedule(p) {
			return false, ErrEditorialForbidden
		}
		root.Resolved, root.ResolvedBy = cmd.Action == "resolve", reviewActor(user)
	default:
		return false, errors.New("unknown review action")
	}
	return false, nil
}

type draftEdit struct {
	Start, End int
	Lines      []string
}
type DraftDiffLine struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Old  int    `json:"old"`
	New  int    `json:"new"`
}
type DraftFieldDiff struct {
	Field string          `json:"field"`
	Label string          `json:"label"`
	Lines []DraftDiffLine `json:"lines"`
}

// Bound the LCS matrix for very large drafts. The coarse prefix/suffix fallback
// remains exact and conservative for merging; it never guesses an overlap away.
func draftEdits(before, after []string) []draftEdit {
	if slices.Equal(before, after) {
		return nil
	}
	prefix := 0
	for prefix < len(before) && prefix < len(after) && before[prefix] == after[prefix] {
		prefix++
	}
	endB, endA := len(before), len(after)
	for endB > prefix && endA > prefix && before[endB-1] == after[endA-1] {
		endB--
		endA--
	}
	a, b := before[prefix:endB], after[prefix:endA]
	if len(a)*len(b) > 1000000 {
		return []draftEdit{{prefix, endB, append([]string{}, b...)}}
	}
	width := len(b) + 1
	dp := make([]int, (len(a)+1)*width)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i*width+j] = dp[(i+1)*width+j+1] + 1
			} else {
				dp[i*width+j] = max(dp[(i+1)*width+j], dp[i*width+j+1])
			}
		}
	}
	edits := []draftEdit{}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		if i < len(a) && j < len(b) && a[i] == b[j] {
			i++
			j++
			continue
		}
		edit := draftEdit{Start: prefix + i}
		for i < len(a) || j < len(b) {
			if i < len(a) && j < len(b) && a[i] == b[j] {
				break
			}
			if j < len(b) && (i == len(a) || dp[i*width+j+1] > dp[(i+1)*width+j]) {
				edit.Lines = append(edit.Lines, b[j])
				j++
			} else {
				i++
			}
		}
		edit.End = prefix + i
		edits = append(edits, edit)
	}
	return edits
}
func mergeDraftText(base, proposed, current string) (string, error) {
	if proposed == base || proposed == current {
		return current, nil
	}
	if current == base {
		return proposed, nil
	}
	lines := strings.Split(base, "\n")
	ours := draftEdits(lines, strings.Split(proposed, "\n"))
	theirs := draftEdits(lines, strings.Split(current, "\n"))
	combined := append([]draftEdit{}, theirs...)
	for _, a := range ours {
		duplicate := false
		for _, b := range theirs {
			if a.Start == b.Start && a.End == b.End && slices.Equal(a.Lines, b.Lines) {
				duplicate = true
				break
			}
			if a.Start <= b.End && b.Start <= a.End {
				return "", ErrDraftReviewConflict
			}
		}
		if !duplicate {
			combined = append(combined, a)
		}
	}
	slices.SortFunc(combined, func(a, b draftEdit) int { return a.Start - b.Start })
	result := []string{}
	position := 0
	for _, edit := range combined {
		result = append(result, lines[position:edit.Start]...)
		result = append(result, edit.Lines...)
		position = edit.End
	}
	result = append(result, lines[position:]...)
	return strings.Join(result, "\n"), nil
}
func mergeDraftContent(base, proposed, current DraftContent) (DraftContent, error) {
	result := current
	for _, field := range []struct {
		base, proposed, current string
		out                     *string
	}{{base.Title, proposed.Title, current.Title, &result.Title}, {base.Subtitle, proposed.Subtitle, current.Subtitle, &result.Subtitle}, {base.Markdown, proposed.Markdown, current.Markdown, &result.Markdown}} {
		value, err := mergeDraftText(field.base, field.proposed, field.current)
		if err != nil {
			return DraftContent{}, err
		}
		*field.out = value
	}
	return result, nil
}
func draftDiff(before, after DraftContent) []DraftFieldDiff {
	before, after = before.normalized(), after.normalized()
	result := []DraftFieldDiff{}
	for _, field := range []struct{ id, label string }{{"title", "Headline"}, {"subtitle", "Subtitle"}, {"markdown", "Story"}} {
		a, b := before.field(field.id), after.field(field.id)
		if a == b {
			continue
		}
		old := strings.Split(a, "\n")
		edits := draftEdits(old, strings.Split(b, "\n"))
		diff := DraftFieldDiff{Field: field.id, Label: field.label}
		pos, newLine := 0, 1
		for _, edit := range edits {
			for pos < edit.Start {
				diff.Lines = append(diff.Lines, DraftDiffLine{"context", old[pos], pos + 1, newLine})
				pos++
				newLine++
			}
			for pos < edit.End {
				diff.Lines = append(diff.Lines, DraftDiffLine{"removed", old[pos], pos + 1, 0})
				pos++
			}
			for _, line := range edit.Lines {
				diff.Lines = append(diff.Lines, DraftDiffLine{"added", line, 0, newLine})
				newLine++
			}
		}
		for pos < len(old) {
			diff.Lines = append(diff.Lines, DraftDiffLine{"context", old[pos], pos + 1, newLine})
			pos++
			newLine++
		}
		result = append(result, diff)
	}
	return result
}
