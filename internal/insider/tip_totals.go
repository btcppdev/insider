package insider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

type tipTotal struct {
	AmountSats int64 `json:"amount_sats"`
	TipCount   int64 `json:"tip_count"`
}

func (server *Server) tipTotals(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !server.tipsEnabled() {
		writeJSONError(w, "Tip totals are unavailable", http.StatusServiceUnavailable)
		return
	}
	slugs := r.URL.Query()["slug"]
	if len(slugs) == 0 || len(slugs) > 50 {
		writeJSONError(w, "Request between one and fifty articles", http.StatusBadRequest)
		return
	}
	byID := make(map[string]string)
	for _, slug := range slugs {
		p, err := server.store.GetBySlug(r.Context(), slug)
		if err != nil || p.Status != StatusPublished || p.Kind == KindDigest {
			http.NotFound(w, r)
			return
		}
		byID[p.ID] = slug
	}
	endpoint, err := url.Parse(server.config.TipEndpoint)
	if err != nil {
		writeJSONError(w, "Tip totals are unavailable", http.StatusServiceUnavailable)
		return
	}
	endpoint.Path = path.Join(path.Dir(strings.TrimRight(endpoint.Path, "/")), "tip-totals")
	endpoint.RawPath, endpoint.Fragment = "", ""
	query := url.Values{}
	for id := range byID {
		query.Add("publication_id", id)
	}
	endpoint.RawQuery = query.Encode()
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var upstream struct {
		Totals map[string]struct {
			AmountSats *int64 `json:"amount_sats"`
			TipCount   *int64 `json:"tip_count"`
		} `json:"totals"`
	}
	if err := server.tipAPI(r.WithContext(ctx), http.MethodGet, endpoint.String(), nil, &upstream); err != nil {
		server.logger.Printf("read article tip totals: %v", err)
		writeJSONError(w, "Tip totals are temporarily unavailable", http.StatusBadGateway)
		return
	}
	totals := make(map[string]tipTotal, len(byID))
	for id, slug := range byID {
		total, ok := upstream.Totals[id]
		if !ok || total.AmountSats == nil || total.TipCount == nil || *total.AmountSats < 0 || *total.TipCount < 0 {
			writeJSONError(w, "Tip totals are temporarily unavailable", http.StatusBadGateway)
			return
		}
		totals[slug] = tipTotal{AmountSats: *total.AmountSats, TipCount: *total.TipCount}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"totals": totals})
}
