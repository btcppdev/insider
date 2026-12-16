package insider

import (
	"context"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
)

func TestNostrEditorStatusSurvivesValidationErrors(t *testing.T) {
	for _, test := range []struct {
		name       string
		configured bool
		signed     bool
		changed    bool
		want       string
	}{
		{"unconfigured", false, false, false, "Not configured"},
		{"awaiting first approval", true, false, false, "Not approved"},
		{"signed", true, true, false, "Signed and current"},
		{"edited after approval", true, true, true, "Signature is stale"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, store, publication, _ := editorialFixture(t)
			publication.Destinations = []Destination{DestinationWeb, DestinationNostr}
			if err := store.Save(context.Background(), publication); err != nil {
				t.Fatal(err)
			}
			if test.configured {
				server.nostrSigner = testNostrSigner{secret: nostr.Generate()}
				server.nostrPublisher = new(testNostrPublisher)
			}
			if test.signed {
				event := publicationNostrEvent(publication, server.config.BaseURL, time.Now())
				signed := toNostrEvent(event)
				if err := signed.Sign(nostr.Generate()); err != nil {
					t.Fatal(err)
				}
				if err := store.BeginNostrSigning(context.Background(), &NostrSigning{
					PublicationID: publication.ID, RequestID: "test-signing", State: NostrSigningSigned,
					SourceDigest: nostrSourceDigest(event), UnsignedEvent: event,
					SignedEvent: fromNostrEvent(signed), EventID: signed.ID.Hex(), SignerPubKey: signed.PubKey.Hex(),
				}); err != nil {
					t.Fatal(err)
				}
			}
			form := editorialForm(publication, "schedule")
			form.Set("title", publication.Title)
			form.Set("dek", publication.Dek)
			form.Set("markdown", publication.Markdown)
			form.Set("cover_url", publication.CoverURL)
			form.Set("tags", strings.Join(publication.Tags, ","))
			form.Set("destinations", "nostr")
			if test.changed {
				form.Set("title", "An unsaved headline change")
			}
			// Scheduling without a time redraws the editor with the submitted draft.
			response := editorialRequest(t, server, editorialUser("editor", "insider-editor"), "POST", "/studio/articles/"+publication.ID, form)
			body := response.Body.String()
			if response.Code != 200 || !strings.Contains(body, "scheduled stories need a future publication time") {
				t.Fatalf("expected the schedule validation error, got status %d", response.Code)
			}
			if !strings.Contains(body, ">"+test.want+"</b>") {
				t.Fatalf("validation error lost Nostr status %q", test.want)
			}
			if test.configured && strings.Contains(body, ">Not configured</b>") {
				t.Fatal("configured signer was incorrectly reported as missing")
			}
			stored, err := store.GetByID(context.Background(), publication.ID)
			if err != nil || stored.Status != StatusDraft || stored.Title != publication.Title {
				t.Fatal("invalid submission mutated the saved draft", err)
			}
		})
	}
}
