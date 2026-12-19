package insider

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

var (
	ErrOpenAccessConflict = errors.New("open access event conflicts with existing evidence")
	ErrOpenAccessLocked   = errors.New("open access campaign is locked")
)

const (
	AnnualMembershipCents          int64 = 21_000
	DefaultArticleUnlockCents      int64 = 210
	DefaultOpenAccessTargetCents   int64 = 210_000
	MaximumOpenAccessAmountCents   int64 = 100_000_000
	OpenAccessMembershipMultiplier       = 10
	OpenAccessArticleMultiplier          = 1_000
)

type OpenAccessCampaignState string

const (
	OpenAccessFunding  OpenAccessCampaignState = "funding"
	OpenAccessUnlocked OpenAccessCampaignState = "unlocked"
)

type OpenAccessCampaign struct {
	PublicationID             string
	State                     OpenAccessCampaignState
	TargetCents               int64
	ArticlePriceCents         int64
	ProductionCostCents       int64
	FundedCents               int64
	ContributorCount          int
	NamedContributors         []PublicAccessCredit
	AnonymousContributorCount int
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
	UnlockedAt                *time.Time
}

func NewOpenAccessCampaign(publicationID string, articlePriceCents, productionCostCents int64) (*OpenAccessCampaign, error) {
	target, err := CalculateOpenAccessTarget(articlePriceCents, productionCostCents)
	if err != nil {
		return nil, err
	}
	return &OpenAccessCampaign{
		PublicationID:       publicationID,
		State:               OpenAccessFunding,
		TargetCents:         target,
		ArticlePriceCents:   articlePriceCents,
		ProductionCostCents: productionCostCents,
	}, nil
}

func CalculateOpenAccessTarget(articlePriceCents, productionCostCents int64) (int64, error) {
	if articlePriceCents <= 0 || articlePriceCents > MaximumOpenAccessAmountCents/OpenAccessArticleMultiplier {
		return 0, errors.New("article price must be between $0.01 and $1,000")
	}
	if productionCostCents < 0 || productionCostCents > MaximumOpenAccessAmountCents*4/5 {
		return 0, errors.New("production cost must be between $0 and $800,000")
	}
	target := int64(OpenAccessMembershipMultiplier) * AnnualMembershipCents
	if unlockTarget := int64(OpenAccessArticleMultiplier) * articlePriceCents; unlockTarget > target {
		target = unlockTarget
	}
	if productionTarget := (productionCostCents*125 + 99) / 100; productionTarget > target {
		target = productionTarget
	}
	return target, nil
}

func (campaign *OpenAccessCampaign) Validate() error {
	if campaign == nil {
		return errors.New("open access campaign is required")
	}
	if strings.TrimSpace(campaign.PublicationID) == "" {
		return errors.New("open access campaign requires a publication")
	}
	minimum, err := CalculateOpenAccessTarget(campaign.ArticlePriceCents, campaign.ProductionCostCents)
	if err != nil {
		return err
	}
	if campaign.TargetCents < minimum || campaign.TargetCents > MaximumOpenAccessAmountCents {
		return fmt.Errorf("open access target must be between %s and %s", FormatUSD(minimum), FormatUSD(MaximumOpenAccessAmountCents))
	}
	if campaign.State != OpenAccessFunding && campaign.State != OpenAccessUnlocked {
		return errors.New("open access campaign state is invalid")
	}
	if campaign.FundedCents < 0 || campaign.ContributorCount < 0 || campaign.AnonymousContributorCount < 0 {
		return errors.New("open access campaign totals cannot be negative")
	}
	return nil
}

func (campaign *OpenAccessCampaign) RemainingCents() int64 {
	if campaign == nil || campaign.FundedCents >= campaign.TargetCents {
		return 0
	}
	return campaign.TargetCents - campaign.FundedCents
}

func (campaign *OpenAccessCampaign) ProgressPercent() int {
	if campaign == nil || campaign.TargetCents <= 0 {
		return 0
	}
	percent := campaign.FundedCents * 100 / campaign.TargetCents
	if percent > 100 {
		return 100
	}
	return int(percent)
}

type OpenAccessContributionSource string

const (
	OpenAccessAnnualMembership  OpenAccessContributionSource = "annual_membership"
	OpenAccessMonthlyMembership OpenAccessContributionSource = "monthly_membership"
	OpenAccessArticleUnlock     OpenAccessContributionSource = "article_unlock"
	OpenAccessDirectFunding     OpenAccessContributionSource = "direct_funding"
	OpenAccessLightningTip      OpenAccessContributionSource = "lightning_tip"
)

