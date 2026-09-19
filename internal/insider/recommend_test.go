package insider

import (
	"context"
	"testing"
	"time"
)

func TestRecommendPrioritizesSharedTopics(t *testing.T) {
	now := time.Now()
	current := &Publication{ID: "current", Slug: "current", Kind: KindArticle, Status: StatusPublished, Access: AccessPublic, Title: "Current", Tags: []string{"policy"}, Authors: []Author{{PersonID: "one"}}, UpdatedAt: now, PublishedAt: &now}
	related := &Publication{ID: "related", Slug: "related", Kind: KindArticle, Status: StatusPublished, Access: AccessPublic, Title: "Related", Tags: []string{"policy"}, Authors: []Author{{PersonID: "two"}}, UpdatedAt: now.Add(-24 * time.Hour), PublishedAt: pointerTime(now.Add(-24 * time.Hour))}
	recent := &Publication{ID: "recent", Slug: "recent", Kind: KindArticle, Status: StatusPublished, Access: AccessPublic, Title: "Recent", Tags: []string{"wallets"}, Authors: []Author{{PersonID: "two"}}, UpdatedAt: now, PublishedAt: &now}
	got, err := Recommend(context.Background(), NewMemoryStore(current, recent, related), current, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "related" {
		t.Fatalf("unexpected recommendations: %#v", got)
	}
}

func pointerTime(value time.Time) *time.Time { return &value }
