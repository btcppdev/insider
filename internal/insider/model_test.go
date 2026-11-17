package insider

import (
	"strings"
	"testing"
	"time"
)

func TestInsiderRoles(t *testing.T) {
	cases := []struct {
		roles       []string
		write, edit bool
	}{
		{[]string{"insider-reporter"}, true, false}, {[]string{"insider-contributor"}, true, false},
		{[]string{"insider-writer"}, true, false}, // Compatibility with sessions established before the role migration.
		{[]string{"insider-editor"}, true, true}, {[]string{"global-admin"}, true, true}, {[]string{"dev26:admin"}, false, false},
	}
	for _, test := range cases {
		user := &User{Roles: test.roles}
		if user.CanWrite() != test.write || user.CanEdit() != test.edit {
			t.Fatalf("roles %v: write=%v edit=%v", test.roles, user.CanWrite(), user.CanEdit())
		}
	}
}

func TestPodcastRequiresCompleteEnclosure(t *testing.T) {
	publication := &Publication{Slug: "episode", Title: "Episode", Kind: KindPodcast, Access: AccessPublic, Series: SeriesPodcasts, Authors: []Author{{PersonID: "author"}}}
	if err := publication.Validate(); err == nil {
		t.Fatal("podcast without media passed validation")
	}
	publication.Media = &Media{URL: "https://cdn.example/episode.mp3", MIMEType: "audio/mpeg", Bytes: 42}
	if err := publication.Validate(); err != nil {
		t.Fatalf("valid podcast failed: %v", err)
	}
}

func TestVideoRequiresPlayablePrimaryMedia(t *testing.T) {
	publication := &Publication{Slug: "video", Title: "Video", Kind: KindVideo, Access: AccessPublic, Series: SeriesFridayShow, Authors: []Author{{PersonID: "author"}}}
	if err := publication.Validate(); err == nil || !strings.Contains(err.Error(), "uploaded video or a YouTube embed") {
		t.Fatalf("video without playable media validation = %v", err)
	}
	publication.Markdown = `[Watch](https://youtu.be/voEbAeS_B5w "youtube-embed")`
	if err := publication.Validate(); err != nil {
		t.Fatalf("YouTube-backed video failed validation: %v", err)
	}
	publication.Markdown = "Notes only."
	publication.Media = &Media{URL: "https://cdn.example/video.mp4", MIMEType: "video/mp4", Bytes: 42}
	if err := publication.Validate(); err != nil {
		t.Fatalf("uploaded video failed validation: %v", err)
	}
	publication.Media.MIMEType = "audio/mpeg"
	if err := publication.Validate(); err == nil || !strings.Contains(err.Error(), "video MIME type") {
		t.Fatalf("audio attachment accepted for video publication: %v", err)
	}
}

func TestPublicationAccessPolicyIsExplicitAndTimeAware(t *testing.T) {
	now := time.Date(2026, time.September, 12, 12, 0, 0, 0, time.UTC)
	publicAt := now.Add(time.Hour)
	publication := &Publication{ID: "article-1", Access: AccessSubscribers, Series: SeriesBitcoinCore, PublicAt: &publicAt}
	if publication.EffectiveAccess(now) != AccessSubscribers || (&User{}).CanRead(publication, now) {
		t.Fatal("non-subscriber received subscriber-first publication")
	}
	if !(&User{Subscriber: true}).CanRead(publication, now) || !(&User{Membership: MemberActive}).CanRead(publication, now) {
		t.Fatal("subscriber or member was denied subscriber-first publication")
	}
	if publication.EffectiveAccess(publicAt) != AccessPublic || !(*User)(nil).CanRead(publication, publicAt) {
		t.Fatal("timed release did not enter the open archive")
	}
	if label, explanation := publication.AccessLabel(now), publication.AccessExplanation(now); label != "Free subscribers" || !strings.Contains(explanation, "enters the open archive") {
		t.Fatalf("unclear access presentation: %q %q", label, explanation)
	}
}

