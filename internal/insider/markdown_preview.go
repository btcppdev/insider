package insider

import (
	"encoding/json"
	"io"
	"net/http"
)

func (server *Server) previewMarkdown(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if server.requireEditingContext(w, r) == nil {
		return
	}
	if !server.validCSRF(r) {
		writeJSONError(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	var input struct {
		Markdown string `json:"markdown"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeJSONError(w, "Invalid preview request (maximum 1 MiB).", http.StatusBadRequest)
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeJSONError(w, "Invalid preview request.", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"html": string(RenderMarkdown(input.Markdown))})
}
