package insider

import (
	"slices"
	"strconv"
	"strings"
)

type editorDiffPart struct {
	Text    string
	Changed bool
}
type editorDiffLine struct {
	Number int
	Parts  []editorDiffPart
}
type editorDiffRow struct {
	Before, After *editorDiffLine
	Context       bool
}
type editorReviewProposal struct {
	Item         editorSuggestion
	Key, Numbers string
	Rows         []editorDiffRow
}
type editorReviewBlock struct {
	Text      string
	Proposals []editorReviewProposal
}

func editorWordParts(before, after string) ([]editorDiffPart, []editorDiffPart) {
	a, b := reviewTokens(before), reviewTokens(after)
	var old, new []editorDiffPart
	pos := 0
	for _, edit := range draftEdits(a, b) {
		context := strings.Join(a[pos:edit.Start], "")
		old = append(old, editorDiffPart{Text: context})
		new = append(new, editorDiffPart{Text: context})
		old = append(old, editorDiffPart{Text: strings.Join(a[edit.Start:edit.End], ""), Changed: true})
		new = append(new, editorDiffPart{Text: strings.Join(edit.Lines, ""), Changed: true})
		pos = edit.End
	}
	context := strings.Join(a[pos:], "")
	return append(old, editorDiffPart{Text: context}), append(new, editorDiffPart{Text: context})
}

func editorDiffRows(before, after string, oldStart, newStart int) []editorDiffRow {
	// The region retains its final line break in the document; it isn't an
	// extra empty line in the comparison.
	if strings.HasSuffix(before, "\n") && strings.HasSuffix(after, "\n") {
		before = strings.TrimSuffix(before, "\n")
		after = strings.TrimSuffix(after, "\n")
	}
	diffs := draftDiff(DraftContent{Markdown: before}, DraftContent{Markdown: after})
	if len(diffs) == 0 {
		return nil
	}
	lines := diffs[0].Lines
	var rows []editorDiffRow
	for i := 0; i < len(lines); {
		line := lines[i]
		if line.Kind == "context" {
			parts := []editorDiffPart{{Text: line.Text}}
			rows = append(rows, editorDiffRow{Before: &editorDiffLine{Number: oldStart + line.Old - 1, Parts: parts}, After: &editorDiffLine{Number: newStart + line.New - 1, Parts: parts}, Context: true})
			i++
			continue
		}
		var removed, added []DraftDiffLine
		for i < len(lines) && lines[i].Kind != "context" {
			if lines[i].Kind == "removed" {
				removed = append(removed, lines[i])
			} else {
				added = append(added, lines[i])
			}
			i++
		}
		for j := 0; j < max(len(removed), len(added)); j++ {
			var row editorDiffRow
			old, new := "", ""
			if j < len(removed) {
				old = removed[j].Text
				row.Before = &editorDiffLine{Number: oldStart + removed[j].Old - 1}
			}
			if j < len(added) {
				new = added[j].Text
				row.After = &editorDiffLine{Number: newStart + added[j].New - 1}
			}
			a, b := editorWordParts(old, new)
			if row.Before != nil {
				row.Before.Parts = a
			}
			if row.After != nil {
				row.After.Parts = b
			}
			rows = append(rows, row)
		}
	}
	return rows
}

func editorReviewBlocks(text, field string, suggestions []editorSuggestion) []editorReviewBlock {
	type region struct{ start, end, number int }
	var regions []region
	for _, item := range suggestions {
		for _, change := range item.Changes {
			if !change.Anchored || change.Field != field {
				continue
			}
			start := strings.LastIndexByte(text[:change.byteStart], '\n') + 1
			end := change.byteEnd
			if end < len(text) {
				if i := strings.IndexByte(text[end:], '\n'); i >= 0 {
					end += i + 1
				} else {
					end = len(text)
				}
			}
			regions = append(regions, region{start, end, change.Number})
		}
	}
	slices.SortStableFunc(regions, func(a, b region) int { return a.start - b.start })
	var blocks []editorReviewBlock
	cursor := 0
	for i := 0; i < len(regions); {
		start, end := regions[i].start, regions[i].end
		included := map[int]bool{regions[i].number: true}
		j := i + 1
		for j < len(regions) && (regions[j].start < end || regions[j].start == start) {
			end = max(end, regions[j].end)
			included[regions[j].number] = true
			j++
		}
		if cursor < start {
			blocks = append(blocks, editorReviewBlock{Text: text[cursor:start]})
		}
		block := editorReviewBlock{Text: text[start:end]}
		for _, item := range suggestions {
			var changes []editorChange
			var numbers []string
			first := -1
			newStart := strings.Count(text[:start], "\n") + 1
			for index, change := range item.Changes {
				if change.Field != field || !change.Anchored {
					continue
				}
				if included[change.Number] {
					changes = append(changes, change)
					numbers = append(numbers, strconv.Itoa(change.Number))
					if first < 0 {
						first = index
					}
				} else if change.byteStart < start {
					newStart += strings.Count(change.After, "\n") - strings.Count(change.Before, "\n")
				}
			}
			if len(changes) == 0 {
				continue
			}
			proposed := text[start:end]
			for k := len(changes) - 1; k >= 0; k-- {
				c := changes[k]
				proposed = proposed[:c.byteStart-start] + c.After + proposed[c.byteEnd-start:]
			}
			block.Proposals = append(block.Proposals, editorReviewProposal{Item: item, Key: item.Suggestion.ID + "-" + strconv.Itoa(first), Numbers: strings.Join(numbers, " "), Rows: editorDiffRows(text[start:end], proposed, strings.Count(text[:start], "\n")+1, newStart)})
		}
		blocks = append(blocks, block)
		cursor = end
		i = j
	}
	if cursor < len(text) {
		blocks = append(blocks, editorReviewBlock{Text: text[cursor:]})
	}
	return blocks
}
