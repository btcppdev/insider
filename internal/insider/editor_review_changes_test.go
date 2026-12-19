package insider

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestEditorChangesExactWords(t *testing.T) {
	cases := []struct{ name, before, after string }{
		{"word", "We tested new tools today.", "We tested experimental tools today."},
		{"repeat", "Same words.\n\nSame words.", "Same words.\n\nBetter words."},
		{"unicode", "⚡ Café naïve — 東京", "⚡ Café précis — 京都"},
		{"insert", "Opening\n\nEnding", "Opening\n\nNew paragraph\n\nEnding"},
		{"delete", "Opening\n\nRemove this.\n\nEnding", "Opening\n\nEnding"},
		{"formatting", "An ordinary phrase.", "An **ordinary** phrase!"},
		{"spacing", "One  two\nThree", "One two\n\nThree"},
		{"empty", "", "Added text"},
		{"remove all", "Removed text", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			number := 0
			changes := editorChanges(DraftContent{Markdown: tc.before}, DraftContent{Markdown: tc.after}, "suggestion", true, &number)
			rebuilt := tc.before
			for i := len(changes) - 1; i >= 0; i-- {
				change := changes[i]
				if tc.before[change.byteStart:change.byteEnd] != change.Before || change.Start != len(utf16.Encode([]rune(tc.before[:change.byteStart]))) || change.End != len(utf16.Encode([]rune(tc.before[:change.byteEnd]))) {
					t.Fatal("wrong source anchor", change)
				}
				rebuilt = rebuilt[:change.byteStart] + change.After + rebuilt[change.byteEnd:]
			}
			if rebuilt != tc.after {
				t.Fatalf("display changes lost text: %q, want %q", rebuilt, tc.after)
			}
			if tc.name == "word" && (len(changes) != 1 || changes[0].Before != "new" || changes[0].After != "experimental") {
				t.Fatal("whole sentence highlighted", changes)
			}
			if tc.name == "repeat" && changes[0].byteStart != len("Same words.\n\n") {
				t.Fatal("repeated passage anchored to wrong occurrence", changes)
			}
		})
	}
}

func TestEditorReviewAnnotations(t *testing.T) {
	owner := editorialUser("owner", "insider-reporter")
	p := defaultPublicationTemplate().Content.Draft(owner)
	p.Markdown = "## Workshop\n\nWe tested new tools.\n\n## Next\n\nFeedback is coming."
	base := draftContent(p)
	first, second := base, base
	first.Markdown = strings.Replace(base.Markdown, "new", "experimental", 1)
	second.Markdown = strings.Replace(base.Markdown, "new", "practical", 1)
	review := &DraftReview{Suggestions: []*DraftSuggestion{
		{ID: "a", State: "open", Base: base, Proposed: first},
		{ID: "b", State: "open", Base: base, Proposed: second},
	}}
	// Unrelated new text stays visible, and moves the anchor with the passage.
	p.Markdown = "New introduction.\n\n" + base.Markdown
	view := editorReviewView(p, owner, review)
	if view.ChangeCount != 2 || view.Suggestions[0].Changes[0].Location != "Workshop" {
		t.Fatal("missing precise change or section", view)
	}
	var original strings.Builder
	alternatives := 0
	for _, span := range view.Fields[2].Spans {
		original.WriteString(span.Text)
		if len(span.Alternatives) > 0 {
			alternatives++
			if span.Text != "new" || len(span.Alternatives) != 2 || span.Alternatives[0].After != "experimental" || span.Alternatives[1].After != "practical" {
				t.Fatal("overlapping proposals incorrectly combined", span)
			}
		}
	}
	if original.String() != p.Markdown || alternatives != 1 {
		t.Fatal("annotated source changed", original.String())
	}
	p.Markdown = strings.Replace(p.Markdown, "new tools", "different tools", 1)
	view = editorReviewView(p, owner, review)
	for _, item := range view.Suggestions {
		if !item.Conflict || item.Changes[0].Anchored {
			t.Fatal("old suggestion incorrectly anchored into changed text")
		}
	}
	for _, span := range view.Fields[2].Spans {
		if len(span.Alternatives) > 0 {
			t.Fatal("conflicting proposal shown as applicable")
		}
	}
}
