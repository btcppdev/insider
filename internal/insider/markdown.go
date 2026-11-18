package insider

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"io"
	"net/url"
	"strings"

	md "github.com/gomarkdown/markdown"
	"github.com/gomarkdown/markdown/ast"
	mdhtml "github.com/gomarkdown/markdown/html"
	"github.com/gomarkdown/markdown/parser"
)

func RenderMarkdown(source string) template.HTML {
	p := newMarkdownParser()
	flags := mdhtml.CommonFlags | mdhtml.HrefTargetBlank | mdhtml.NoreferrerLinks | mdhtml.NoopenerLinks | mdhtml.Safelink | mdhtml.SkipHTML
	renderer := mdhtml.NewRenderer(mdhtml.RendererOptions{Flags: flags, RenderNodeHook: renderEmbeddedContent})
	return template.HTML(md.ToHTML([]byte(WithoutEditorPreviewBreak(source)), p, renderer)) // #nosec G203 -- raw HTML is skipped by the renderer.
}

const (
	MemberPreviewPercent = 15
	EditorPreviewBreak   = "<!--insider-preview-->"
)

func WithoutEditorPreviewBreak(source string) string {
	return strings.ReplaceAll(source, EditorPreviewBreak, "")
}

func HasEditorPreviewBreak(source string) bool {
	if strings.Count(source, EditorPreviewBreak) != 1 {
		return false
	}
	leading, trailing, _ := strings.Cut(source, EditorPreviewBreak)
	_, leadingWords := memberPreviewBlocks(leading)
	_, trailingWords := memberPreviewBlocks(trailing)
	return leadingWords > 0 && trailingWords > 0
}

// RenderMemberPreview returns only the leading percentage of reader-visible
// words. It builds fresh, escaped HTML from the Markdown AST so links, media
// destinations, raw HTML, and the remainder of the source cannot reach the
// response by accident.
func RenderMemberPreview(source string, percent int) template.HTML {
	blocks, wordLimit, truncated := memberPreviewPlan(source, percent)
	if wordLimit == 0 {
		return ""
	}
	remaining := wordLimit
	var output strings.Builder
	for _, block := range blocks {
		if remaining == 0 {
			break
		}
		count := len(block.words)
		if count > remaining {
			count = remaining
		}
		text := html.EscapeString(strings.Join(block.words[:count], " "))
		remaining -= count
		if truncated && remaining == 0 {
			text += "…"
		}
		switch node := block.node.(type) {
		case *ast.Heading:
			level := node.Level
			if level < 2 {
				level = 2
			}
			if level > 4 {
				level = 4
			}
			_, _ = fmt.Fprintf(&output, "<h%d>%s</h%d>\n", level, text, level)
		case *ast.BlockQuote:
			_, _ = fmt.Fprintf(&output, "<blockquote><p>%s</p></blockquote>\n", text)
		case *ast.CodeBlock:
			_, _ = fmt.Fprintf(&output, "<pre><code>%s</code></pre>\n", text)
		default:
			_, _ = fmt.Fprintf(&output, "<p>%s</p>\n", text)
		}
	}
	return template.HTML(output.String()) // #nosec G203 -- all content is escaped above and element names are fixed.
}

// MemberPreviewText applies the same word boundary to public syndication
// payloads without carrying Markdown destinations or hidden source text.
func MemberPreviewText(source string, percent int) string {
	blocks, wordLimit, truncated := memberPreviewPlan(source, percent)
	if wordLimit == 0 {
		return ""
	}
	remaining := wordLimit
	parts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if remaining == 0 {
			break
		}
		count := len(block.words)
		if count > remaining {
			count = remaining
		}
		parts = append(parts, strings.Join(block.words[:count], " "))
		remaining -= count
	}
	preview := strings.Join(parts, "\n\n")
	if truncated {
		preview += "…"
	}
	return preview
}

func memberPreviewPlan(source string, percent int) ([]memberPreviewBlock, int, bool) {
	if HasEditorPreviewBreak(source) {
		leading, _, _ := strings.Cut(source, EditorPreviewBreak)
		blocks, words := memberPreviewBlocks(leading)
		return blocks, words, true
	}
	blocks, totalWords := memberPreviewBlocks(WithoutEditorPreviewBreak(source))
	if totalWords == 0 {
		return nil, 0, false
	}
	if percent < 1 {
		percent = 1
	}
	if percent > 100 {
		percent = 100
	}
	wordLimit := (totalWords*percent + 99) / 100
	return blocks, wordLimit, wordLimit < totalWords
}

