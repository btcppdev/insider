package insider

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSubstackReviewedPhasePreferencesAndAssets(t *testing.T) {
	path := writeSubstackTestExport(t, map[string]string{
		"posts.csv":              "post_id,title,type,audience,is_published,post_date\n1.story,Story,newsletter,everyone,true,2026-09-01T10:00:00Z\n2.podcast,Podcast,podcast,everyone,true,2026-09-01T10:00:00Z\n3.draft,,newsletter,only_paid,false,\n",
		"posts/1.story.html":     `<p>Text <img src="https://source.example/image.png" alt="Original caption"></p><a href="https://source.example/image.png">Full size</a>`,
		"email_list.example.csv": "email,active_subscription,expiry,plan,email_disabled,created_at\nold@example.test,true,2099-01-01T00:00:00Z,other,false,2026-09-01T10:00:00Z\nnew@example.test,false,,other,false,2026-09-01T10:00:00Z\n",
	}, true)
	key := func(email string) string {
		h := sha256.Sum256([]byte(email))
		return "email-" + hex.EncodeToString(h[:16])
	}
	config := SubstackImportConfig{
		Phase: "published-articles", DefaultAuthor: &Author{Name: "Guest", LegacyID: "substack:guest"},
		SubscriberStreams:       map[string][]string{key("old@example.test"): {"insider.deep-dives"}, key("new@example.test"): {}},
		SubscriberSections:      map[string][]string{key("old@example.test"): {"Technical Takes"}},
		SubscriberPlanOverrides: map[string]SubstackPlanOverride{key("old@example.test"): {Plan: "yearly", Reason: "Reviewed prior plan"}},
		AssetURLs:               map[string]string{"https://source.example/image.png": "https://media.example/owned.png"},
	}
	now := time.Now().UTC()
	plan, err := BuildSubstackImportPlan(context.Background(), path, config, now)
	if err != nil || plan.Blocking() {
		t.Fatalf("plan: %v %+v", err, plan)
	}
	if len(plan.Posts) != 1 || plan.PostsDeferred != 2 || len(plan.Subscribers) != 2 {
		t.Fatal(plan.Summary())
	}
	if strings.Contains(plan.Posts[0].Publication.Markdown, "source.example") || !strings.Contains(plan.Posts[0].Publication.Markdown, "Original caption") {
		t.Fatal("asset rewrite lost text or source reference", plan.Posts[0].Publication.Markdown)
	}
	if len(plan.Subscribers[1].Streams) != 0 || plan.Subscribers[0].Plan != "yearly" || len(plan.Subscribers[0].SourceSections) != 1 {
		t.Fatal("reader choices were inferred or lost")
	}
	again, err := BuildSubstackImportPlan(context.Background(), path, config, now.Add(time.Hour))
	if err != nil || again.Digest() != plan.Digest() {
		t.Fatal("review digest changed without source changes", err)
	}
	delete(config.SubscriberStreams, key("new@example.test"))
	missing, err := BuildSubstackImportPlan(context.Background(), path, config, now)
	if err != nil || !missing.Blocking() {
		t.Fatal("absent mapping silently treated as consent", err)
	}
}

func substackDryRunConfig() SubstackImportConfig {
	return SubstackImportConfig{Streams: []string{"insider.last-week-in-bitcoin"}, DefaultAuthor: &Author{PersonID: "test-person", PublicID: "reporter", Name: "Reporter", ProfileURL: "https://btcpp.dev/whois/reporter"}}
}

