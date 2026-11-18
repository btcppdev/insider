package insider

import (
	"fmt"
	"strings"
	"testing"
)

func TestRenderMarkdownSkipsRawHTML(t *testing.T) {
	rendered := string(RenderMarkdown("# Hello\n\n<script>alert('no')</script>\n\n[unsafe](javascript:alert(1))\n\n**safe**"))
	if strings.Contains(rendered, "<script") || strings.Contains(rendered, "alert") {
		t.Fatalf("raw HTML was rendered: %s", rendered)
	}
	if !strings.Contains(rendered, "<h1") || !strings.Contains(rendered, "<strong>safe</strong>") {
		t.Fatalf("Markdown was not rendered: %s", rendered)
	}
}

func TestRenderMarkdownTableRetainsSemanticsInKeyboardScrollableRegion(t *testing.T) {
	rendered := string(RenderMarkdown("| Network | Capacity |\n| --- | ---: |\n| **Lightning** | 210 |\n\nAfter the table."))
	for _, expected := range []string{
		`<div class="table-scroll" role="region" aria-label="Data table" tabindex="0"><table>`,
		"<thead>", "<th>Network</th>", "<tbody>", "<strong>Lightning</strong>",
		"</table></div>\n", "<p>After the table.</p>",
	} {
		if !strings.Contains(rendered, expected) {
			t.Fatalf("table lost accessible structure %q: %s", expected, rendered)
		}
	}
	if strings.Count(rendered, "<table>") != 1 || strings.Count(rendered, "</table>") != 1 {
		t.Fatalf("unbalanced table rendering: %s", rendered)
	}
}

func TestRenderMarkdownHonorsFencedCodeLanguages(t *testing.T) {
	rendered := string(RenderMarkdown("```diff\n-old default\n+new default\n```\n\n```cpp\nint main() { return 0; }\n```"))
	for _, expected := range []string{
		`class="code-block code-block--diff"`,
		`data-language="diff"`,
		`<b>DIFF</b>`,
		`class="language-diff"`,
		`class="code-line code-line--deletion"`,
		`class="code-line code-line--addition"`,
		`class="code-block code-block--cpp"`,
		`data-language="cpp"`,
		`<b>C++</b>`,
		`class="language-cpp"`,
	} {
		if !strings.Contains(rendered, expected) {
			t.Fatalf("fenced code rendering is missing %q: %s", expected, rendered)
		}
	}
}

func TestRenderMarkdownRejectsUnsafeFencedCodeLanguage(t *testing.T) {
	rendered := string(RenderMarkdown("```cpp\\\"onclick=alert(1)\nint value = 1;\n```"))
	if strings.Contains(rendered, "onclick") || strings.Contains(rendered, "alert") || !strings.Contains(rendered, "int value = 1;") {
		t.Fatalf("unsafe code language metadata was rendered: %s", rendered)
	}
}

func TestExcerptUsesWordBoundary(t *testing.T) {
	if got := Excerpt("A **careful** explanation of relay policy and defaults.", 31); got != "A careful explanation of…" {
		t.Fatalf("Excerpt() = %q", got)
	}
}

func TestMemberPreviewContainsOnlyLeadingFifteenPercent(t *testing.T) {
	words := make([]string, 100)
	for index := range words {
		words[index] = fmt.Sprintf("word%03d", index+1)
	}
	source := "## Opening\n\n" + strings.Join(words, " ")
	rendered := string(RenderMemberPreview(source, MemberPreviewPercent))
	previewText := MemberPreviewText(source, MemberPreviewPercent)

	// The heading is one visible word, so a 101-word source exposes 16 words.
	if !strings.Contains(rendered, "word015") || strings.Contains(rendered, "word016") || strings.Contains(rendered, "word100") {
		t.Fatalf("unexpected preview boundary: %s", rendered)
	}
	if !strings.HasSuffix(previewText, "word015…") || strings.Contains(previewText, "word016") {
		t.Fatalf("unexpected text preview boundary: %q", previewText)
	}
}

func TestEditorPreviewBreakOverridesPercentageWithoutLeakingMarker(t *testing.T) {
	source := "## Opening\n\nVisible setup and context.\n\n" + EditorPreviewBreak + "\n\nprivate-tail-marker and the rest of the investigation."
	renderedPreview := string(RenderMemberPreview(source, MemberPreviewPercent))
	textPreview := MemberPreviewText(source, MemberPreviewPercent)
	if !HasEditorPreviewBreak(source) {
		t.Fatal("valid editor preview break was not detected")
	}
	for _, preview := range []string{renderedPreview, textPreview} {
		if !strings.Contains(preview, "Visible setup") || strings.Contains(preview, "private-tail-marker") || strings.Contains(preview, EditorPreviewBreak) {
			t.Fatalf("custom preview boundary leaked or lost content: %q", preview)
		}
	}
	full := string(RenderMarkdown(source))
	if !strings.Contains(full, "private-tail-marker") || strings.Contains(full, EditorPreviewBreak) {
		t.Fatalf("full rendering mishandled the editor marker: %s", full)
	}
}