func TestFundedPublicAccessCreditsTheBitcoinPlusPlusPerson(t *testing.T) {
	now := time.Date(2026, time.September, 14, 12, 0, 0, 0, time.UTC)
	publicAt := now.Add(time.Hour)
	publication := &Publication{
		Access:   AccessMembers,
		PublicAt: &publicAt,
		PublicAccessCredit: &PublicAccessCredit{
			PersonID: "person-21", Name: "Ada Nakamoto", ProfileURL: "https://btcpp.dev/whois/ada",
		},
	}
	if got := publication.AccessLabel(now); got != "Insider members" {
		t.Fatalf("credit appeared before the funded public release: %q", got)
	}
	if got := publication.AccessLabel(publicAt); got != "Open access · Funded by Ada Nakamoto" {
		t.Fatalf("funded access label = %q", got)
	}
	if got := publication.AccessExplanation(publicAt); got != "Ada Nakamoto funded public access to this article." {
		t.Fatalf("funded access explanation = %q", got)
	}
}

func TestPublicAccessCreditRequiresPublicBitcoinPlusPlusIdentity(t *testing.T) {
	publication := testPublication()
	publication.PublicAccessCredit = &PublicAccessCredit{Name: "Ada Nakamoto"}
	if err := publication.Validate(); err == nil || !strings.Contains(err.Error(), "person ID") {
		t.Fatalf("credit without person ID validation = %v", err)
	}
	publication.PublicAccessCredit = &PublicAccessCredit{PersonID: "person-21"}
	if err := publication.Validate(); err == nil || !strings.Contains(err.Error(), "display name") {
		t.Fatalf("credit without display name validation = %v", err)
	}
}

func TestBreakingAndSecurityStoriesRequirePermanentPaywallAcknowledgement(t *testing.T) {
	publication := testPublication()
	publication.Access = AccessMembers
	publication.Tags = []string{"security"}
	if !publication.RequiresPermanentPaywallAcknowledgement() {
		t.Fatal("permanent security paywall did not require acknowledgement")
	}
	if err := publication.ValidatePublicationPolicy(); err == nil {
		t.Fatal("unacknowledged permanent security paywall passed publication policy")
	}
	publication.PermanentPaywallAcknowledged = true
	if err := publication.ValidatePublicationPolicy(); err != nil {
		t.Fatalf("acknowledged permanent paywall failed: %v", err)
	}
	publicAt := time.Now().UTC().Add(24 * time.Hour)
	publication.PermanentPaywallAcknowledged = false
	publication.PublicAt = &publicAt
	if publication.RequiresPermanentPaywallAcknowledgement() || publication.ValidatePublicationPolicy() != nil {
		t.Fatal("time-limited member-first security story required permanent-paywall acknowledgement")
	}
}

func TestPreviewBreakRequiresContentOnBothSides(t *testing.T) {
	publication := testPublication()
	publication.Markdown = EditorPreviewBreak + "\n\nOnly protected text."
	if err := publication.Validate(); err == nil || !strings.Contains(err.Error(), "before and after") {
		t.Fatalf("invalid preview break validation = %v", err)
	}
	publication.Markdown = "Visible text.\n\n" + EditorPreviewBreak + "\n\nProtected text.\n\n" + EditorPreviewBreak
	if err := publication.Validate(); err == nil || !strings.Contains(err.Error(), "only one") {
		t.Fatalf("duplicate preview break validation = %v", err)
	}
}

func TestPublicationAccessAcceptsMembershipOrOneTimeEntitlement(t *testing.T) {
	if (&User{Membership: MemberNone}).CanReadPublication("article-1") {
		t.Fatal("user without membership or entitlement received access")
	}
	if !(&User{Membership: MemberActive}).CanReadPublication("article-1") {
		t.Fatal("active member was denied access")
	}
	if !(&User{Membership: MemberNone, EntitledPublicationIDs: []string{"article-1"}}).CanReadPublication("article-1") {
		t.Fatal("one-time purchaser was denied access")
	}
	if (&User{Membership: MemberNone, EntitledPublicationIDs: []string{"article-2"}}).CanReadPublication("article-1") {
		t.Fatal("entitlement to another publication granted access")
	}
}
