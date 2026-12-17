package insider

import (
	"html"
	"strings"
)

// Use the supplied artwork with an absolute PNG URL for email clients that
// cannot display SVG or reproduce the website's CSS crop. The image contains
// its own black background, so the white mark survives client color changes.
func emailBrandHeader(baseURL string) string {
	baseURL = strings.TrimRight(baseURL, "/")
	return `<div style="background:#000000;padding:24px;margin:0 0 28px"><a href="` + html.EscapeString(baseURL) + `" style="display:inline-block;text-decoration:none"><img src="` + html.EscapeString(baseURL+"/static/insider-email-logo.png") + `" alt="bitcoin++ Insider Edition" width="224" height="80" style="display:block;width:224px;max-width:100%;height:auto;border:0"></a></div>`
}