func TestMemberPreviewDoesNotCarryDestinationsOrRawHTML(t *testing.T) {
	source := `[Visible words](https://private.example/secret-destination)

![Private image](https://private.example/secret-image.jpg)

<script>privateRawMarker()</script>

more words remain hidden from the response`
	rendered := string(RenderMemberPreview(source, 50))
	if !strings.Contains(rendered, "Visible") {
		t.Fatalf("preview lost visible text: %s", rendered)
	}
	for _, secret := range []string{"secret-destination", "secret-image", "privateRawMarker"} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("preview leaked %q: %s", secret, rendered)
		}
	}
}

func TestRenderMarkdownEmbedsUploadedVideoAndAudio(t *testing.T) {
	rendered := string(RenderMarkdown(`![Demo clip](https://cdn.example/demo.mp4 "video")

![Episode](https://cdn.example/episode.mp3 "audio")`))
	if !strings.Contains(rendered, `<video controls playsinline`) || !strings.Contains(rendered, `src="https://cdn.example/demo.mp4"`) {
		t.Fatalf("video was not embedded: %s", rendered)
	}
	if !strings.Contains(rendered, `<audio controls`) || !strings.Contains(rendered, `src="https://cdn.example/episode.mp3"`) {
		t.Fatalf("audio was not embedded: %s", rendered)
	}
}

func TestRenderMarkdownRejectsUnsafeEmbeddedMediaURL(t *testing.T) {
	rendered := string(RenderMarkdown(`![Unsafe](javascript:alert(1) "video")`))
	if strings.Contains(rendered, "javascript:") || strings.Contains(rendered, "<video") {
		t.Fatalf("unsafe media URL was rendered: %s", rendered)
	}
}

func TestRenderMarkdownEmbedsXPostWithEmailFallback(t *testing.T) {
	rendered := string(RenderMarkdown(`[View post](https://twitter.com/bitcoinoptech/status/1234567890?ref_src=twsrc "x-embed")`))
	if !strings.Contains(rendered, `<blockquote class="twitter-tweet x-post-embed" data-dnt="true">`) {
		t.Fatalf("X post was not embedded: %s", rendered)
	}
	if !strings.Contains(rendered, `href="https://x.com/bitcoinoptech/status/1234567890"`) || !strings.Contains(rendered, `View @bitcoinoptech's post on X`) {
		t.Fatalf("X embed is missing its canonical fallback link: %s", rendered)
	}
}

func TestRenderMarkdownDoesNotEmbedUntrustedOrOrdinaryXLinks(t *testing.T) {
	rendered := string(RenderMarkdown(`[Imposter](https://x.com.example/alice/status/123 "x-embed")

[Profile](https://x.com/alice "x-embed")

[Ordinary status link](https://x.com/alice/status/123)`))
	if strings.Contains(rendered, `twitter-tweet`) {
		t.Fatalf("an invalid or ordinary link became an embed: %s", rendered)
	}
}

func TestRenderMarkdownEmbedsYouTubeVideoWithEmailFallback(t *testing.T) {
	rendered := string(RenderMarkdown(`[bitcoin++ talk](https://youtu.be/M7lc1UVf-VE?t=42 "youtube-embed")`))
	if !strings.Contains(rendered, `<iframe class="youtube-embed__player"`) || !strings.Contains(rendered, `src="https://www.youtube-nocookie.com/embed/M7lc1UVf-VE"`) {
		t.Fatalf("YouTube video was not embedded with the privacy-enhanced player: %s", rendered)
	}
	if !strings.Contains(rendered, `href="https://www.youtube.com/watch?v=M7lc1UVf-VE"`) || !strings.Contains(rendered, `bitcoin++ talk ↗`) {
		t.Fatalf("YouTube embed is missing its canonical email fallback: %s", rendered)
	}
}

func TestRenderMarkdownAcceptsYouTubeShortsAndRejectsUntrustedLinks(t *testing.T) {
	short := string(RenderMarkdown(`[Short](https://www.youtube.com/shorts/M7lc1UVf-VE "youtube-embed")`))
	if !strings.Contains(short, `youtube-nocookie.com/embed/M7lc1UVf-VE`) {
		t.Fatalf("YouTube Short was not embedded: %s", short)
	}
	rendered := string(RenderMarkdown(`[Imposter](https://youtube.com.example/watch?v=M7lc1UVf-VE "youtube-embed")

[Channel](https://www.youtube.com/@btcplusplus "youtube-embed")

[Ordinary video link](https://www.youtube.com/watch?v=M7lc1UVf-VE)`))
	if strings.Contains(rendered, `youtube-embed__player`) {
		t.Fatalf("an invalid or ordinary YouTube link became an embed: %s", rendered)
	}
}
