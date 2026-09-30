package insider

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

// accountEvent accepts the shared Bitcoin++ deletion contract. A durable pending
// event is deliberately not a completion acknowledgement: Bitcoin++ requires 204
// and will keep retrying until all local and remote erasure is complete.
func (server *Server) accountEvent(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	if len(strings.TrimSpace(server.config.AccountEventsToken)) < 32 || !constantTimeBearer(r.Header.Get("Authorization"), server.config.AccountEventsToken) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var event struct {
		SchemaVersion int    `json:"schema_version"`
		EventID       string `json:"event_id"`
		PersonID      string `json:"person_id"`
	}
	if err := decoder.Decode(&event); err != nil {
		http.Error(w, "invalid account event", http.StatusBadRequest)
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF || event.SchemaVersion != 1 || !validAccountDeletionIdentity(event.PersonID, event.EventID) || r.Header.Get("Idempotency-Key") != event.EventID {
		http.Error(w, "invalid account event identity", http.StatusBadRequest)
		return
	}
	if err := server.store.BeginAccountDeletion(r.Context(), event.PersonID, event.EventID, time.Now().UTC()); err != nil {
		server.logger.Printf("account deletion remains pending; local cleanup requires retry")
		http.Error(w, "account deletion requires retry", http.StatusServiceUnavailable)
		return
	}
	if err := server.sessions.PruneUnavailable(r.Context()); err != nil {
		http.Error(w, "session cleanup requires retry", http.StatusServiceUnavailable)
		return
	}
	select {
	case server.transactionalWake <- struct{}{}:
	default:
	}
	complete, err := server.store.CompleteAccountDeletion(r.Context(), event.PersonID, event.EventID, time.Now().UTC())
	if err != nil {
		http.Error(w, "account deletion completion requires retry", http.StatusServiceUnavailable)
		return
	}
	if complete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "60")
	w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(w, "{\"status\":\"pending\"}\n")
}

func (server *Server) pruneSessions(ctx context.Context) {
	sweepCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := server.sessions.PruneUnavailable(sweepCtx); err != nil {
		server.logger.Printf("session cleanup requires retry")
	}
}

func (server *Server) runSessionCleanup(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		server.pruneSessions(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
