package insider

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestDeleteDraftMemory(t *testing.T)   { testDeleteDraft(t, NewMemoryStore()) }
func TestDeleteDraftPostgres(t *testing.T) { testDeleteDraft(t, sessionTestStore(t)) }

func testDeleteDraft(t *testing.T, store Store) {
	ctx := context.Background()
	owner := editorialUser("reporter", "insider-reporter")
	editor := editorialUser("editor", "insider-editor")
	newDraft := func() *Publication {
		p := defaultPublicationTemplate().Content.Draft(owner)
		p.Slug = "delete-" + randomID()
		p.Contributors = []Author{{PersonID: "contributor", Name: "Contributor"}}
		if err := store.SaveEditorial(ctx, p, owner, time.Time{}); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := newDraft()
	for _, u := range []*User{nil, editorialUser("reader", ""), editorialUser("contributor", "insider-contributor"), editorialUser("other", "insider-reporter")} {
		if err := store.DeleteDraft(ctx, p.ID, u, p.UpdatedAt); !errors.Is(err, ErrEditorialForbidden) {
			t.Fatalf("unauthorized deletion: %v", err)
		}
	}
	oldVersion := p.UpdatedAt
	p.Title = "Another editor changed this draft"
	if err := store.SaveEditorial(ctx, p, editor, oldVersion); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDraft(ctx, p.ID, owner, oldVersion); !errors.Is(err, ErrEditorialConflict) {
		t.Fatalf("stale deletion: %v", err)
	}
	if _, _, err := store.UpdateDraftReview(ctx, p.ID, owner, DraftReviewCommand{Action: "comment", Body: "An editorial note"}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteDraft(ctx, p.ID, owner, p.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetByID(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted draft still accessible", err)
	}
	if _, err := store.GetBySlug(ctx, p.Slug); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted slug still accessible", err)
	}
	if err := store.SaveEditorial(ctx, p, owner, p.UpdatedAt); !errors.Is(err, ErrNotFound) && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("stale save recreated draft", err)
	}
	if _, _, err := store.UpdateDraftReview(ctx, p.ID, owner, DraftReviewCommand{Action: "comment", Body: "Too late"}); !errors.Is(err, ErrNotFound) && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal("review recreated draft", err)
	}
	items, err := store.List(ctx, true)
	if err != nil || len(items) != 0 {
		t.Fatal("draft remains in listing", err)
	}
	stories, err := store.Stories(ctx)
	if err != nil || len(stories) != 0 {
		t.Fatal("story card remains", err)
	}
	if pg, ok := store.(*PostgresStore); ok {
		var count int
		if err := pg.pool.QueryRow(ctx, `SELECT count(*) FROM insider_draft_reviews WHERE publication_id=$1::uuid`, p.ID).Scan(&count); err != nil || count != 0 {
			t.Fatal("review history remains", err)
		}
	}

	t.Run("editor can delete review draft", func(t *testing.T) {
		p := newDraft()
		p.Status = StatusReview
		if err := store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		if err := store.DeleteDraft(ctx, p.ID, editor, p.UpdatedAt); err != nil {
			t.Fatal(err)
		}
	})
	for _, status := range []PublicationStatus{StatusScheduled, StatusPublished, StatusDraft} {
		t.Run("protect "+string(status), func(t *testing.T) {
			p := newDraft()
			p.Status = status
			now := time.Now().UTC()
			later := now.Add(time.Hour)
			if status == StatusScheduled {
				p.PublishAt = &later
			} else {
				p.PublishedAt = &now
			}
			if err := store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
				t.Fatal(err)
			}
			if err := store.DeleteDraft(ctx, p.ID, editor, p.UpdatedAt); !errors.Is(err, ErrDraftDeleteState) {
				t.Fatal("deleted scheduled or previously published post", err)
			}
		})
	}
	t.Run("delivery records survive", func(t *testing.T) {
		p := newDraft()
		if err := store.ReplaceDeliveries(ctx, p.ID, []*Delivery{{PublicationID: p.ID, Destination: DestinationEmail, Status: DeliveryPending, IdempotencyKey: "delete:" + p.ID, MaxAttempts: 8, AvailableAt: time.Now().UTC()}}); err != nil {
			t.Fatal(err)
		}
		if err := store.DeleteDraft(ctx, p.ID, editor, p.UpdatedAt); !errors.Is(err, ErrDraftDeleteHistory) {
			t.Fatal("deleted delivery history", err)
		}
	})
	t.Run("unfunded goal can be deleted", func(t *testing.T) {
		p := newDraft()
		p.Access = AccessMembers
		if err := store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, &OpenAccessCampaign{TargetCents: 210000, ArticlePriceCents: 210}); err != nil {
			t.Fatal(err)
		}
		p, _ = store.GetByID(ctx, p.ID)
		if err := store.DeleteDraft(ctx, p.ID, editor, p.UpdatedAt); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("access records survive", func(t *testing.T) {
		p := newDraft()
		p.Access = AccessMembers
		if err := store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
			t.Fatal(err)
		}
		if _, err := store.EnsureGiftLink(ctx, p.ID, "reader"); err != nil {
			t.Fatal(err)
		}
		if err := store.ConfigureOpenAccessCampaign(ctx, p.ID, &OpenAccessCampaign{TargetCents: 210000, ArticlePriceCents: 210}); err != nil {
			t.Fatal(err)
		}
		if err := store.DeleteDraft(ctx, p.ID, editor, p.UpdatedAt); !errors.Is(err, ErrDraftDeleteHistory) {
			t.Fatal("deleted access link", err)
		}
		if _, err := store.GetByID(ctx, p.ID); err != nil {
			t.Fatal("failed deletion removed draft", err)
		}
		if _, err := store.OpenAccessCampaign(ctx, p.ID); err != nil {
			t.Fatal("failed deletion removed goal configuration", err)
		}
	})
	for _, expired := range []bool{false, true} {
		t.Run("X staging lease expired="+map[bool]string{true: "yes", false: "no"}[expired], func(t *testing.T) {
			p := newDraft()
			p.Status, p.XFormat, p.Destinations = StatusScheduled, "article", []Destination{DestinationWeb, DestinationX}
			at := time.Now().UTC().Add(time.Hour)
			p.PublishAt = &at
			if err := store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
				t.Fatal(err)
			}
			xstore := store.(XArticleStageStore)
			started := time.Now().UTC()
			if expired {
				started = started.Add(-2 * time.Minute)
			}
			stage, claimed, err := xstore.ReserveXArticleStage(ctx, p, "draft-preview", started)
			if err != nil || !claimed {
				t.Fatal("stage reservation failed", err)
			}
			p.Status, p.PublishAt = StatusDraft, nil
			if err := store.SaveEditorial(ctx, p, owner, p.UpdatedAt); err != nil {
				t.Fatal(err)
			}
			if !expired {
				if err := store.DeleteDraft(ctx, p.ID, owner, p.UpdatedAt); !errors.Is(err, ErrDraftDeleteStaging) {
					t.Fatal("deleted active staging", err)
				}
				if err := xstore.CompleteXArticleStage(ctx, stage, "private-article", "", time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.DeleteDraft(ctx, p.ID, owner, p.UpdatedAt); err != nil {
				t.Fatal("could not delete unscheduled draft", err)
			}
			if _, err := xstore.XArticleStage(ctx, p.ID); !errors.Is(err, ErrNotFound) {
				t.Fatal("stage remains", err)
			}
		})
	}
}

