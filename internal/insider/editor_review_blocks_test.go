package insider

import (
	"strings"
	"testing"
)

func reviewLineText(line *editorDiffLine) string {
	if line == nil {
		return ""
	}
	var text strings.Builder
	for _, part := range line.Parts {
		text.WriteString(part.Text)
	}
	return text.String()
}

func TestEditorDiffRows(t *testing.T) {
	for _, tc := range []struct{ before, after string }{
		{"Old red wording.\nSame line.\n", "New purple wording.\nSame line.\n"},
		{"Keep.\nRemove.\nLast.", "Keep.\nLast."},
		{"Keep.\nLast.", "Keep.\nAdded.\nAnother.\nLast."},
		{"⚡ Café — old", "⚡ Café — 新しい"},
		{"text\n", "text"},
		{"text", "text\n"},
		{"", "Added"},
	} {
		rows := editorDiffRows(tc.before, tc.after, 7, 9)
		var old, new []string
		for _, row := range rows {
			if row.Before != nil {
				if row.Before.Number != 7+len(old) {
					t.Fatal("wrong original line number", row.Before.Number)
				}
				old = append(old, reviewLineText(row.Before))
			}
			if row.After != nil {
				if row.After.Number != 9+len(new) {
					t.Fatal("wrong proposed line number", row.After.Number)
				}
				new = append(new, reviewLineText(row.After))
			}
		}
		a, b := tc.before, tc.after
		if strings.HasSuffix(a, "\n") && strings.HasSuffix(b, "\n") {
			a = strings.TrimSuffix(a, "\n")
			b = strings.TrimSuffix(b, "\n")
		}
		if strings.Join(old, "\n") != a || strings.Join(new, "\n") != b {
			t.Fatalf("diff lost content: %q / %q", old, new)
		}
	}
}

func TestEditorDiffBlocksPreserveContextAndAlternatives(t *testing.T) {
	before := DraftContent{Markdown: "## Heading\n\nWe tried old red tools.\n\nLast paragraph."}
	a, b := before, before
	a.Markdown = strings.Replace(before.Markdown, "old red", "new purple", 1)
	b.Markdown = strings.Replace(before.Markdown, "old red", "useful blue", 1)
	next := 0
	first := editorSuggestion{Suggestion: &DraftSuggestion{ID: "a"}, Changes: editorChanges(before, a, "a", true, &next)}
	second := editorSuggestion{Suggestion: &DraftSuggestion{ID: "b"}, Changes: editorChanges(before, b, "b", true, &next)}
	blocks := editorReviewBlocks(before.Markdown, "markdown", []editorSuggestion{first, second})
	var source strings.Builder
	hunks := 0
	for _, block := range blocks {
		source.WriteString(block.Text)
		if len(block.Proposals) == 0 {
			continue
		}
		hunks++
		if len(block.Proposals) != 2 {
			t.Fatal("overlapping suggestions combined")
		}
		for i, proposal := range block.Proposals {
			if len(proposal.Rows) != 1 {
				t.Fatal("words from one passage split into separate review blocks")
			}
			row := proposal.Rows[0]
			want := []string{"We tried new purple tools.", "We tried useful blue tools."}[i]
			if reviewLineText(row.Before) != "We tried old red tools." || reviewLineText(row.After) != want {
				t.Fatal("proposal lost its own comparison")
			}
			if row.Before.Number != 3 || row.After.Number != 3 {
				t.Fatal("comparison lost source line")
			}
		}
	}
	if source.String() != before.Markdown || hunks != 1 {
		t.Fatal("article context changed", source.String())
	}

	a = before
	a.Markdown = "Added introduction.\n\n" + strings.Replace(before.Markdown, "Last paragraph.", "Changed ending.", 1)
	first.Changes = editorChanges(before, a, "a", true, &next)
	blocks = editorReviewBlocks(before.Markdown, "markdown", []editorSuggestion{first})
	last := blocks[len(blocks)-1].Proposals[0].Rows[0]
	if last.Before.Number != 5 || last.After.Number != 7 {
		t.Fatal("new line numbering ignores earlier insertions", last)
	}
}
