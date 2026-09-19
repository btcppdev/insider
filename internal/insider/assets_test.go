package insider

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestValidateAssetRequest(t *testing.T) {
	request, err := validateAssetRequest(AssetRequest{Name: "../Protocol Diagram.png", ContentType: "image/png", Size: 2048, Alt: "Protocol diagram"}, DefaultMaxAssetBytes)
	if err != nil {
		t.Fatal(err)
	}
	if request.Name != "Protocol-Diagram.png" || request.Kind != AssetImage {
		t.Fatalf("unexpected normalized request: %#v", request)
	}
	if _, err := validateAssetRequest(AssetRequest{Name: "payload.svg", ContentType: "image/svg+xml", Size: 100}, DefaultMaxAssetBytes); err == nil {
		t.Fatal("SVG upload should be rejected")
	}
	if _, err := validateAssetRequest(AssetRequest{Name: "video.txt", ContentType: "video/mp4", Size: 100}, DefaultMaxAssetBytes); err == nil {
		t.Fatal("mismatched extension should be rejected")
	}
}

func TestAssetMarkdownMatchesMediaKind(t *testing.T) {
	tests := []struct {
		kind AssetKind
		want string
	}{
		{AssetImage, `![Network map](https://cdn.example/network.png)`},
		{AssetVideo, `![Network map](https://cdn.example/network.png "video")`},
		{AssetAudio, `![Network map](https://cdn.example/network.png "audio")`},
		{AssetDocument, `[network.png](https://cdn.example/network.png)`},
	}
	for _, test := range tests {
		asset := &PreparedAsset{Kind: test.kind, Name: "network.png", PublicURL: "https://cdn.example/network.png"}
		if got := assetMarkdown(asset, "Network map"); got != test.want {
			t.Errorf("assetMarkdown(%s) = %q, want %q", test.kind, got, test.want)
		}
	}
}

func TestLocalAssetUploadFlow(t *testing.T) {
	storage, err := NewLocalAssetStorage(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	store := NewMemoryStore(testPublication())
	server := NewServer(ServerConfig{
		BaseURL:         "http://example.test",
		BitcoinPlusPlus: "https://btcpp.dev",
		TrackingSecret:  []byte("secret"),
		DemoMode:        true,
		PodcastArtwork:  "http://example.test/static/podcast-artwork.svg",
		AssetStorage:    storage,
	}, store, log.New(io.Discard, "", 0))
	testServer := httptest.NewServer(server.Routes())
	defer testServer.Close()
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}

	response, err := client.Get(testServer.URL + "/studio/articles/new")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	csrf := between(string(body), `name="csrf" value="`, `"`)
	if csrf == "" {
		t.Fatal("missing CSRF token")
	}

	payload, _ := json.Marshal(AssetRequest{Name: "diagram.png", ContentType: "image/png", Size: 8, Alt: "Node diagram"})
	request, _ := http.NewRequest(http.MethodPost, testServer.URL+"/studio/assets/prepare", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-CSRF-Token", csrf)
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		body, _ = io.ReadAll(response.Body)
		t.Fatalf("prepare upload: %d %s", response.StatusCode, body)
	}
	var prepared PreparedAsset
	if err := json.NewDecoder(response.Body).Decode(&prepared); err != nil {
		t.Fatal(err)
	}
	if prepared.Direct || prepared.Markdown == "" || prepared.Kind != AssetImage {
		t.Fatalf("unexpected prepared asset: %#v", prepared)
	}

	uploadURL, _ := url.Parse(prepared.UploadURL)
	request, _ = http.NewRequest(http.MethodPut, testServer.URL+uploadURL.RequestURI(), strings.NewReader("PNG DATA"))
	request.Header.Set("Content-Type", "image/png")
	request.Header.Set("X-CSRF-Token", csrf)
	response, err = client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("upload: %d", response.StatusCode)
	}

	publicURL, _ := url.Parse(prepared.PublicURL)
	response, err = client.Get(testServer.URL + publicURL.RequestURI())
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || string(stored) != "PNG DATA" {
		t.Fatalf("stored asset: %d %q", response.StatusCode, stored)
	}
}

func TestSpacesAssetUploadIsPresignedWithoutNetworkCall(t *testing.T) {
	storage, err := NewSpacesAssetStorage(SpacesAssetConfig{Endpoint: "https://nyc3.digitaloceanspaces.com", Region: "nyc3", Bucket: "btcpp", Key: "key", Secret: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	asset, err := storage.Prepare(context.Background(), AssetRequest{Name: "diagram.png", ContentType: "image/png", Size: 123, Kind: AssetImage})
	if err != nil {
		t.Fatal(err)
	}
	if !asset.Direct || !strings.HasPrefix(asset.PublicURL, "https://btcpp.nyc3.digitaloceanspaces.com/insider/") {
		t.Fatalf("unexpected Spaces asset: %#v", asset)
	}
	parsed, err := url.Parse(asset.UploadURL)
	if err != nil || parsed.Query().Get("X-Amz-Signature") == "" {
		t.Fatalf("upload URL was not presigned: %q", asset.UploadURL)
	}
}
