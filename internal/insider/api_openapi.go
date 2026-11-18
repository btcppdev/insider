package insider

import (
	_ "embed"
	"net/http"
)

//go:embed api_openapi.json
var editorialAPISpec []byte

func (server *Server) apiOpenAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(editorialAPISpec)
}
