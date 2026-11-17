package insider

import (
	"net/http"
	"os"
	"testing"
)

// A local-only preview uses synthetic people and never runs delivery workers.
func TestEditorialPreview(t *testing.T) {
	if os.Getenv("EDITORIAL_PREVIEW") != "1" {
		t.Skip("local preview only")
	}
	server, _, _, _ := editorialFixture(t)
	routes := server.Routes()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/preview/login" {
			role := r.URL.Query().Get("role")
			var user *User
			switch role {
			case "reporter":
				user = editorialUser("reporter", "insider-reporter")
			case "contributor":
				user = editorialUser("contributor", "insider-contributor")
			case "editor":
				user = editorialUser("editor", "insider-editor")
			default:
				http.NotFound(w, r)
				return
			}
			server.sessions.Create(w, user)
			http.Redirect(w, r, "/studio", http.StatusSeeOther)
			return
		}
		routes.ServeHTTP(w, r)
	})
	t.Log("Editorial preview: http://127.0.0.1:8123/preview/login?role=reporter")
	t.Fatal(http.ListenAndServe("127.0.0.1:8123", handler))
}
