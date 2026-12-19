package insider

import (
	"encoding/json"
	"net/http"
	"strings"
)

const tipFundingProduct = "insider.article.tip"

// The existing authenticated commerce endpoint accepts the frozen, verified
// funding value. This never grants individual access or changes author shares.
func (server *Server) fulfillTipFunding(w http.ResponseWriter, r *http.Request, p openAccessFulfillmentPayload) {
	id := strings.TrimPrefix(p.SourceReference, "insider-tip:")
	prefix := "opennode:tip:" + id + ":"
	if !lifecycleUUID.MatchString(id) || p.SourceReference != "insider-tip:"+id ||
		p.EventID != prefix+string(p.EventKind) || !lifecycleUUID.MatchString(p.ResourceID) || p.ResourceID != p.ContributionPublicationID ||
		p.Provider != "opennode" || !lifecycleUUID.MatchString(p.ProviderReference) || p.Currency != "USD" ||
		p.AmountCents < 0 || p.AmountCents > MaximumOpenAccessAmountCents || p.SettledSats < MinimumTipSats || p.SettledSats > MaximumTipSats ||
		(p.PersonID != "" && !lifecycleUUID.MatchString(p.PersonID)) || p.OccurredAt.IsZero() || p.QuotedAt.IsZero() ||
		p.QuotedAt.After(p.OccurredAt) || p.TaxCents != 0 || p.PublicCredit != nil || p.CheckoutID != "" ||
		p.GiftLinkID != "" || p.GiftQuantity != 0 || p.GiftIncludeBuyer || p.AccessAction != "" ||
		!p.AccessStartsAt.IsZero() || !p.AccessEndsAt.IsZero() || p.AdjustmentReference != "" ||
		p.AdjustmentAmountCents != 0 || p.AdjustmentAmountSatoshis != 0 || p.AdjustmentReason != "" ||
		p.OrderPublicID != "" || p.BuyerEmail != "" || p.Description != "" || p.MerchantName != "" ||
		(p.EventKind != OpenAccessSettled && p.EventKind != OpenAccessReversed) ||
		(p.EventKind == OpenAccessSettled && p.ReversesEventID != "") ||
		(p.EventKind == OpenAccessReversed && p.ReversesEventID != prefix+"settled") {
		writeJSONError(w, "invalid tip funding event", http.StatusBadRequest)
		return
	}
	campaign, unlocked, err := server.store.ApplyOpenAccessEvent(r.Context(), OpenAccessContributionEvent{
		EventID: p.EventID, PublicationID: p.ContributionPublicationID, Kind: p.EventKind,
		Source: OpenAccessLightningTip, SourceReference: p.SourceReference, PersonID: p.PersonID,
		AmountCents: p.AmountCents, ReversesEventID: p.ReversesEventID, OccurredAt: p.OccurredAt,
	})
	if err != nil {
		server.openAccessJSONError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "unlocked": unlocked, "campaign_state": campaign.State, "funded_cents": campaign.FundedCents, "target_cents": campaign.TargetCents})
}

func (server *Server) articleFunding(w http.ResponseWriter, r *http.Request) {
	publication, err := server.store.GetBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || publication.Status != StatusPublished {
		http.NotFound(w, r)
		return
	}
	campaign, err := server.store.OpenAccessCampaign(r.Context(), publication.ID)
	if err != nil || campaign == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"state": campaign.State, "funded_cents": campaign.FundedCents, "target_cents": campaign.TargetCents, "progress_percent": campaign.ProgressPercent()})
}
