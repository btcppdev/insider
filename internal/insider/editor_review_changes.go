package insider

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Review annotations are a display projection. They never become Markdown or
// participate in accepting/merging a suggestion.
type editorChange struct {
	Number       int    `json:"number"`
	SuggestionID string `json:"suggestion_id"`
	Field        string `json:"field"`
	Location     string `json:"location"`
	Before       string `json:"before"`
	After        string `json:"after"`
	Leading      string `json:"leading"`
	Trailing     string `json:"trailing"`
	Operation    string `json:"operation"`
	Anchored     bool   `json:"anchored"`
	Start        int    `json:"start"` // UTF-16 offsets for native textarea selection.
	End          int    `json:"end"`
	byteStart    int
	byteEnd      int
}

type editorReviewSpan struct {
	Text         string
	Alternatives []editorChange
}

type editorReviewField struct {
	Field  string
	Spans  []editorReviewSpan
	Blocks []editorReviewBlock
}

func reviewTokens(text string) []string {
	var result []string
	start, previous := 0, -1
	for i, r := range text {
		kind := 2
		if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) {
			kind = 0
		} else if unicode.IsSpace(r) {
			kind = 1
		}
		if i > start && (kind != previous || kind == 2) {
			result = append(result, text[start:i])
			start = i
		}
		previous = kind
	}
	if start < len(text) {
		result = append(result, text[start:])
	}
	return result
}

func reviewLocation(field, source string, start int) string {
	if field == "title" {
		return "Title"
	}
	if field == "subtitle" {
		return "Subtitle"
	}
	location := "Story"
	for _, line := range strings.Split(source[:start], "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			if heading := strings.TrimSpace(strings.TrimLeft(line, "#")); heading != "" {
				location = heading
			}
		}
	}
	return location
}

func reviewContext(source string, start, end int) (string, string) {
	leading := source[:start]
	if i := strings.LastIndexByte(leading, '\n'); i >= 0 {
		leading = leading[i+1:]
	}
	trailing := source[end:]
	if i := strings.IndexByte(trailing, '\n'); i >= 0 {
		trailing = trailing[:i]
	}
	if runes := []rune(leading); len(runes) > 60 {
		leading = "…" + string(runes[len(runes)-60:])
	}
	if runes := []rune(trailing); len(runes) > 60 {
		trailing = string(runes[:60]) + "…"
	}
	return leading, trailing
}

func editorChanges(before, after DraftContent, suggestionID string, anchored bool, next *int) []editorChange {
	var changes []editorChange
	for _, field := range []string{"title", "subtitle", "markdown"} {
		a, b := before.field(field), after.field(field)
		// First find changed lines, then changed words within them. Unrelated
		// paragraphs in a long article don't enlarge the word comparison.
		linesA, linesB := strings.SplitAfter(a, "\n"), strings.SplitAfter(b, "\n")
		for _, block := range draftEdits(linesA, linesB) {
			offset := len(strings.Join(linesA[:block.Start], ""))
			old := strings.Join(linesA[block.Start:block.End], "")
			added := strings.Join(block.Lines, "")
			tokens := reviewTokens(old)
			for _, edit := range draftEdits(tokens, reviewTokens(added)) {
				start := offset + len(strings.Join(tokens[:edit.Start], ""))
				end := start + len(strings.Join(tokens[edit.Start:edit.End], ""))
				replacement := strings.Join(edit.Lines, "")
				leading, trailing := reviewContext(a, start, end)
				operation := "Replace"
				if start == end {
					operation = "Insert"
				} else if replacement == "" {
					operation = "Remove"
				}
				*next++
				changes = append(changes, editorChange{Number: *next, SuggestionID: suggestionID, Field: field, Location: reviewLocation(field, a, start), Before: a[start:end], After: replacement, Leading: leading, Trailing: trailing, Operation: operation, Anchored: anchored, Start: len(utf16.Encode([]rune(a[:start]))), End: len(utf16.Encode([]rune(a[:end]))), byteStart: start, byteEnd: end})
			}
		}
	}
	return changes
}

func editorReviewFields(content DraftContent, suggestions []editorSuggestion) []editorReviewField {
	var fields []editorReviewField
	for _, field := range []string{"title", "subtitle", "markdown"} {
		text := content.field(field)
		var changes []editorChange
		for _, item := range suggestions {
			for _, change := range item.Changes {
				if change.Anchored && change.Field == field {
					changes = append(changes, change)
				}
			}
		}
		slices.SortStableFunc(changes, func(a, b editorChange) int { return a.byteStart - b.byteStart })
		view := editorReviewField{Field: field, Blocks: editorReviewBlocks(text, field, suggestions)}
		cursor := 0
		for i := 0; i < len(changes); {
			start, end := changes[i].byteStart, changes[i].byteEnd
			j := i + 1
			for j < len(changes) && changes[j].byteStart <= end {
				end = max(end, changes[j].byteEnd)
				j++
			}
			view.Spans = append(view.Spans, editorReviewSpan{Text: text[cursor:start]})
			span := editorReviewSpan{Text: text[start:end]}
			for _, change := range changes[i:j] {
				// Overlapping proposals are alternatives, not a fictional merge.
				change.After = text[start:change.byteStart] + change.After + text[change.byteEnd:end]
				span.Alternatives = append(span.Alternatives, change)
			}
			view.Spans = append(view.Spans, span)
			cursor, i = end, j
		}
		view.Spans = append(view.Spans, editorReviewSpan{Text: text[cursor:]})
		fields = append(fields, view)
	}
	return fields
}
