package insider

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCreateArticleTipProxiesTrustedPublicationMetadata(t *testing.T) {
	expiresAt := time.Now().UTC().Add(10 * time.Minute).Truncate(time.Second)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/internal/insider/tips" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer tip-secret" {
			t.Errorf("authorization = %q", got)
			return
		}
		if got := r.Header.Get("Idempotency-Key"); got != "insider-tip:test-request" {
			t.Errorf("idempotency key = %q", got)
			return
		}
		var request upstreamTipRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if request.PublicationID != testPublication().ID || request.PublicationSlug != testPublication().Slug || request.Title != testPublication().Title {
			t.Errorf("publication metadata = %#v", request)
			return
		}
		if request.CanonicalURL != "https://insider.btcpp.dev/p/relay-policy" || request.AmountSats != 2100 {
			t.Errorf("tip metadata = %#v", request)
			return
		}
		if len(request.Authors) != 1 || request.Authors[0].PersonID != "author" || request.Authors[0].Name != "Nifty" {
			t.Errorf("authors = %#v", request.Authors)
			return
		}
		_ = json.NewEncoder(w).Encode(TipInvoice{
			ID:             "tip_123",
			AmountSats:     2100,
			PaymentRequest: "lnbc2100n1ptestinvoice",
			LightningURI:   "javascript:never-trust-an-upstream-link",
			ExpiresAt:      expiresAt,
			Status:         "unpaid",
		})
	}))
	defer upstream.Close()

	server := tipTestServer(upstream.URL + "/api/internal/insider/tips")
	request := httptest.NewRequest(http.MethodPost, "/api/articles/relay-policy/tips", strings.NewReader(`{"amount_sats":2100}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", "insider-tip:test-request")
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var invoice TipInvoice
	if err := json.Unmarshal(response.Body.Bytes(), &invoice); err != nil {
		t.Fatal(err)
	}
	if invoice.LightningURI != "lightning:"+invoice.PaymentRequest {
		t.Fatalf("untrusted Lightning URI was not replaced: %q", invoice.LightningURI)
	}
	if invoice.ExpiresAt != expiresAt || invoice.Status != "unpaid" {
		t.Fatalf("invoice = %#v", invoice)
	}
}

func TestArticleTipValidatesAmountBeforeCallingUpstream(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	defer upstream.Close()

	server := tipTestServer(upstream.URL)
	request := httptest.NewRequest(http.MethodPost, "/api/articles/relay-policy/tips", strings.NewReader(`{"amount_sats":20}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || calls.Load() != 0 {
		t.Fatalf("status = %d, upstream calls = %d, body = %s", response.Code, calls.Load(), response.Body.String())
	}
}

func TestArticleTipStatusComesFromPaymentBackend(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/tips/tip_123" {
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
			return
		}
		_ = json.NewEncoder(w).Encode(TipStatus{ID: "tip_123", Status: "paid"})
	}))
	defer upstream.Close()

	server := tipTestServer(upstream.URL + "/tips")
	request := httptest.NewRequest(http.MethodGet, "/api/tips/tip_123", nil)
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"paid"`) {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestArticleTipWidgetIsConfigurationGated(t *testing.T) {
	configured := tipTestServer("https://btcpp.dev/api/internal/insider/tips")
	response := httptest.NewRecorder()
	configured.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/articles/relay-policy", nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `data-testid="article-tip-widget"`) {
		t.Fatalf("configured article is missing tip widget: %d %s", response.Code, response.Body.String())
	}

	unconfigured := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev", BitcoinPlusPlus: "https://btcpp.dev"}, NewMemoryStore(testPublication()), log.New(io.Discard, "", 0))
	response = httptest.NewRecorder()
	unconfigured.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/articles/relay-policy", nil))
	if strings.Contains(response.Body.String(), `data-testid="article-tip-widget"`) {
		t.Fatal("unconfigured article rendered the tip widget")
	}

	lockedPublication := testPublication()
	lockedPublication.Access = AccessMembers
	locked := NewServer(ServerConfig{
		BaseURL:         "https://insider.btcpp.dev",
		BitcoinPlusPlus: "https://btcpp.dev",
		TipEndpoint:     "https://btcpp.dev/api/internal/insider/tips",
		TipToken:        "tip-secret",
	}, NewMemoryStore(lockedPublication), log.New(io.Discard, "", 0))
	response = httptest.NewRecorder()
	locked.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/articles/relay-policy", nil))
	if strings.Contains(response.Body.String(), `data-testid="article-tip-widget"`) {
		t.Fatal("locked article rendered a tip widget before its content")
	}
}

func tipTestServer(endpoint string) *Server {
	return NewServer(ServerConfig{
		BaseURL:         "https://insider.btcpp.dev",
		BitcoinPlusPlus: "https://btcpp.dev",
		TipEndpoint:     endpoint,
		TipToken:        "tip-secret",
	}, NewMemoryStore(testPublication()), log.New(io.Discard, "", 0))
}

func TestHistoricalBylineCannotReceiveTipsOrOwnArticle(t *testing.T) {
	p := testPublication()
	p.Authors = []Author{{Name: "Original writer", LegacyID: "substack:original-writer", ProfileURL: "https://substack.com/@original-writer"}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*User{nil, {}, {Author: Author{PersonID: "unrelated"}, Roles: []string{"insider-reporter"}}} {
		if u.OwnsPublication(p) || u.CanEditPublication(p) {
			t.Fatal("historical byline granted account permissions")
		}
	}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer upstream.Close()
	server := NewServer(ServerConfig{BaseURL: "https://insider.btcpp.dev", BitcoinPlusPlus: "https://btcpp.dev", TipEndpoint: upstream.URL, TipToken: "secret"}, NewMemoryStore(p), log.New(io.Discard, "", 0))
	response := httptest.NewRecorder()
	server.Routes().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/p/relay-policy", nil))
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `data-testid="article-tip-widget"`) || !strings.Contains(response.Body.String(), "Original writer") {
		t.Fatal("historical article lost credit or offered tips", response.Code)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/articles/relay-policy/tips", strings.NewReader(`{"amount_sats":2100}`))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	server.Routes().ServeHTTP(response, request)
	if response.Code != http.StatusConflict || calls.Load() != 0 {
		t.Fatal("tip reached an unlinked recipient", response.Code, calls.Load())
	}
}