type memberPreviewBlock struct {
	node  ast.Node
	words []string
}

func memberPreviewBlocks(source string) ([]memberPreviewBlock, int) {
	root := newMarkdownParser().Parse([]byte(source))
	blocks := make([]memberPreviewBlock, 0, len(root.GetChildren()))
	total := 0
	for _, child := range root.GetChildren() {
		words := visibleMarkdownWords(child)
		if len(words) == 0 {
			continue
		}
		blocks = append(blocks, memberPreviewBlock{node: child, words: words})
		total += len(words)
	}
	return blocks, total
}

func visibleMarkdownWords(root ast.Node) []string {
	var words []string
	ast.WalkFunc(root, func(node ast.Node, entering bool) ast.WalkStatus {
		if !entering {
			return ast.GoToNext
		}
		switch node.(type) {
		case *ast.Image, *ast.HTMLBlock, *ast.HTMLSpan:
			return ast.SkipChildren
		case *ast.Text, *ast.Code, *ast.CodeBlock, *ast.Math:
			if leaf := node.AsLeaf(); leaf != nil {
				words = append(words, strings.Fields(string(leaf.Literal))...)
			}
		}
		return ast.GoToNext
	})
	return words
}

func newMarkdownParser() *parser.Parser {
	extensions := parser.CommonExtensions | parser.AutoHeadingIDs | parser.Footnotes | parser.NoEmptyLineBeforeBlock
	return parser.NewWithExtensions(extensions)
}

func renderEmbeddedContent(w io.Writer, node ast.Node, entering bool) (ast.WalkStatus, bool) {
	if _, ok := node.(*ast.Table); ok {
		if entering {
			_, _ = io.WriteString(w, `<div class="table-scroll" role="region" aria-label="Data table" tabindex="0"><table>`)
		} else {
			_, _ = io.WriteString(w, "</table></div>\n")
		}
		return ast.GoToNext, true
	}
	if codeBlock, ok := node.(*ast.CodeBlock); ok && len(codeBlock.Info) > 0 {
		return renderFencedCodeBlock(w, codeBlock, entering)
	}

	if paragraph, ok := node.(*ast.Paragraph); ok {
		if link := standaloneEmbedLink(paragraph); link != nil {
			switch strings.ToLower(strings.TrimSpace(string(link.Title))) {
			case "x-embed":
				return renderXPost(w, link, entering)
			case "youtube-embed":
				return renderYouTubeVideo(w, link, entering)
			}
		}
	}

	image, ok := node.(*ast.Image)
	if !ok {
		return ast.GoToNext, false
	}
	kind := strings.ToLower(strings.TrimSpace(string(image.Title)))
	if kind != "video" && kind != "audio" {
		return ast.GoToNext, false
	}
	if !entering {
		return ast.GoToNext, true
	}
	destination := safeMediaURL(string(image.Destination))
	if destination == "" {
		return ast.SkipChildren, true
	}
	label := strings.TrimSpace(markdownNodeText(image))
	if label == "" {
		label = "Embedded " + kind
	}
	escapedURL := html.EscapeString(destination)
	escapedLabel := html.EscapeString(label)
	inline := ""
	if kind == "video" {
		inline = " playsinline"
	}
	_, _ = fmt.Fprintf(w, `<span class="embedded-media embedded-media--%s"><%s controls%s preload="metadata" src="%s" aria-label="%s"><a href="%s">Open %s</a></%s><span class="embedded-media__caption">%s</span></span>`, kind, kind, inline, escapedURL, escapedLabel, escapedURL, escapedLabel, kind, escapedLabel)
	return ast.SkipChildren, true
}

func renderFencedCodeBlock(w io.Writer, codeBlock *ast.CodeBlock, entering bool) (ast.WalkStatus, bool) {
	if !entering {
		return ast.GoToNext, true
	}
	language, label := fencedCodeLanguage(codeBlock.Info)
	if language == "" {
		_, _ = fmt.Fprintf(w, "<pre><code>%s</code></pre>\n", html.EscapeString(string(codeBlock.Literal)))
		return ast.GoToNext, true
	}
	_, _ = fmt.Fprintf(w, `<figure class="code-block code-block--%s" data-language="%s"><figcaption><span>Code</span><b>%s</b></figcaption><pre><code class="language-%s">`, language, language, label, language)
	if language == "diff" {
		renderDiffCode(w, string(codeBlock.Literal))
	} else {
		_, _ = io.WriteString(w, html.EscapeString(string(codeBlock.Literal)))
	}
	_, _ = io.WriteString(w, "</code></pre></figure>\n")
	return ast.GoToNext, true
}

