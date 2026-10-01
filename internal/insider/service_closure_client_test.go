package insider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClosureClientRejectsUnverifiedTiming(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, mode := range []string{"open", "scheduled", "stale", "missing", "foreign", "redirect", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/services/insider/closure" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected request")
					w.WriteHeader(400)
					return
				}
				if mode == "redirect" {
					w.Header().Set("Location", "/elsewhere")
					w.WriteHeader(302)
					return
				}
				if mode == "unavailable" {
					w.WriteHeader(503)
					return
				}
				data := map[string]any{"service": "insider", "asOf": now, "closesAt": nil}
				switch mode {
				case "scheduled":
					data["closesAt"] = now.Add(time.Hour)
				case "stale":
					data["asOf"] = now.Add(-time.Hour)
				case "missing":
					delete(data, "closesAt")
				case "foreign":
					data["service"] = "alerts"
				}
				json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			defer srv.Close()
			got, err := (&ClosureClient{BaseURL: srv.URL}).ServiceClosure(context.Background(), "insider", now)
			valid := mode == "open" || mode == "scheduled"
			if valid != (err == nil) {
				t.Fatal(got, err)
			}
			if valid && (got == nil || got.Service != "insider" || (got.ClosesAt != nil) != (mode == "scheduled")) {
				t.Fatal(got)
			}
		})
	}
}
