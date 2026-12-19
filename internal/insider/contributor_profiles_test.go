package insider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestContributorAvatarsUsePublicProfilesWithoutChangingCredits(t *testing.T) {
	const noPhotoID = "78f440aa-98c7-4706-ab9c-25f1dbf5d1a1"
	var calls atomic.Int32
	profiles := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials sent to public profile lookup")
		}
		switch r.URL.Path {
		case "/api/v1/people/" + profileAuthorID:
			fmt.Fprint(w, publicAuthorJSON("Current profile name", "/photos/supporter.jpg"))
		case "/api/v1/people/" + noPhotoID:
			fmt.Fprintf(w, `{"data":{"id":%q,"public_id":"reader-two","name":"Reader Two","avatar_url":"","profile_url":"/whois/reader-two"}}`, noPhotoID)
		default:
			t.Error("lookup for a private/unrelated identity", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer profiles.Close()
	ctx := context.Background()
	p := testPublication()
	p.Access, p.PublicAt = AccessMembers, nil
	store := NewMemoryStore(p)
	campaign, _ := NewOpenAccessCampaign(p.ID, DefaultArticleUnlockCents, 0)
	if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, campaign); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{profileAuthorID, noPhotoID, randomUUID()} {
		e := OpenAccessContributionEvent{EventID: fmt.Sprint("contribution-", i), PublicationID: p.ID, Kind: OpenAccessSettled, Source: OpenAccessDirectFunding, SourceReference: fmt.Sprint("order-", i), PersonID: id, AmountCents: 100, OccurredAt: time.Now()}
		if i < 2 {
			e.PublicCredit = &PublicAccessCredit{PersonID: id, Name: fmt.Sprint("Original reader ", i+1)}
		}
		if _, _, err := store.ApplyOpenAccessEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	server := profileTestServer(profiles.URL, store)
	for _, reached := range []bool{false, true} {
		if reached {
			_, _, err := store.ApplyOpenAccessEvent(ctx, OpenAccessContributionEvent{EventID: "remaining", PublicationID: p.ID, Kind: OpenAccessSettled, Source: OpenAccessDirectFunding, SourceReference: "remaining-order", PersonID: randomUUID(), AmountCents: campaign.TargetCents - 300, OccurredAt: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
		}
		before, _ := store.OpenAccessCampaign(ctx, p.ID)
		w := httptest.NewRecorder()
		server.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/p/"+p.Slug, nil))
		html := w.Body.String()
		if w.Code != 200 || !strings.Contains(html, `src="`+profiles.URL+`/photos/supporter.jpg"`) || !strings.Contains(html, `href="`+profiles.URL+`/whois/tuma"`) {
			t.Fatal("public avatar/profile missing", reached, w.Code)
		}
		if !strings.Contains(html, "Original reader 1") || !strings.Contains(html, "Original reader 2") || strings.Contains(html, "Current profile name") || strings.Contains(html, "private@example.com") {
			t.Fatal("historical credit changed or private profile data leaked")
		}
		if strings.Count(html, `class="open-access-contributor"`) != 2 {
			t.Fatal("private payer shown or public contributor missing")
		}
		after, _ := store.OpenAccessCampaign(ctx, p.ID)
		if !reflect.DeepEqual(before, after) {
			t.Fatal("display lookup changed contribution record")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("profile cache not reused: %d calls", calls.Load())
	}
	// A warm public-profile cache must not restore a deleted contributor's photo.
	if err := store.BeginAccountDeletion(ctx, profileAuthorID, "account-deleted:"+profileAuthorID, time.Now()); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	server.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/p/"+p.Slug, nil))
	html := w.Body.String()
	if w.Code != 200 || strings.Contains(html, "/photos/supporter.jpg") || strings.Contains(html, "/whois/tuma") || !strings.Contains(html, "Original reader 1") {
		t.Fatal("deleted profile was restored from cache")
	}
	if calls.Load() != 2 {
		t.Fatal("deleted profile was looked up again")
	}
}

func TestContributorAvatarUnavailableKeepsInitials(t *testing.T) {
	profiles := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unavailable", 503) }))
	defer profiles.Close()
	server := profileTestServer(profiles.URL, NewMemoryStore())
	credit := PublicAccessCredit{PersonID: profileAuthorID, Name: "Original reader", ProfileURL: profiles.URL + "/whois/tuma"}
	got := server.displayContributor(context.Background(), credit)
	if got.Name != credit.Name || got.ProfileURL != credit.ProfileURL || got.PhotoURL != "" {
		t.Fatal("missing photo did not retain fallback", got)
	}
}