func fencedCodeLanguage(info []byte) (string, string) {
	fields := strings.Fields(strings.ToLower(string(info)))
	if len(fields) == 0 || len(fields[0]) > 32 {
		return "", ""
	}
	language := fields[0]
	for _, character := range language {
		if !((character >= 'a' && character <= 'z') || (character >= '0' && character <= '9') || strings.ContainsRune("_+#.-", character)) {
			return "", ""
		}
	}
	switch language {
	case "c++", "cc", "cxx":
		language = "cpp"
	case "patch":
		language = "diff"
	}
	labels := map[string]string{
		"cpp": "C++", "diff": "DIFF", "go": "GO", "html": "HTML", "js": "JavaScript",
		"javascript": "JavaScript", "json": "JSON", "md": "Markdown", "python": "Python",
		"rs": "Rust", "rust": "Rust", "sh": "Shell", "shell": "Shell", "sql": "SQL",
		"ts": "TypeScript", "typescript": "TypeScript", "xml": "XML", "yaml": "YAML", "yml": "YAML",
	}
	if label, ok := labels[language]; ok {
		return language, label
	}
	return language, strings.ToUpper(language)
}

func renderDiffCode(w io.Writer, source string) {
	for len(source) > 0 {
		line, remainder, found := strings.Cut(source, "\n")
		class := "code-line"
		switch {
		case strings.HasPrefix(line, "@@"):
			class += " code-line--hunk"
		case strings.HasPrefix(line, "diff "), strings.HasPrefix(line, "index "), strings.HasPrefix(line, "+++"), strings.HasPrefix(line, "---"):
			class += " code-line--meta"
		case strings.HasPrefix(line, "+"):
			class += " code-line--addition"
		case strings.HasPrefix(line, "-"):
			class += " code-line--deletion"
		}
		_, _ = fmt.Fprintf(w, `<span class="%s">%s</span>`, class, html.EscapeString(line))
		if found {
			_, _ = io.WriteString(w, "\n")
		}
		source = remainder
	}
}

func standaloneEmbedLink(paragraph *ast.Paragraph) *ast.Link {
	var candidate *ast.Link
	for _, child := range paragraph.GetChildren() {
		switch typed := child.(type) {
		case *ast.Text:
			if strings.TrimSpace(string(typed.Literal)) != "" {
				return nil
			}
		case *ast.Link:
			if candidate != nil {
				return nil
			}
			candidate = typed
		default:
			return nil
		}
	}
	return candidate
}

func renderYouTubeVideo(w io.Writer, link *ast.Link, entering bool) (ast.WalkStatus, bool) {
	watchURL, embedURL := canonicalYouTubeVideoURLs(string(link.Destination))
	if watchURL == "" {
		return ast.GoToNext, false
	}
	if !entering {
		return ast.GoToNext, true
	}
	label := strings.TrimSpace(markdownNodeText(link))
	if label == "" {
		label = "Watch video on YouTube"
	}
	escapedLabel := html.EscapeString(label)
	_, _ = fmt.Fprintf(w, `<div class="youtube-embed"><iframe class="youtube-embed__player" src="%s" title="%s" loading="lazy" referrerpolicy="strict-origin-when-cross-origin" allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture; web-share" allowfullscreen></iframe><p class="youtube-embed__fallback"><a href="%s" target="_blank" rel="noreferrer noopener">%s ↗</a></p></div>`, html.EscapeString(embedURL), escapedLabel, html.EscapeString(watchURL), escapedLabel)
	return ast.SkipChildren, true
}

func canonicalYouTubeVideoURLs(value string) (string, string) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" {
		return "", ""
	}
	host := strings.ToLower(parsed.Hostname())
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	videoID := ""
	switch host {
	case "youtu.be", "www.youtu.be":
		if len(parts) >= 1 {
			videoID = parts[0]
		}
	case "youtube.com", "www.youtube.com", "m.youtube.com":
		if len(parts) >= 1 && parts[0] == "watch" {
			videoID = parsed.Query().Get("v")
		} else if len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "live" || parts[0] == "embed") {
			videoID = parts[1]
		}
	case "youtube-nocookie.com", "www.youtube-nocookie.com":
		if len(parts) >= 2 && parts[0] == "embed" {
			videoID = parts[1]
		}
	default:
		return "", ""
	}
	if !validYouTubeVideoID(videoID) {
		return "", ""
	}
	return "https://www.youtube.com/watch?v=" + videoID, "https://www.youtube-nocookie.com/embed/" + videoID
}

