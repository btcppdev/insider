package insider

import (
	"bytes"
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Imported artwork lives in a dedicated asset namespace. The first embedded
// image was promoted to CoverURL during the archive backfill. Omit that one
// duplicate in the reader view without rewriting the historical source,
// changing its digest, or invalidating any signed delivery snapshots.
func omitImportedCoverDuplicate(body, cover string) string {
	u, err := url.Parse(cover)
	if err != nil || !strings.HasPrefix(u.Path, "/insider/substack/archive/") {
		return body
	}
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(body), root)
	if err != nil {
		return body
	}
	for _, node := range nodes {
		root.AppendChild(node)
	}
	var firstImage *html.Node
	var find func(*html.Node)
	find = func(node *html.Node) {
		if firstImage != nil {
			return
		}
		if node.Type == html.ElementNode && node.Data == "img" {
			firstImage = node
			return
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			find(child)
		}
	}
	find(root)
	if firstImage == nil {
		return body
	}
	var src string
	for _, attr := range firstImage.Attr {
		if attr.Key == "src" {
			src = attr.Val
		}
	}
	if src != cover {
		return body
	}
	parent := firstImage.Parent
	parent.RemoveChild(firstImage)
	// Remove empty image links/paragraphs, but retain captions, credits, text
	// and any other media sharing the surrounding block.
	for parent != root && (parent.Data == "a" || parent.Data == "p" || parent.Data == "figure") {
		empty := true
		for child := parent.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.TextNode || strings.TrimSpace(child.Data) != "" {
				empty = false
				break
			}
		}
		if !empty {
			break
		}
		next := parent.Parent
		next.RemoveChild(parent)
		parent = next
	}
	var out bytes.Buffer
	for node := root.FirstChild; node != nil; node = node.NextSibling {
		if err := html.Render(&out, node); err != nil {
			return body
		}
	}
	return out.String()
}
