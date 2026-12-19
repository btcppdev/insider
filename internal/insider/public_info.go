package insider

import "net/http"

func (server *Server) publicInfo(w http.ResponseWriter, r *http.Request) {
	titles := map[string]string{"/write-for-us": "Write for us", "/support": "Support Insider", "/advertise": "Advertise with us"}
	title, ok := titles[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	server.render(w, r, "public_info.tmpl", pageData{Title: title + " · bitcoin++ Insider Edition", BodyClass: "search-page-body", InfoPage: r.URL.Path})
}