func writeSubstackTestExport(t *testing.T, files map[string]string, zipped bool) string {
	t.Helper()
	root := t.TempDir()
	if zipped {
		path := filepath.Join(root, "export.zip")
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		archive := zip.NewWriter(file)
		for name, data := range files {
			w, err := archive.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.Write([]byte(data)); err != nil {
				t.Fatal(err)
			}
		}
		if err := archive.Close(); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for name, data := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestSubstackDryRunArchive(t *testing.T) {
	for _, zipped := range []bool{false, true} {
		t.Run(map[bool]string{false: "directory", true: "zip"}[zipped], func(t *testing.T) {
			path := writeSubstackTestExport(t, map[string]string{
				"posts.csv":       "post_id,slug,title,type,audience,post_date\n123,original-slug,Original title,newsletter,everyone,2026-09-01T10:00:00Z\n",
				"posts/123.html":  "<h2>Original heading</h2><p>Keep this <strong>story</strong>.</p>",
				"subscribers.csv": "Email,Type,Start date,Expiration date,Status,Unsubscribed at\nfree@example.test,Free,2026-09-01T10:00:00Z,,active,\npaid@example.test,Monthly Subscriber,2026-09-01T10:00:00Z,2027-01-01T00:00:00Z,active,\noptout@example.test,Free,2026-09-01T10:00:00Z,,unsubscribed,2026-10-01T00:00:00Z\n",
			}, zipped)
			plan, err := BuildSubstackImportPlan(context.Background(), path, substackDryRunConfig(), time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC))
			if err != nil {
				t.Fatal(err)
			}
			if plan.Blocking() {
				t.Fatal(plan.Issues)
			}
			s := plan.Summary()
			if s.PostsReady != 1 || s.PublishedPosts != 1 || s.PublicPosts != 1 || s.SubscribersReady != 3 || s.SubscribedReaders != 2 || s.UnsubscribedReaders != 1 || s.ActivePaidTerms != 1 || s.PendingPaidIdentities != 1 {
				t.Fatal(s)
			}
			p := plan.Posts[0].Publication
			if p.Slug != "original-slug" || p.PublishedAt.Format(time.RFC3339) != "2026-09-01T10:00:00Z" || !strings.Contains(p.Markdown, "**story**") || len(p.Destinations) != 1 || p.Destinations[0] != DestinationWeb {
				t.Fatal("changed original article or queued syndication", p)
			}
			if plan.Subscribers[0].ConsentedAt.Format(time.RFC3339) != "2026-09-01T10:00:00Z" {
				t.Fatal("replaced original consent date")
			}
			if !zipped {
				data, err := os.ReadFile(filepath.Join(path, "posts.csv"))
				if err != nil || !strings.Contains(string(data), "original-slug") {
					t.Fatal("changed source", err)
				}
			}
		})
	}
}

func TestSubstackSubscriberExportNeedsReview(t *testing.T) {
	name := "subscriber-export-2026-09-21.csv"
	root := writeSubstackTestExport(t, map[string]string{name: "Email,Type,Start date,Expiration date,Sections\nfree@example.test,Free,2026-09-01T10:00:00Z,,Weekly\nvip@example.test,bitcoin++ VIP,2026-09-01T10:00:00Z,2027-01-01T00:00:00Z,Interviews\nauthor@example.test,Author,2026-09-01T10:00:00Z,Never,Weekly\n"}, false)
	plan, err := BuildSubstackImportPlan(context.Background(), filepath.Join(root, name), SubstackImportConfig{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Blocking() || len(plan.Streams) != 0 || plan.SubscribersSeen != 3 || len(plan.Subscribers) != 1 {
		t.Fatal("inferred consent or subscribed all streams", plan.Summary(), plan.Issues)
	}
	fields := map[string]bool{}
	for _, issue := range plan.Issues {
		fields[issue.Field] = true
		if issue.Field == "unsubscribed_at" {
			t.Fatal("unknown status was described as an opt-out")
		}
	}
	for _, field := range []string{"posts.csv", "streams", "sections", "status", "paid_through"} {
		if !fields[field] {
			t.Fatal("missing blocker", field)
		}
	}
	if plan.Summary().SourceSubscriberTypes["bitcoin++ VIP"] != 1 || len(plan.Summary().SourceSubscriberSections) != 2 {
		t.Fatal("missing source inventory")
	}
}

func TestSubstackFullExportFormat(t *testing.T) {
	path := writeSubstackTestExport(t, map[string]string{
		"posts.csv":                   "post_id,post_date,is_published,type,audience,title,subtitle,podcast_url\n12.original-slug,2026-09-01T10:00:00Z,true,newsletter,everyone,Original title,,\n",
		"posts/12.original-slug.html": "<p>The original body.</p>",
		"posts/312.unrelated.html":    "<p>Wrong body.</p>",
		"email_list.example.csv":      "email,active_subscription,expiry,plan,email_disabled,created_at,first_payment_at\nfree@example.test,false,,other,false,2026-09-01T10:00:00Z,\npaid@example.test,true,2027-01-01T00:00:00Z,monthly,false,2026-09-01T10:00:00Z,2026-09-01T10:00:00Z\noptout@example.test,true,2027-01-01T00:00:00Z,yearly,true,2026-09-01T10:00:00Z,2026-09-01T10:00:00Z\ncomp@example.test,true,2124-01-01T00:00:00Z,comp,false,2026-09-01T10:00:00Z,\nunknown@example.test,true,2027-01-01T00:00:00Z,other,false,2026-09-01T10:00:00Z,\n",
	}, true)
	plan, err := BuildSubstackImportPlan(context.Background(), path, substackDryRunConfig(), time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	s := plan.Summary()
	if s.PostsReady != 1 || s.SubscribersSeen != 5 || s.SubscribersReady != 4 || s.SubscribedReaders != 3 || s.UnsubscribedReaders != 1 || s.ActivePaidTerms != 3 {
		t.Fatal(s, plan.Issues)
	}
	post := plan.Posts[0]
	if post.SourceID != "12" || post.Publication.Slug != "original-slug" || post.Publication.Markdown != "The original body." {
		t.Fatal("original identity, URL or body changed", post)
	}
	if plan.Subscribers[0].Plan != "free" || plan.Subscribers[0].PaidThrough != nil || !plan.Subscribers[0].Subscribed {
		t.Fatal("billing flag changed a free reader's email consent")
	}
	if plan.Subscribers[2].Subscribed || plan.Subscribers[2].PaidThrough == nil {
		t.Fatal("email opt-out must not cancel paid access")
	}
	if !plan.Blocking() {
		t.Fatal("unknown active plan was silently downgraded")
	}
	for _, issue := range plan.Issues {
		if issue.Severity == "error" && issue.Field != "plan" {
			t.Fatal("unexpected blocker", issue)
		}
	}
}

func TestSubstackFullExportPreservesConsentBoundaries(t *testing.T) {
	for name, tc := range map[string]struct {
		row               importCSVRow
		subscribed, known bool
	}{
		"free subscribed":              {importCSVRow{"activesubscription": "false", "emaildisabled": "false"}, true, true},
		"paid opted out":               {importCSVRow{"activesubscription": "true", "emaildisabled": "true", "status": "active"}, false, true},
		"explicit unsubscribe":         {importCSVRow{"emaildisabled": "false", "status": "unsubscribed"}, false, true},
		"invalid email flag":           {importCSVRow{"emaildisabled": "maybe", "status": "active"}, false, false},
		"billing alone is not consent": {importCSVRow{"activesubscription": "true"}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			subscribed, known := classifySubstackConsent(tc.row)
			if subscribed != tc.subscribed || known != tc.known {
				t.Fatal(subscribed, known)
			}
		})
	}
}

func TestSubstackFullExportRejectsAmbiguousIdentity(t *testing.T) {
	if match := planPostHTMLFile([]string{"posts/312.story.html", "posts/123.story.html"}, "12", "story"); match != "" {
		t.Fatal("matched a different numeric post ID", match)
	}
	if _, err := locateArchiveCSV([]string{"email_list.first.csv", "email_list.second.csv"}, []string{"email_list.csv"}); err == nil {
		t.Fatal("silently selected one of multiple publications")
	}
	path := writeSubstackTestExport(t, map[string]string{
		"posts.csv":           "post_id,slug,title,type,audience,post_date\n12.first,first,First,newsletter,everyone,2026-09-01T10:00:00Z\n12.renamed,renamed,Second,newsletter,everyone,2026-09-01T10:00:00Z\n13.original,changed,Third,newsletter,everyone,2026-09-01T10:00:00Z\n",
		"posts/12.first.html": "<p>Story.</p>",
		"subscribers.csv":     "Email,Type\n",
	}, true)
	plan, err := BuildSubstackImportPlan(context.Background(), path, substackDryRunConfig(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Blocking() || len(plan.Posts) != 1 {
		t.Fatal("accepted duplicate ID or conflicting slug", plan.Summary(), plan.Issues)
	}
}

func TestSubstackDryRunRejectsAmbiguousAndUnsafeInput(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"unsafe zip":                  {"../subscribers.csv": "Email,Type\nx@example.test,Free\n"},
		"multiple subscriber exports": {"subscribers.csv": "Email,Type\nx@example.test,Free\n", "subscriber-export-2026-09-21.csv": "Email,Type\ny@example.test,Free\n"},
		"missing paid-through":        {"subscribers.csv": "Email,Type,Start date\nx@example.test,Yearly Subscriber,2026-09-01T10:00:00Z\n"},
		"duplicate address":           {"subscribers.csv": "Email,Type,Start date\nx@example.test,Free,2026-09-01T10:00:00Z\nX@example.test,Free,2026-09-01T10:00:00Z\n"},
	} {
		t.Run(name, func(t *testing.T) {
			plan, err := BuildSubstackImportPlan(context.Background(), writeSubstackTestExport(t, files, true), substackDryRunConfig(), time.Now())
			if name == "unsafe zip" {
				if err == nil || !strings.Contains(err.Error(), "unsafe or duplicate zip entry") {
					t.Fatal("accepted unsafe zip entry", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			field := map[string]string{"multiple subscriber exports": "subscriber_csv", "missing paid-through": "paid_through", "duplicate address": "email"}[name]
			found := false
			for _, issue := range plan.Issues {
				if issue.Severity == "error" && issue.Field == field {
					found = true
				}
			}
			if !found {
				t.Fatal("missing expected blocker", field, plan.Issues)
			}
			if name == "missing paid-through" && err == nil && len(plan.Subscribers) != 0 {
				t.Fatal("invented a paid term")
			}
		})
	}
}
