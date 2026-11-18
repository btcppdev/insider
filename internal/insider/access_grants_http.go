package insider

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type accessGrantForm struct {
	GrantType       string
	PersonID        string
	Benefit         AccessBenefit
	PublicationID   string
	SourceReference string
	StartsAt        string
	EndsAt          string
	Reason          string
}

type accessGrantRow struct {
	Grant     *AccessGrant
	TypeLabel string
	Status    string
	StartsAt  string
	EndsAt    string
	CreatedAt string
	RevokedAt string
	CanRevoke bool
}

type accessGrantPage struct {
	Form         accessGrantForm
	Grants       []accessGrantRow
	Publications []*Publication
}

func (server *Server) accessGrants(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	form := accessGrantForm{
		GrantType: "complimentary", Benefit: BenefitMembership,
		StartsAt: time.Now().In(server.location).Format("2006-01-02T15:04"),
	}
	server.renderAccessGrants(w, r, user, form, "")
}

func (server *Server) createAccessGrant(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid access grant", http.StatusBadRequest)
		return
	}
	form := accessGrantForm{
		GrantType: strings.TrimSpace(r.FormValue("grant_type")), PersonID: strings.TrimSpace(r.FormValue("person_id")),
		Benefit: AccessBenefit(strings.TrimSpace(r.FormValue("benefit"))), PublicationID: strings.TrimSpace(r.FormValue("publication_id")),
		SourceReference: strings.TrimSpace(r.FormValue("source_reference")), StartsAt: strings.TrimSpace(r.FormValue("starts_at")),
		EndsAt: strings.TrimSpace(r.FormValue("ends_at")), Reason: strings.TrimSpace(r.FormValue("reason")),
	}
	grant := &AccessGrant{
		PersonID: form.PersonID, Benefit: form.Benefit, PublicationID: form.PublicationID,
		SourceReference: form.SourceReference, CreatedBy: user.PersonID, Reason: form.Reason,
	}
	grant.SourceKind, grant.PolicyKey = policyGrantType(form.GrantType)
	if grant.Benefit == BenefitMembership {
		grant.PublicationID = ""
	}
	var err error
	grant.StartsAt, err = server.parseEditorialTime(form.StartsAt)
	if err == nil && form.EndsAt != "" {
		var end time.Time
		end, err = server.parseEditorialTime(form.EndsAt)
		grant.EndsAt = &end
	}
	if err == nil {
		_, err = server.store.CreatePolicyAccessGrant(r.Context(), grant)
	}
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		server.renderAccessGrants(w, r, user, form, accessGrantError(err))
		return
	}
	http.Redirect(w, r, "/studio/access?notice="+url.QueryEscape("Access grant recorded. Its source and rationale are now part of the audit history."), http.StatusSeeOther)
}

func (server *Server) revokeAccessGrant(w http.ResponseWriter, r *http.Request) {
	user := server.requireEditor(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid revocation", http.StatusBadRequest)
		return
	}
	reason := strings.TrimSpace(r.FormValue("reason"))
	changed, err := server.store.RevokePolicyAccessGrant(r.Context(), r.PathValue("id"), user.PersonID, reason, time.Now().UTC())
	if err != nil {
		http.Error(w, accessGrantError(err), http.StatusBadRequest)
		return
	}
	notice := "Access grant revoked. The original record and revocation audit trail were preserved."
	if !changed {
		notice = "That access grant was already revoked; its original audit record was left unchanged."
	}
	http.Redirect(w, r, "/studio/access?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

func (server *Server) renderAccessGrants(w http.ResponseWriter, r *http.Request, user *User, form accessGrantForm, formError string) {
	grants, err := server.store.ListAccessGrants(r.Context(), 200)
	if err != nil {
		server.internalError(w, err)
		return
	}
	publications, err := server.store.List(r.Context(), true)
	if err != nil {
		server.internalError(w, err)
		return
	}
	now := time.Now().UTC()
	rows := make([]accessGrantRow, 0, len(grants))
	for _, grant := range grants {
		status := "active"
		if grant.RevokedAt != nil {
			status = "revoked"
		} else if grant.StartsAt.After(now) {
			status = "scheduled"
		} else if grant.EndsAt != nil && !grant.EndsAt.After(now) {
			status = "expired"
		}
		row := accessGrantRow{
			Grant: grant, TypeLabel: accessGrantTypeLabel(grant), Status: status,
			StartsAt: server.accessGrantTime(grant.StartsAt), CreatedAt: server.accessGrantTime(grant.CreatedAt),
			CanRevoke: grant.SourceKind != AccessSourceCommerce && grant.RevokedAt == nil,
		}
		if grant.EndsAt != nil {
			row.EndsAt = server.accessGrantTime(*grant.EndsAt)
		}
		if grant.RevokedAt != nil {
			row.RevokedAt = server.accessGrantTime(*grant.RevokedAt)
		}
		rows = append(rows, row)
	}
	server.render(w, r, "access_grants.tmpl", pageData{
		Title: "Access grants · Insider", User: user, Notice: r.URL.Query().Get("notice"), FormError: formError,
		AccessGrantPage: &accessGrantPage{Form: form, Grants: rows, Publications: publications},
	})
}

func (server *Server) accessGrantTime(value time.Time) string {
	return value.In(server.location).Format("Jan 2, 2006 · 3:04 PM MST")
}

func policyGrantType(value string) (AccessSourceKind, string) {
	switch value {
	case "complimentary":
		return AccessSourceManual, AccessPolicyComplimentary
	case "trial":
		return AccessSourcePromotion, AccessPolicyTrial
	case "substack_paid_through":
		return AccessSourceLegacyImport, AccessPolicySubstackImport
	case "ticket_bundle":
		return AccessSourceBTCPPBenefit, AccessPolicyTicketBundle
	case "contributor":
		return AccessSourceBTCPPBenefit, AccessPolicyContributor
	default:
		return "", ""
	}
}

func accessGrantTypeLabel(grant *AccessGrant) string {
	if grant == nil {
		return "Unknown"
	}
	switch grant.PolicyKey {
	case AccessPolicyPaidMembership:
		return "Paid membership"
	case AccessPolicyArticlePurchase:
		return "Article purchase"
	case AccessPolicyComplimentary:
		return "Complimentary"
	case AccessPolicyTrial:
		return "Trial"
	case AccessPolicySubstackImport:
		return "Substack paid-through"
	case AccessPolicyTicketBundle:
		return "bitcoin++ ticket benefit"
	case AccessPolicyContributor:
		return "Contributor benefit"
	default:
		return grant.PolicyKey
	}
}

func accessGrantError(err error) string {
	switch {
	case errors.Is(err, ErrAccessGrantConflict):
		return "That source reference is already attached to a different grant. Review the existing audit record instead of overwriting it."
	case errors.Is(err, ErrCommerceGrant):
		return "Paid access can only be changed by a verified Stripe or OpenNode settlement or reversal."
	case errors.Is(err, ErrNotFound):
		return "The selected article or access grant could not be found."
	default:
		return err.Error()
	}
}
