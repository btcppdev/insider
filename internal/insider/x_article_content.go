package insider

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/gomarkdown/markdown/ast"
)

// X uses DraftJS blocks and lowercase entity/style names, not Markdown or HTML.
// Schema: https://docs.x.com/x-api/articles/create-draft-article
type xArticleDraft struct {
	Title   string          `json:"title"`
	Content xArticleContent `json:"content_state"`
	Cover   *xArticleCover  `json:"cover_media,omitempty"`
}
type xArticleCover struct {
	Category string `json:"media_category"`
	ID       string `json:"media_id"`
}

// Persist the source URL and design for preview matching and delivery retries.
// These internal fields are replaced with uploaded cover_media before sending to X.
type xArticleSource struct {
	xArticleDraft
	CoverURL      string `json:"insider_cover_url,omitempty"`
	CoverDesign   string `json:"insider_cover_design,omitempty"`
	CoverPosition string `json:"insider_cover_position,omitempty"`
}
type xArticleContent struct {
	Blocks   []xArticleBlock  `json:"blocks"`
	Entities []xArticleEntity `json:"entities"`
}
type xArticleBlock struct {
	Text   string          `json:"text"`
	Type   string          `json:"type"`
	Styles []xArticleStyle `json:"inline_style_ranges,omitempty"`
	Ranges []xArticleRange `json:"entity_ranges,omitempty"`
}
type xArticleStyle struct {
	Offset int    `json:"offset"`
	Length int    `json:"length"`
	Style  string `json:"style"`
}
type xArticleRange struct {
	Key    int `json:"key"`
	Offset int `json:"offset"`
	Length int `json:"length"`
}
type xArticleEntity struct {
	Key   string              `json:"key"`
	Value xArticleEntityValue `json:"value"`
}
type xArticleEntityValue struct {
	Type       string            `json:"type"`
	Mutability string            `json:"mutability"`
	Data       map[string]string `json:"data"`
}

func xArticlePayload(p *Publication, canonical string) (json.RawMessage, error) {
	if strings.TrimSpace(p.Title) == "" {
		return nil, errors.New("an X Article needs a title")
	}
	base, err := url.Parse(canonical)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return nil, errors.New("an X Article needs a canonical website URL")
	}
	content := xArticleContent{Blocks: []xArticleBlock{}, Entities: []xArticleEntity{}}
	if p.Dek != "" {
		content.Blocks = append(content.Blocks, xArticleBlock{Type: "unstyled", Text: p.Dek})
	}
	if p.EffectiveAccess(publicationTime(p)) != AccessPublic {
		// Never parse the extracted plain text as Markdown: literal code in the
		// preview must not turn into a link or a protected media embed.
		for _, paragraph := range strings.Split(MemberPreviewText(p.Markdown, MemberPreviewPercent), "\n\n") {
			if paragraph != "" {
				content.Blocks = append(content.Blocks, xArticleBlock{Type: "unstyled", Text: paragraph})
			}
		}
	} else {
		root := newMarkdownParser().Parse([]byte(WithoutEditorPreviewBreak(p.Markdown)))
		content.appendNodes(root, "unstyled", base)
	}
	footer := xArticleBlock{Type: "unstyled", Text: "Read the full article on bitcoin++ Insider Edition"}
	content.link(&footer, canonical, 0, xTextLength(footer.Text))
	content.Blocks = append(content.Blocks, footer)
	markdownLength := 0
	for _, entity := range content.Entities {
		markdownLength += xTextLength(entity.Value.Data["markdown"])
	}
	if markdownLength > 10000 {
		return nil, errors.New("X Articles allow at most 10,000 characters of code and table Markdown; shorten those blocks before publishing to X")
	}
	source := xArticleSource{xArticleDraft: xArticleDraft{Title: p.Title, Content: content}}
	if strings.TrimSpace(p.CoverURL) != "" {
		cover, err := url.Parse(strings.TrimSpace(p.CoverURL))
		if err != nil {
			return nil, errors.New("the X Article cover needs a valid image URL")
		}
		cover = base.ResolveReference(cover)
		if !validSocialImageURL(cover) {
			return nil, errors.New("the X Article cover needs a valid image URL")
		}
		source.CoverURL = cover.String()
		source.CoverDesign = xCoverDesign
		source.CoverPosition = p.XCoverPosition
		if source.CoverPosition == "center" {
			source.CoverPosition = ""
		}
	}
	return json.Marshal(source)
}

