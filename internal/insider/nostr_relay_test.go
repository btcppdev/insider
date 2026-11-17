package insider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/coder/websocket"
)

func TestNostrRelayPartialFailureRetriesOnlyUnacknowledgedEvent(t *testing.T) {
	var secondAccept atomic.Bool
	var firstCalls, secondCalls atomic.Int32
	relay := func(calls *atomic.Int32, accept func() bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			for {
				_, raw, err := conn.Read(r.Context())
				if err != nil {
					return
				}
				var message []json.RawMessage
				if json.Unmarshal(raw, &message) != nil || len(message) != 2 {
					continue
				}
				var kind string
				_ = json.Unmarshal(message[0], &kind)
				if kind != "EVENT" {
					continue
				}
				var event nostr.Event
				if json.Unmarshal(message[1], &event) != nil || !event.CheckID() || !event.VerifySignature() {
					t.Error("invalid event")
					return
				}
				calls.Add(1)
				ok := accept()
				response, _ := json.Marshal([]any{"OK", event.ID.Hex(), ok, "fixture"})
				if conn.Write(r.Context(), websocket.MessageText, response) != nil {
					return
				}
			}
		}))
	}
	first := relay(&firstCalls, func() bool { return true })
	defer first.Close()
	second := relay(&secondCalls, secondAccept.Load)
	defer second.Close()
	publisher, err := NewRelayNostrPublisher([]string{strings.Replace(first.URL, "http:", "ws:", 1), strings.Replace(second.URL, "http:", "ws:", 1)}, true)
	if err != nil {
		t.Fatal(err)
	}
	publisher.Timeout = time.Second
	event := toNostrEvent(publicationNostrEvent(testPublication(), "https://insider.example", time.Now()))
	if err = event.Sign(nostr.Generate()); err != nil {
		t.Fatal(err)
	}
	signed := fromNostrEvent(event)
	receipts, err := publisher.Publish(context.Background(), signed)
	if err == nil || len(receipts) != 2 {
		t.Fatal("partial failure reported complete", err, receipts)
	}
	// Simulate persisting and loading receipts in another process.
	raw, _ := json.Marshal(receipts)
	var previous []NostrRelayReceipt
	_ = json.Unmarshal(raw, &previous)
	secondAccept.Store(true)
	receipts, err = publisher.PublishRemaining(context.Background(), signed, previous)
	if err != nil || len(receipts) != 2 || firstCalls.Load() != 1 || secondCalls.Load() != 2 {
		t.Fatal("retry lost acknowledgements", err, receipts, firstCalls.Load(), secondCalls.Load())
	}
	for _, r := range receipts {
		if r.Status != "accepted" {
			t.Fatal(r)
		}
	}
}
