package insider

import "time"

// Routine editing confirmations should not push the document down. Keep
// unrecognized notices visible: some redirects carry errors or required steps.
func quietEditorNotice(notice string) bool {
	switch notice {
	case "Draft saved.", "Changes saved.", "Changes approved.",
		"Changes saved for review. The current publication is unchanged.",
		"Suggestion submitted for review.", "Suggestion updated.",
		"Suggestion now compares against the current draft.",
		"Suggestion applied. A new version was saved.",
		"Suggestion declined.", "Suggestion withdrawn.",
		"Earlier writing restored as a new version.",
		"Comment added.", "Thread resolved.", "Thread reopened.":
		return true
	}
	return false
}

// Suggestions remain Markdown snapshots. A working copy carries a proposal
// forward over unrelated edits; overlapping edits must be revised explicitly.
type editorSuggestion struct {
	Suggestion *DraftSuggestion  `json:"suggestion"`
	Working    DraftContent      `json:"working"`
	Conflict   bool              `json:"conflict"`
	Own        bool              `json:"own"`
	Diff       []DraftFieldDiff  `json:"diff"`
	Changes    []editorChange    `json:"changes"`
	Threads    []draftThreadView `json:"-"`
}

type editorReview struct {
	Content     DraftContent           `json:"content"`
	Version     string                 `json:"version"`
	CanSuggest  bool                   `json:"can_suggest"`
	CanApply    bool                   `json:"can_apply"`
	Suggestions []editorSuggestion     `json:"suggestions"`
	Fields      []editorReviewField    `json:"-"`
	ChangeCount int                    `json:"change_count"`
	Detached    []editorReviewProposal `json:"-"`
}

func (view *editorReview) HasSuggestion(id string) bool {
	for _, item := range view.Suggestions {
		if item.Suggestion.ID == id {
			return true
		}
	}
	return false
}

func editorReviewView(p *Publication, user *User, review *DraftReview) *editorReview {
	// Legacy publication revisions have their own approval flow and show a
	// different working copy. Keep that flow separate from draft suggestions.
	if p.PendingRevision != nil {
		return nil
	}
	view := &editorReview{Content: draftContent(p), Version: p.UpdatedAt.Format(time.RFC3339Nano), CanSuggest: reviewableDraft(p), CanApply: user.CanSchedule(p) && reviewableDraft(p), Suggestions: []editorSuggestion{}}
	discussion := draftReviewView(p, user, review)
	for _, suggestion := range review.Suggestions {
		if suggestion.State != "open" {
			continue
		}
		working, err := mergeDraftContent(suggestion.Base, suggestion.Proposed, view.Content)
		if err != nil {
			working = view.Content
		}
		before, after := view.Content, working
		if err != nil {
			before, after = suggestion.Base, suggestion.Proposed
		}
		changes := editorChanges(before, after, suggestion.ID, err == nil, &view.ChangeCount)
		item := editorSuggestion{Suggestion: suggestion, Working: working, Conflict: err != nil, Own: suggestion.Author.ID == user.PersonID, Diff: draftDiff(suggestion.Base, suggestion.Proposed), Changes: changes}
		for _, thread := range discussion.Threads {
			if thread.Root.SuggestionID == suggestion.ID {
				item.Threads = append(item.Threads, thread)
			}
		}
		view.Suggestions = append(view.Suggestions, item)
	}
	view.Fields = editorReviewFields(view.Content, view.Suggestions)
	for _, item := range view.Suggestions {
		if item.Conflict {
			for _, field := range item.Diff {
				view.Detached = append(view.Detached, editorReviewProposal{Item: item, Key: item.Suggestion.ID + "-earlier-" + field.Field, Rows: editorDiffRows(item.Suggestion.Base.field(field.Field), item.Suggestion.Proposed.field(field.Field), 1, 1)})
			}
		}
	}
	return view
}
