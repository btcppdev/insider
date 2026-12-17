package insider

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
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
	if invoice.QRCodeURL != "/api/tips/tip_123/qr" {
		t.Fatalf("QR URL = %q", invoice.QRCodeURL)
	}
	if invoice.ExpiresAt != expiresAt || invoice.Status != "unpaid" {
		t.Fatalf("invoice = %#v", invoice)
	}
}

func TestTipRetriesRecoverPendingAndFinishedPayments(t *testing.T) {
	for _, state := range []string{"creating", "paid", "expired", "failed"} {
		t.Run(state, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Idempotency-Key") != "same-attempt" {
					t.Error("lost retry key")
				}
				json.NewEncoder(w).Encode(TipInvoice{ID: "tip_retry", AmountSats: 1000, Status: state, PaymentRequest: "lnbc1000n1staleinvoice", QRCodeURL: "https://example.org/untrusted", LightningURI: "javascript:alert(1)"})
			}))
			defer upstream.Close()
			r := httptest.NewRequest(http.MethodPost, "/api/articles/relay-policy/tips", strings.NewReader(`{"amount_sats":1000}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Idempotency-Key", "same-attempt")
			w := httptest.NewRecorder()
			tipTestServer(upstream.URL).Routes().ServeHTTP(w, r)
			want := http.StatusOK
			if state == "creating" {
				want = http.StatusAccepted
			}
			var got TipInvoice
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if w.Code != want || got.ID != "tip_retry" || got.Status != state || got.PaymentRequest != "" || got.QRCodeURL != "" || got.LightningURI != "" {
				t.Fatalf("retry response: %d %#v", w.Code, got)
			}
		})
	}
}

func TestTipStatusRecoversInvoiceAndHidesExpiredOrPaidRequests(t *testing.T) {
	for _, state := range []string{"unpaid", "expired", "paid", "creating", "malformed", "wrong-id"} {
		t.Run(state, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				v := TipInvoice{ID: "tip_retry", AmountSats: 1000, Status: state, PaymentRequest: "lnbc1000n1testinvoice", ExpiresAt: time.Now().Add(time.Minute), QRCodeURL: "https://example.org/qr", LightningURI: "javascript:alert(1)"}
				if state == "expired" {
					v.Status = "unpaid"
					v.ExpiresAt = time.Now().Add(-time.Minute)
				}
				if state == "malformed" {
					v.Status = "unpaid"
					v.PaymentRequest = ""
				}
				if state == "wrong-id" {
					v.Status = "paid"
					v.ID = "different"
				}
				json.NewEncoder(w).Encode(v)
			}))
			defer upstream.Close()
			w := httptest.NewRecorder()
			tipTestServer(upstream.URL).Routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/tips/tip_retry", nil))
			if state == "malformed" || state == "wrong-id" {
				if w.Code != http.StatusBadGateway {
					t.Fatal(w.Code, w.Body.String())
				}
				return
			}
			var got TipInvoice
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if w.Code != 200 {
				t.Fatal(w.Code)
			}
			if state == "unpaid" {
				if got.QRCodeURL != "/api/tips/tip_retry/qr" || got.LightningURI != "lightning:"+got.PaymentRequest || got.PaymentRequest == "" {
					t.Fatal(got)
				}
			} else if got.PaymentRequest != "" || got.QRCodeURL != "" || got.LightningURI != "" {
				t.Fatal("stale payment controls", got)
			}
		})
	}
}

func TestTipQRServesOnlyBoundedPNGWithoutRedirectingCredentials(t *testing.T) {
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer target.Close()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		want int
	}{{"png", 200}, {"html", 502}, {"oversized", 502}, {"expired", 409}, {"redirect", 502}} {
		t.Run(test.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/tips/tip_123/qr" || r.Header.Get("Authorization") != "Bearer tip-secret" {
					t.Error("incorrect QR proxy request")
				}
				switch test.name {
				case "png":
					w.Write(encoded.Bytes())
				case "html":
					io.WriteString(w, "<script>alert(1)</script>")
				case "oversized":
					w.Write(encoded.Bytes())
					io.WriteString(w, strings.Repeat("x", 512<<10))
				case "expired":
					w.WriteHeader(http.StatusConflict)
				case "redirect":
					http.Redirect(w, r, target.URL, http.StatusFound)
				}
			}))
			defer upstream.Close()
			w := httptest.NewRecorder()
			tipTestServer(upstream.URL+"/tips").Routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/tips/tip_123/qr", nil))
			if w.Code != test.want || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(w.Code, w.Body.String())
			}
			if test.name == "png" && (!bytes.Equal(w.Body.Bytes(), encoded.Bytes()) || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff") {
				t.Fatal("unsafe or altered QR")
			}
		})
	}
	if redirected.Load() != 0 {
		t.Fatal("followed QR redirect")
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