type OpenAccessEventKind string

const (
	OpenAccessSettled  OpenAccessEventKind = "settled"
	OpenAccessReversed OpenAccessEventKind = "reversed"
)

type OpenAccessContributionEvent struct {
	AccessAction    string
	EventID         string
	PublicationID   string
	Kind            OpenAccessEventKind
	Source          OpenAccessContributionSource
	SourceReference string
	PersonID        string
	AmountCents     int64
	ReversesEventID string
	PublicCredit    *PublicAccessCredit
	OccurredAt      time.Time
	AccessStartsAt  time.Time
	AccessEndsAt    time.Time
}

func (event OpenAccessContributionEvent) Validate() error {
	if event.AccessAction != "" && (event.Kind != OpenAccessReversed || !event.Source.membership() || (event.AccessAction != "retain" && event.AccessAction != "revoke")) {
		return errors.New("invalid funding refund access action")
	}
	if strings.TrimSpace(event.EventID) == "" || len(event.EventID) > 200 {
		return errors.New("open access event requires a bounded event ID")
	}
	if strings.TrimSpace(event.PublicationID) == "" || strings.TrimSpace(event.SourceReference) == "" || len(event.SourceReference) > 200 {
		return errors.New("open access event requires a publication and source reference")
	}
	if strings.TrimSpace(event.PersonID) == "" && event.Source != OpenAccessLightningTip {
		return errors.New("open access event requires a bitcoin++ person ID")
	}
	if event.Kind != OpenAccessSettled && event.Kind != OpenAccessReversed {
		return errors.New("open access event kind is invalid")
	}
	if !event.Source.membership() && event.Source != OpenAccessArticleUnlock && event.Source != OpenAccessDirectFunding && event.Source != OpenAccessLightningTip {
		return errors.New("open access contribution source is invalid")
	}
	zeroRefund := event.Kind == OpenAccessReversed && event.Source.membership() && event.AccessAction != ""
	if event.AmountCents < 0 || (event.AmountCents == 0 && event.Source != OpenAccessLightningTip && !zeroRefund) || event.AmountCents > MaximumOpenAccessAmountCents {
		return errors.New("open access contribution amount is invalid")
	}
	if event.Kind == OpenAccessReversed && strings.TrimSpace(event.ReversesEventID) == "" {
		return errors.New("reversal requires the settled event ID")
	}
	if event.Kind == OpenAccessSettled && strings.TrimSpace(event.ReversesEventID) != "" {
		return errors.New("settled event cannot reverse another event")
	}
	if event.PublicCredit != nil {
		if event.Kind != OpenAccessSettled || strings.TrimSpace(event.PublicCredit.PersonID) == "" || event.PublicCredit.PersonID != event.PersonID || strings.TrimSpace(event.PublicCredit.Name) == "" {
			return errors.New("public credit must be a confirmed snapshot of the contributing bitcoin++ person")
		}
	}
	if event.Kind == OpenAccessSettled && event.Source.membership() {
		if event.AccessStartsAt.IsZero() || event.AccessEndsAt.IsZero() || !event.AccessEndsAt.After(event.AccessStartsAt) {
			return errors.New("membership contribution requires a valid access period")
		}
	} else if !event.AccessStartsAt.IsZero() || !event.AccessEndsAt.IsZero() {
		return errors.New("only settled memberships may include an access period")
	}
	return nil
}

func (source OpenAccessContributionSource) membership() bool {
	return source == OpenAccessAnnualMembership || source == OpenAccessMonthlyMembership
}

func FormatUSD(cents int64) string {
	negative := cents < 0
	if negative {
		cents = -cents
	}
	dollars := strconv.FormatInt(cents/100, 10)
	for index := len(dollars) - 3; index > 0; index -= 3 {
		dollars = dollars[:index] + "," + dollars[index:]
	}
	formatted := "$" + dollars
	if remainder := cents % 100; remainder != 0 {
		formatted += fmt.Sprintf(".%02d", remainder)
	}
	if negative {
		return "-" + formatted
	}
	return formatted
}

func cloneOpenAccessCampaign(campaign *OpenAccessCampaign) *OpenAccessCampaign {
	if campaign == nil {
		return nil
	}
	clone := *campaign
	clone.NamedContributors = append([]PublicAccessCredit(nil), campaign.NamedContributors...)
	if campaign.UnlockedAt != nil {
		unlockedAt := *campaign.UnlockedAt
		clone.UnlockedAt = &unlockedAt
	}
	return &clone
}