func TestDeleteDraftHTTP(t *testing.T) {
	server, store, p, other := editorialFixture(t)
	owner := editorialUser("reporter", "insider-reporter")
	path := "/studio/articles/" + p.ID + "/delete"
	for _, page := range []string{"/studio", "/studio/articles/" + p.ID + "/edit"} {
		r := editorialRequest(t, server, owner, "GET", page, nil)
		if r.Code != 200 || !strings.Contains(r.Body.String(), `href="`+path+`"`) {
			t.Fatalf("missing delete action: %s %d", page, r.Code)
		}
		if strings.Contains(r.Body.String(), `href="/studio/articles/`+other.ID+`/delete"`) {
			t.Fatal("can delete another reporter's draft")
		}
	}
	r := editorialRequest(t, server, owner, "GET", path, nil)
	if r.Code != 200 || !strings.Contains(r.Body.String(), "Delete this draft?") || !strings.Contains(r.Body.String(), "Keep draft") {
		t.Fatal("missing confirmation", r.Code, r.Body.String())
	}
	if _, err := store.GetByID(context.Background(), p.ID); err != nil {
		t.Fatal("GET deleted the draft")
	}
	for _, user := range []*User{editorialUser("other", "insider-reporter"), editorialUser("contributor", "insider-contributor")} {
		if r := editorialRequest(t, server, user, "POST", path, url.Values{"version": {p.UpdatedAt.Format(time.RFC3339Nano)}}); r.Code != 403 {
			t.Fatal("unauthorized delete", r.Code)
		}
	}
	// An authenticated POST without CSRF must leave the draft intact.
	cookies := httptest.NewRecorder()
	server.sessions.Create(cookies, owner)
	req := httptest.NewRequest("POST", path, strings.NewReader(url.Values{"version": {p.UpdatedAt.Format(time.RFC3339Nano)}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, cookie := range cookies.Result().Cookies() {
		req.AddCookie(cookie)
	}
	out := httptest.NewRecorder()
	server.Routes().ServeHTTP(out, req)
	if out.Code != 400 {
		t.Fatal("CSRF accepted", out.Code)
	}
	if got := editorialRequest(t, server, owner, "POST", path, nil); got.Code != 409 {
		t.Fatal("missing version accepted", got.Code)
	}
	if got := editorialRequest(t, server, owner, "POST", path, url.Values{"version": {p.UpdatedAt.Format(time.RFC3339Nano)}}); got.Code != 303 || !strings.Contains(got.Header().Get("Location"), "Draft+deleted") {
		t.Fatal("delete failed", got.Code, got.Body.String())
	}
	if got := editorialRequest(t, server, owner, "GET", "/studio/articles/"+p.ID+"/edit", nil); got.Code != 404 {
		t.Fatal("deleted draft still opens", got.Code)
	}
}
