package insider

import (
	"errors"
	"strings"
	"time"
)

type EarningsDestination string

const (
	EarningsToAuthor  EarningsDestination = "author"
	EarningsToCharity EarningsDestination = "charity"
)

// AuthorEarningsPreference is a versioned, prospective instruction. Future
// accrual records must snapshot the preference they used; changing this value
// must never rewrite already-accrued author compensation.
type AuthorEarningsPreference struct {
	ID            string
	PersonID      string
	Destination   EarningsDestination
	CharityID     string
	AllocationBPS int
	SelectedAt    time.Time
}

type ApprovedCharity struct {
	ID          string
	Name        string
	URL         string
	Description string
}

var insiderApprovedCharities = []ApprovedCharity{
	{
		ID: "opensats", Name: "OpenSats", URL: "https://opensats.org/",
		Description: "Supports open-source Bitcoin projects, contributors, education, and research.",
	},
}

func ApprovedCharities() []ApprovedCharity {
	return append([]ApprovedCharity(nil), insiderApprovedCharities...)
}

func ApprovedCharityByID(id string) (ApprovedCharity, bool) {
	id = strings.TrimSpace(id)
	for _, charity := range insiderApprovedCharities {
		if charity.ID == id {
			return charity, true
		}
	}
	return ApprovedCharity{}, false
}

func DefaultAuthorEarningsPreference(personID string) *AuthorEarningsPreference {
	return &AuthorEarningsPreference{PersonID: personID, Destination: EarningsToAuthor}
}

func (preference *AuthorEarningsPreference) Validate() error {
	if preference == nil || strings.TrimSpace(preference.PersonID) == "" {
		return errors.New("earnings preference requires a bitcoin++ person ID")
	}
	switch preference.Destination {
	case EarningsToAuthor:
		if preference.CharityID != "" || preference.AllocationBPS != 0 {
			return errors.New("author payout preference cannot include a charity allocation")
		}
	case EarningsToCharity:
		if _, ok := ApprovedCharityByID(preference.CharityID); !ok {
			return errors.New("choose an approved charitable recipient")
		}
		if preference.AllocationBPS != 10_000 {
			return errors.New("the initial charity pilot supports a 100% allocation")
		}
	default:
		return errors.New("choose an earnings destination")
	}
	return nil
}

func cloneAuthorEarningsPreference(preference *AuthorEarningsPreference) *AuthorEarningsPreference {
	if preference == nil {
		return nil
	}
	clone := *preference
	return &clone
}