func (content *xArticleContent) entity(kind, mutability string, data map[string]string) int {
	key := len(content.Entities)
	content.Entities = append(content.Entities, xArticleEntity{Key: strconv.Itoa(key), Value: xArticleEntityValue{Type: kind, Mutability: mutability, Data: data}})
	return key
}
func (content *xArticleContent) link(block *xArticleBlock, destination string, offset, length int) {
	if length > 0 {
		block.Ranges = append(block.Ranges, xArticleRange{Key: content.entity("link", "mutable", map[string]string{"url": destination}), Offset: offset, Length: length})
	}
}
func (content *xArticleContent) atomic(kind, value string) {
	data, mutability := map[string]string{}, "immutable"
	if kind == "markdown" {
		data["markdown"], mutability = value, "mutable"
	}
	content.Blocks = append(content.Blocks, xArticleBlock{Type: "atomic", Text: " ", Ranges: []xArticleRange{{Key: content.entity(kind, mutability, data), Length: 1}}})
}

func (content *xArticleContent) appendNodes(node ast.Node, kind string, base *url.URL) {
	switch n := node.(type) {
	case *ast.HTMLBlock, *ast.HTMLSpan:
		return
	case *ast.CodeBlock:
		fence := "```"
		for strings.Contains(string(n.Literal), fence) {
			fence += "`"
		}
		content.atomic("markdown", fence+string(n.Info)+"\n"+string(n.Literal)+"\n"+fence)
		return
	case *ast.HorizontalRule:
		content.atomic("divider", "")
		return
	case *ast.Table:
		var rows []string
		ast.WalkFunc(n, func(child ast.Node, entering bool) ast.WalkStatus {
			if row, ok := child.(*ast.TableRow); ok && entering {
				var cells []string
				for _, cell := range row.GetChildren() {
					b := xArticleBlock{}
					// Keep table cells as text; links remain in regular paragraphs.
					plain := xArticleContent{Entities: []xArticleEntity{}}
					plain.inline(cell, &b, base)
					cells = append(cells, strings.ReplaceAll(strings.ReplaceAll(b.Text, "|", "\\|"), "\n", " "))
				}
				rows = append(rows, "| "+strings.Join(cells, " | ")+" |")
				if len(rows) == 1 {
					rows = append(rows, "|"+strings.Repeat(" --- |", len(cells)))
				}
				return ast.SkipChildren
			}
			return ast.GoToNext
		})
		content.atomic("markdown", strings.Join(rows, "\n"))
		return
	case *ast.Heading:
		kind = "header-one"
		if n.Level > 1 {
			kind = "header-two"
		}
	case *ast.ListItem:
		kind = "unordered-list-item"
		if n.ListFlags&ast.ListTypeOrdered != 0 {
			kind = "ordered-list-item"
		}
	case *ast.BlockQuote:
		kind = "blockquote"
	}
	switch node.(type) {
	case *ast.Paragraph, *ast.Heading:
		block := xArticleBlock{Type: kind}
		content.inline(node, &block, base)
		if block.Text != "" {
			content.Blocks = append(content.Blocks, block)
		}
	default:
		for _, child := range node.GetChildren() {
			content.appendNodes(child, kind, base)
		}
	}
}

func (content *xArticleContent) inline(node ast.Node, block *xArticleBlock, base *url.URL) {
	start := xTextLength(block.Text)
	switch n := node.(type) {
	case *ast.HTMLSpan, *ast.HTMLBlock:
		return
	case *ast.Text:
		block.Text += string(n.Literal)
	case *ast.Code:
		block.Text += string(n.Literal)
	case *ast.Softbreak, *ast.Hardbreak:
		block.Text += "\n"
	case *ast.NonBlockingSpace:
		block.Text += " "
	default:
		for _, child := range node.GetChildren() {
			content.inline(child, block, base)
		}
	}
	length := xTextLength(block.Text) - start
	style, destination := "", ""
	switch n := node.(type) {
	case *ast.Strong:
		style = "bold"
	case *ast.Emph:
		style = "italic"
	case *ast.Del:
		style = "strikethrough"
	case *ast.Link:
		destination = string(n.Destination)
	case *ast.Image:
		destination = string(n.Destination)
		if length == 0 {
			block.Text += "View image"
			length = xTextLength("View image")
		}
	}
	if style != "" && length > 0 {
		block.Styles = append(block.Styles, xArticleStyle{Offset: start, Length: length, Style: style})
	}
	if destination != "" {
		resolved, err := base.Parse(destination)
		if err == nil && resolved.Host != "" && (resolved.Scheme == "https" || resolved.Scheme == "http") {
			content.link(block, resolved.String(), start, length)
		}
	}
}

// DraftJS offsets count UTF-16 code units, including two units per emoji.
func xTextLength(value string) int {
	length := 0
	for _, r := range value {
		length++
		if r > 0xffff {
			length++
		}
	}
	return length
}