func firstYouTubeEmbed(source string) (string, string) {
	root := md.Parse([]byte(source), newMarkdownParser())
	var watchURL, embedURL string
	ast.WalkFunc(root, func(node ast.Node, entering bool) ast.WalkStatus {
		if !entering || watchURL != "" {
			return ast.GoToNext
		}
		paragraph, ok := node.(*ast.Paragraph)
		if !ok {
			return ast.GoToNext
		}
		link := standaloneEmbedLink(paragraph)
		if link == nil || !strings.EqualFold(strings.TrimSpace(string(link.Title)), "youtube-embed") {
			return ast.GoToNext
		}
		watchURL, embedURL = canonicalYouTubeVideoURLs(string(link.Destination))
		return ast.GoToNext
	})
	return watchURL, embedURL
}

func validYouTubeVideoID(value string) bool {
	if len(value) != 11 {
		return false
	}
	for _, character := range value {
		if character < 'a' || character > 'z' {
			if character < 'A' || character > 'Z' {
				if character < '0' || character > '9' {
					if character != '_' && character != '-' {
						return false
					}
				}
			}
		}
	}
	return true
}

func renderXPost(w io.Writer, link *ast.Link, entering bool) (ast.WalkStatus, bool) {
	if !strings.EqualFold(strings.TrimSpace(string(link.Title)), "x-embed") {
		return ast.GoToNext, false
	}
	canonical, handle := canonicalXPostURL(string(link.Destination))
	if canonical == "" {
		return ast.GoToNext, false
	}
	if !entering {
		return ast.GoToNext, true
	}
	_, _ = fmt.Fprintf(w, `<blockquote class="twitter-tweet x-post-embed" data-dnt="true"><p><a href="%s">View @%s's post on X</a></p></blockquote>`, html.EscapeString(canonical), html.EscapeString(handle))
	return ast.SkipChildren, true
}

func canonicalXPostURL(value string) (string, string) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" {
		return "", ""
	}
	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "x.com", "www.x.com", "twitter.com", "www.twitter.com", "mobile.twitter.com":
	default:
		return "", ""
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 3 || parts[1] != "status" || !validXHandle(parts[0]) || !allASCIIDigits(parts[2]) {
		return "", ""
	}
	return "https://x.com/" + parts[0] + "/status/" + parts[2], parts[0]
}

func validXHandle(value string) bool {
	if len(value) < 1 || len(value) > 15 {
		return false
	}
	for _, character := range value {
		if character < 'a' || character > 'z' {
			if character < 'A' || character > 'Z' {
				if character < '0' || character > '9' {
					if character != '_' {
						return false
					}
				}
			}
		}
	}
	return true
}

func allASCIIDigits(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return false
		}
	}
	return true
}

func safeMediaURL(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return ""
	}
	if parsed.IsAbs() && parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ""
	}
	if !parsed.IsAbs() && !strings.HasPrefix(parsed.Path, "/") {
		return ""
	}
	return parsed.String()
}

func markdownNodeText(node ast.Node) string {
	var text strings.Builder
	for _, child := range node.GetChildren() {
		if leaf, ok := child.(*ast.Text); ok {
			text.Write(leaf.Literal)
		}
		if len(child.GetChildren()) > 0 {
			text.WriteString(markdownNodeText(child))
		}
	}
	return text.String()
}

func PlainText(source string) string {
	var out bytes.Buffer
	space := false
	for _, r := range source {
		switch r {
		case '#', '*', '_', '`', '>', '[', ']', '(', ')':
			continue
		case '\n', '\r', '\t':
			space = true
		default:
			if space && out.Len() > 0 {
				out.WriteByte(' ')
			}
			space = false
			out.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func Excerpt(source string, maximum int) string {
	plain := PlainText(source)
	if len([]rune(plain)) <= maximum {
		return plain
	}
	runes := []rune(plain)
	trimmed := strings.TrimSpace(string(runes[:maximum]))
	if boundary := strings.LastIndex(trimmed, " "); boundary > maximum*2/3 {
		trimmed = trimmed[:boundary]
	}
	return trimmed + "…"
}
