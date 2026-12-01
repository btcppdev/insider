package insider

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"regexp"
	"time"
)

// This endpoint issues a fixed calendar-year benefit, never a paid-membership
// receipt. Only the shared commerce service can call it after pass settlement.
func (server *Server) seasonPassBenefit(w http.ResponseWriter, r *http.Request) {
	if !constantTimeBearer(r.Header.Get("Authorization"), server.config.CommerceFulfillmentToken) {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		http.Error(w, "Expected JSON", 415)
		return
	}
	var p struct {
		PassID   string `json:"pass_id"`
		PersonID string `json:"person_id"`
		Season   int    `json:"season"`
		Active   *bool  `json:"active"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || ensureJSONEnd(d) != nil || p.Season != 2027 || p.Active == nil || !seasonBenefitID.MatchString(p.PassID) || !seasonBenefitID.MatchString(p.PersonID) {
		http.Error(w, "Invalid season benefit", 400)
		return
	}
	start, end := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
	grant := &AccessGrant{PersonID: p.PersonID, Benefit: BenefitMembership, SourceKind: AccessSourceBTCPPBenefit, SourceReference: "seasonpass.2027:" + p.PassID, PolicyKey: AccessPolicyTicketBundle, StartsAt: start, EndsAt: &end, CreatedBy: "btcpp-season-pass", Reason: "2027 season pass: calendar-year Insider Edition benefit"}
	_, err = server.store.CreatePolicyAccessGrant(r.Context(), grant)
	if errors.Is(err, ErrAccessGrantConflict) {
		http.Error(w, "Benefit already exists with different details", 409)
		return
	}
	if err != nil {
		server.internalError(w, err)
		return
	}
	if !*p.Active {
		if _, err = server.store.RevokePolicyAccessGrant(r.Context(), grant.ID, "btcpp-season-pass", "Season-pass eligibility ended.", time.Now().UTC()); err != nil {
			server.internalError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

var seasonBenefitID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
