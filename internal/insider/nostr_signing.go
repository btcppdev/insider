package insider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip46"
)

const nostrSigningLifetime = 15 * time.Minute

type NostrSigner interface {
	Sign(context.Context, NostrEvent, func(string)) (*SignedNostrEvent, error)
}

type NostrEventPublisher interface {
	Publish(context.Context, *SignedNostrEvent) ([]NostrRelayReceipt, error)
}

type NostrRelayReceipt struct {
	Relay  string `json:"relay"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type BunkerNostrSigner struct {
	bunkerURL      string
	clientSecret   nostr.SecretKey
	expectedKey    nostr.PubKey
	applicationURL string
}

func NewBunkerNostrSigner(bunkerURL, clientSecret, expectedPubKey, applicationURL string) (*BunkerNostrSigner, error) {
	parsedURL, err := url.Parse(strings.TrimSpace(bunkerURL))
	if err != nil || parsedURL.Scheme != "bunker" || parsedURL.Host == "" || parsedURL.User != nil || parsedURL.Fragment != "" {
		return nil, errors.New("NOSTR_BUNKER_URI must be a bunker:// connection URI")
	}
	if len(parsedURL.Query()["relay"]) == 0 {
		return nil, errors.New("NOSTR_BUNKER_URI must include at least one signer relay")
	}
	if parsedURL.Query().Get("secret") != "" {
		return nil, errors.New("the managed Bunker URI must not contain a reusable connection secret")
	}
	secret, err := nostr.SecretKeyFromHex(strings.TrimSpace(clientSecret))
	if err != nil {
		return nil, errors.New("NOSTR_CLIENT_SECRET must be a valid 32-byte hex NIP-46 client key")
	}
	expected, err := nostr.PubKeyFromHex(strings.TrimSpace(expectedPubKey))
	if err != nil {
		return nil, errors.New("NOSTR_PUBLISHER_PUBKEY must be a valid 32-byte hex organization key")
	}
	return &BunkerNostrSigner{
		bunkerURL: strings.TrimSpace(bunkerURL), clientSecret: secret,
		expectedKey: expected, applicationURL: strings.TrimRight(applicationURL, "/"),
	}, nil
}

func (signer *BunkerNostrSigner) Sign(ctx context.Context, event NostrEvent, onAuthorization func(string)) (*SignedNostrEvent, error) {
	if signer == nil {
		return nil, ErrDestinationNotConfigured
	}
	parsed, err := nip46.ParseBunkerInput(ctx, signer.bunkerURL)
	if err != nil {
		return nil, fmt.Errorf("parse Bunker connection: %w", err)
	}
	pool := nostr.NewPool()
	defer pool.Close("Insider signing request finished")
	if onAuthorization == nil {
		onAuthorization = func(string) {}
	}
	client := nip46.NewBunker(ctx, signer.clientSecret, parsed.HostPubKey, parsed.Relays, pool, onAuthorization)
	metadata, _ := json.Marshal(map[string]string{"name": "bitcoin++ Insider", "url": signer.applicationURL})
	if _, err := client.RPC(ctx, "connect", []string{parsed.HostPubKey.Hex(), parsed.Secret, "sign_event:30023", string(metadata)}); err != nil {
		return nil, fmt.Errorf("connect to Bunker: %w", err)
	}
	publicKey, err := client.GetPublicKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("read Bunker organization key: %w", err)
	}
	if publicKey != signer.expectedKey {
		return nil, errors.New("Bunker returned a different organization key than NOSTR_PUBLISHER_PUBKEY")
	}
	unsigned := toNostrEvent(event)
	if err := client.SignEvent(ctx, &unsigned); err != nil {
		return nil, fmt.Errorf("sign exact NIP-23 event: %w", err)
	}
	if unsigned.PubKey != signer.expectedKey || int(unsigned.Kind) != event.Kind || int64(unsigned.CreatedAt) != event.CreatedAt || unsigned.Content != event.Content || !unsigned.Tags.Eq(toNostrTags(event.Tags)) {
		return nil, errors.New("Bunker changed the reviewed NIP-23 event")
	}
	if !unsigned.CheckID() || !unsigned.VerifySignature() {
		return nil, errors.New("Bunker returned an invalid NIP-23 signature")
	}
	return fromNostrEvent(unsigned), nil
}

type RelayNostrPublisher struct {
	Relays  []string
	Timeout time.Duration
}

func NewRelayNostrPublisher(relays []string, allowLoopback bool) (*RelayNostrPublisher, error) {
	clean := make([]string, 0, len(relays))
	seen := make(map[string]bool)
	for _, raw := range relays {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] {
			continue
		}
		parsed, err := url.Parse(raw)
		host := strings.ToLower(parsed.Hostname())
		loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
		if err != nil || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Hostname() == "" || (parsed.Scheme != "wss" && !(allowLoopback && loopback && parsed.Scheme == "ws")) {
			return nil, fmt.Errorf("invalid Nostr public relay %q", raw)
		}
		seen[raw] = true
		clean = append(clean, raw)
	}
	if len(clean) == 0 {
		return nil, errors.New("at least one Nostr public relay is required")
	}
	return &RelayNostrPublisher{Relays: clean}, nil
}

func (publisher *RelayNostrPublisher) Publish(ctx context.Context, signed *SignedNostrEvent) ([]NostrRelayReceipt, error) {
	if publisher == nil || len(publisher.Relays) == 0 {
		return nil, fmt.Errorf("%w: Nostr public relays", ErrDestinationNotConfigured)
	}
	event, err := parseSignedNostrEvent(signed)
	if err != nil {
		return nil, err
	}
	timeout := publisher.Timeout
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	publishContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	pool := nostr.NewPool()
	defer pool.Close("Insider relay delivery finished")
	receipts := make([]NostrRelayReceipt, 0, len(publisher.Relays))
	accepted := 0
	var failures []error
	for result := range pool.PublishMany(publishContext, publisher.Relays, event) {
		receipt := NostrRelayReceipt{Relay: result.RelayURL, Status: "accepted"}
		if result.Error != nil {
			receipt.Status = "failed"
			receipt.Error = result.Error.Error()
			failures = append(failures, fmt.Errorf("%s: %w", result.RelayURL, result.Error))
		} else {
			accepted++
		}
		receipts = append(receipts, receipt)
	}
	if accepted != len(publisher.Relays) {
		if len(failures) == 0 {
			return receipts, errors.New("Nostr relay publication timed out")
		}
		return receipts, errors.Join(failures...)
	}
	return receipts, nil
}

// A signed event has a stable Nostr ID. Preserve acknowledgements across retries
// and only contact the relays that have not accepted that exact event yet.
func (publisher *RelayNostrPublisher) PublishRemaining(ctx context.Context, signed *SignedNostrEvent, previous []NostrRelayReceipt) ([]NostrRelayReceipt, error) {
	accepted := map[string]NostrRelayReceipt{}
	for _, receipt := range previous {
		if receipt.Status == "accepted" {
			accepted[receipt.Relay] = receipt
		}
	}
	pending := *publisher
	pending.Relays = nil
	var receipts []NostrRelayReceipt
	for _, relay := range publisher.Relays {
		if receipt, ok := accepted[relay]; ok {
			receipts = append(receipts, receipt)
		} else {
			pending.Relays = append(pending.Relays, relay)
		}
	}
	if len(pending.Relays) == 0 {
		return receipts, nil
	}
	next, err := pending.Publish(ctx, signed)
	return append(receipts, next...), err
}

func nostrSourceDigest(event NostrEvent) string {
	encoded, _ := json.Marshal(struct {
		Kind      int        `json:"kind"`
		CreatedAt int64      `json:"created_at"`
		Content   string     `json:"content"`
		Tags      [][]string `json:"tags"`
	}{Kind: event.Kind, CreatedAt: event.CreatedAt, Content: event.Content, Tags: event.Tags})
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func publicationNostrEvent(publication *Publication, baseURL string, createdAt time.Time) NostrEvent {
	event := longFormNostrEvent(publication, strings.TrimRight(baseURL, "/")+"/p/"+publication.Slug)
	event.CreatedAt = createdAt.UTC().Unix()
	return event
}

func nostrSigningMatches(publication *Publication, baseURL string, signing *NostrSigning) error {
	var createdAt int64
	if signing != nil {
		createdAt = signing.UnsignedEvent.CreatedAt
	}
	expected := publicationNostrEvent(publication, baseURL, time.Unix(createdAt, 0))
	err := nostrSigningMatchesEvent(expected, signing)
	// An already published event may still be retrying relay delivery with the
	// original cover URL. Verify its exact legacy event without replacing it.
	if err != nil && publication.Status == StatusPublished && publication.CoverURL != "" {
		for i, tag := range expected.Tags {
			if len(tag) > 1 && tag[0] == "image" {
				expected.Tags[i] = []string{"image", publication.CoverURL}
			}
		}
		return nostrSigningMatchesEvent(expected, signing)
	}
	return err
}

// Storage can validate edits against the canonical URL frozen in the signed
// event. The server additionally checks its configured BaseURL before delivery.
func scheduledNostrApprovalRequired(publication *Publication, signing *NostrSigning) bool {
	if publication.Status != StatusScheduled || !publication.DeliversTo(DestinationNostr) {
		return false
	}
	if signing == nil {
		return true
	}
	canonical := ""
	for _, tag := range signing.UnsignedEvent.Tags {
		if len(tag) > 1 && tag[0] == "r" {
			canonical = tag[1]
			break
		}
	}
	expected := longFormNostrEvent(publication, canonical)
	expected.CreatedAt = signing.UnsignedEvent.CreatedAt
	return nostrSigningMatchesEvent(expected, signing) != nil
}

func nostrSigningMatchesEvent(expected NostrEvent, signing *NostrSigning) error {
	if signing == nil || signing.State != NostrSigningSigned || signing.SignedEvent == nil {
		return errors.New("approve the exact Nostr event before scheduling this publication")
	}
	if signing.UnsignedEvent.CreatedAt <= 0 {
		return errors.New("the frozen Nostr event is missing its signing timestamp; approve it again")
	}
	if signing.SourceDigest != nostrSourceDigest(expected) {
		return errors.New("the Nostr signature is stale; save these changes and approve the updated event")
	}
	signed, err := parseSignedNostrEvent(signing.SignedEvent)
	if err != nil {
		return errors.New("the stored Nostr signature is invalid; approve the event again")
	}
	if int(signed.Kind) != expected.Kind || int64(signed.CreatedAt) != expected.CreatedAt || signed.Content != expected.Content || !signed.Tags.Eq(toNostrTags(expected.Tags)) || signed.ID.Hex() != signing.EventID || signed.PubKey.Hex() != signing.SignerPubKey {
		return errors.New("the stored Nostr event does not match this publication; approve it again")
	}
	return nil
}

func parseSignedNostrEvent(signed *SignedNostrEvent) (nostr.Event, error) {
	if signed == nil {
		return nostr.Event{}, errors.New("signed Nostr event is missing")
	}
	encoded, err := json.Marshal(signed)
	if err != nil {
		return nostr.Event{}, err
	}
	var event nostr.Event
	if err := json.Unmarshal(encoded, &event); err != nil {
		return nostr.Event{}, fmt.Errorf("decode signed Nostr event: %w", err)
	}
	if !event.CheckID() || !event.VerifySignature() {
		return nostr.Event{}, errors.New("signed Nostr event failed ID or signature verification")
	}
	return event, nil
}

func toNostrEvent(event NostrEvent) nostr.Event {
	return nostr.Event{CreatedAt: nostr.Timestamp(event.CreatedAt), Kind: nostr.Kind(event.Kind), Tags: toNostrTags(event.Tags), Content: event.Content}
}

func toNostrTags(tags [][]string) nostr.Tags {
	converted := make(nostr.Tags, len(tags))
	for index := range tags {
		converted[index] = append(nostr.Tag(nil), tags[index]...)
	}
	return converted
}

func fromNostrEvent(event nostr.Event) *SignedNostrEvent {
	tags := make([][]string, len(event.Tags))
	for index := range event.Tags {
		tags[index] = append([]string(nil), event.Tags[index]...)
	}
	return &SignedNostrEvent{
		ID: event.ID.Hex(), PubKey: event.PubKey.Hex(), CreatedAt: int64(event.CreatedAt),
		Kind: int(event.Kind), Tags: tags, Content: event.Content, Sig: hex.EncodeToString(event.Sig[:]),
	}
}

func (server *Server) beginNostrSigning(w http.ResponseWriter, r *http.Request) {
	user := server.requireWriter(w, r)
	if user == nil {
		return
	}
	if !server.validCSRF(r) {
		http.Error(w, "invalid CSRF token", http.StatusBadRequest)
		return
	}
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !user.CanSchedule(publication) {
		http.Error(w, "Only the post's reporter or an editor may request a signature.", http.StatusForbidden)
		return
	}
	if publication.PendingRevision != nil {
		http.Error(w, "Approve pending changes before requesting a signature.", http.StatusConflict)
		return
	}
	if server.nostrSigner == nil {
		http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape("Bunker signing is not configured."), http.StatusSeeOther)
		return
	}
	if publication.Status == StatusPublished {
		http.Error(w, "published stories cannot be pre-signed", http.StatusConflict)
		return
	}
	if !publication.DeliversTo(DestinationNostr) {
		http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape("Select Nostr, save the draft, then request its signature."), http.StatusSeeOther)
		return
	}
	if unsupportedNostrControlCharacter(publication.Markdown) {
		http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape("The Markdown contains an unsupported control character. Remove it before requesting a signature."), http.StatusSeeOther)
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	event := publicationNostrEvent(publication, server.config.BaseURL, now)
	signing := &NostrSigning{
		PublicationID: publication.ID, RequestID: randomUUID(), State: NostrSigningRequesting,
		SourceDigest: nostrSourceDigest(event), UnsignedEvent: event, RequestedBy: user.Author.PersonID,
		RequestedAt: now, UpdatedAt: now,
	}
	if err := server.store.BeginNostrSigning(r.Context(), signing); err != nil {
		server.internalError(w, err)
		return
	}
	requestContext, cancel := context.WithTimeout(context.Background(), nostrSigningLifetime)
	server.nostrSigning.replace(publication.ID, signing.RequestID, cancel)
	go server.runNostrSigning(requestContext, cancel, clonePublication(publication), cloneNostrSigning(signing))
	http.Redirect(w, r, "/studio/articles/"+publication.ID+"/edit?notice="+url.QueryEscape("Nostr signing started. Open the Bunker approval when it appears below."), http.StatusSeeOther)
}

func (server *Server) runNostrSigning(ctx context.Context, cancel context.CancelFunc, publication *Publication, signing *NostrSigning) {
	defer cancel()
	defer server.nostrSigning.finish(publication.ID, signing.RequestID)
	var stateMu sync.Mutex
	update := func(change func(*NostrSigning)) {
		stateMu.Lock()
		defer stateMu.Unlock()
		change(signing)
		signing.UpdatedAt = time.Now().UTC()
		updateContext, updateCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer updateCancel()
		if err := server.store.UpdateNostrSigning(updateContext, signing); err != nil && !errors.Is(err, ErrNotFound) {
			server.logger.Printf("update Nostr signing request %s: %v", signing.RequestID, err)
		}
	}
	var signed *SignedNostrEvent
	err := server.ensureNostrHeader(ctx, publication)
	if err == nil {
		signed, err = server.nostrSigner.Sign(ctx, signing.UnsignedEvent, func(authorizationURL string) {
			if !safeBunkerAuthorizationURL(authorizationURL) {
				update(func(current *NostrSigning) {
					current.State = NostrSigningFailed
					current.AuthorizationURL = ""
					current.LastError = "Bunker returned an unsafe authorization URL"
				})
				cancel()
				return
			}
			update(func(current *NostrSigning) {
				current.State = NostrSigningAwaitingApproval
				current.AuthorizationURL = authorizationURL
				current.LastError = ""
			})
		})
	}
	if err != nil {
		update(func(current *NostrSigning) {
			current.State = NostrSigningFailed
			current.SignedEvent = nil
			current.EventID = ""
			current.SignerPubKey = ""
			current.LastError = err.Error()
		})
		return
	}
	completedAt := time.Now().UTC()
	update(func(current *NostrSigning) {
		current.State = NostrSigningSigned
		current.SignedEvent = signed
		current.EventID = signed.ID
		current.SignerPubKey = signed.PubKey
		current.AuthorizationURL = ""
		current.LastError = ""
		current.SignedAt = &completedAt
	})
	if current, loadErr := server.store.NostrSigning(context.Background(), publication.ID); loadErr == nil {
		if matchErr := nostrSigningMatches(publication, server.config.BaseURL, current); matchErr != nil {
			update(func(item *NostrSigning) {
				item.State = NostrSigningFailed
				item.SignedEvent = nil
				item.EventID = ""
				item.SignerPubKey = ""
				item.SignedAt = nil
				item.LastError = matchErr.Error()
			})
		}
	}
}

func (server *Server) expireNostrSigning(ctx context.Context, signing *NostrSigning) *NostrSigning {
	if signing == nil || (signing.State != NostrSigningRequesting && signing.State != NostrSigningAwaitingApproval) || time.Now().UTC().Before(signing.RequestedAt.Add(nostrSigningLifetime)) {
		return signing
	}
	expired := cloneNostrSigning(signing)
	expired.State = NostrSigningFailed
	expired.AuthorizationURL = ""
	expired.LastError = "The Bunker approval expired. Request a new item-specific signature."
	expired.UpdatedAt = time.Now().UTC()
	if err := server.store.UpdateNostrSigning(ctx, expired); err != nil {
		if !errors.Is(err, ErrNotFound) {
			server.logger.Printf("expire Nostr signing request %s: %v", signing.RequestID, err)
		}
		return signing
	}
	server.nostrSigning.cancel(signing.PublicationID, signing.RequestID)
	return expired
}

func (server *Server) nostrSigningStatus(w http.ResponseWriter, r *http.Request) {
	if server.requireWriter(w, r) == nil {
		return
	}
	publication, err := server.store.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	signing, err := server.store.NostrSigning(r.Context(), publication.ID)
	if errors.Is(err, ErrNotFound) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"state": "not_started", "current": false, "configured": server.nostrSigner != nil && server.nostrPublisher != nil})
		return
	}
	if err != nil {
		server.internalError(w, err)
		return
	}
	signing = server.expireNostrSigning(r.Context(), signing)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"state": signing.State, "current": nostrSigningMatches(publication, server.config.BaseURL, signing) == nil,
		"configured":        server.nostrSigner != nil && server.nostrPublisher != nil,
		"authorization_url": signing.AuthorizationURL, "event_id": signing.EventID,
		"last_error": signing.LastError, "updated_at": signing.UpdatedAt,
	})
}

func (server *Server) deliverNostr(ctx context.Context, publication *Publication, delivery *Delivery) (DeliveryResult, error) {
	if server.nostrPublisher == nil {
		return DeliveryResult{}, fmt.Errorf("%w: Nostr public relay publisher", ErrDestinationNotConfigured)
	}
	signing, err := server.store.NostrSigning(ctx, publication.ID)
	if err != nil {
		return DeliveryResult{}, fmt.Errorf("%w: exact signed Nostr event", ErrDestinationNotConfigured)
	}
	if err := nostrSigningMatches(publication, server.config.BaseURL, signing); err != nil {
		return DeliveryResult{}, err
	}
	var receipts []NostrRelayReceipt
	var publishErr error
	if publisher, ok := server.nostrPublisher.(*RelayNostrPublisher); ok {
		var previous struct {
			Event  *SignedNostrEvent   `json:"event"`
			Relays []NostrRelayReceipt `json:"relays"`
		}
		_ = json.Unmarshal(delivery.Payload, &previous)
		if previous.Event == nil || previous.Event.ID != signing.SignedEvent.ID {
			previous.Relays = nil
		}
		receipts, publishErr = publisher.PublishRemaining(ctx, signing.SignedEvent, previous.Relays)
	} else {
		receipts, publishErr = server.nostrPublisher.Publish(ctx, signing.SignedEvent)
	}
	payload, _ := json.Marshal(map[string]any{"event": signing.SignedEvent, "relays": receipts})
	return DeliveryResult{ExternalID: signing.EventID, Payload: payload}, publishErr
}

func nostrRelayReceipts(payload json.RawMessage) []NostrRelayReceipt {
	var envelope struct {
		Relays []NostrRelayReceipt `json:"relays"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &envelope) != nil {
		return nil
	}
	return envelope.Relays
}

func safeBunkerAuthorizationURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.User != nil || parsed.Fragment != "" || parsed.RawQuery == "" || parsed.Path != "/authorize" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if parsed.Scheme == "https" && host == "bunker.btcpp.dev" {
		return true
	}
	return parsed.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")
}

func unsupportedNostrControlCharacter(value string) bool {
	for _, character := range value {
		if character < 0x20 && character != '\t' && character != '\n' && character != '\r' {
			return true
		}
	}
	return false
}

type nostrSigningCoordinator struct {
	mu     sync.Mutex
	active map[string]activeNostrSigning
}

type activeNostrSigning struct {
	requestID string
	cancel    context.CancelFunc
}

func (coordinator *nostrSigningCoordinator) replace(publicationID, requestID string, cancel context.CancelFunc) {
	coordinator.mu.Lock()
	defer coordinator.mu.Unlock()
	if coordinator.active == nil {
		coordinator.active = make(map[string]activeNostrSigning)
	}
	if previous, ok := coordinator.active[publicationID]; ok {
		previous.cancel()
	}
	coordinator.active[publicationID] = activeNostrSigning{requestID: requestID, cancel: cancel}
}

func (coordinator *nostrSigningCoordinator) finish(publicationID, requestID string) {
	coordinator.mu.Lock()
	defer coordinator.mu.Unlock()
	if current, ok := coordinator.active[publicationID]; ok && current.requestID == requestID {
		delete(coordinator.active, publicationID)
	}
}

func (coordinator *nostrSigningCoordinator) cancel(publicationID, requestID string) {
	coordinator.mu.Lock()
	defer coordinator.mu.Unlock()
	if current, ok := coordinator.active[publicationID]; ok && current.requestID == requestID {
		current.cancel()
		delete(coordinator.active, publicationID)
	}
}
