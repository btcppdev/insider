package insider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const DefaultMaxAssetBytes int64 = 512 << 20

type AssetKind string

const (
	AssetImage    AssetKind = "image"
	AssetVideo    AssetKind = "video"
	AssetAudio    AssetKind = "audio"
	AssetDocument AssetKind = "document"
)

type AssetRequest struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Alt         string `json:"alt"`
	Kind        AssetKind
}

type PreparedAsset struct {
	UploadURL  string            `json:"upload_url"`
	PublicURL  string            `json:"public_url"`
	Method     string            `json:"method"`
	Headers    map[string]string `json:"headers"`
	Markdown   string            `json:"markdown"`
	Kind       AssetKind         `json:"kind"`
	Name       string            `json:"name"`
	Direct     bool              `json:"direct"`
	ObjectKey  string            `json:"-"`
	ValidUntil time.Time         `json:"-"`
}

type AssetStorage interface {
	Prepare(context.Context, AssetRequest) (*PreparedAsset, error)
}

type localPendingAsset struct {
	ContentType string
	Size        int64
	ExpiresAt   time.Time
}

type LocalAssetStorage struct {
	root    string
	baseURL string
	mu      sync.Mutex
	pending map[string]localPendingAsset
	now     func() time.Time
}

func NewLocalAssetStorage(root, baseURL string) (*LocalAssetStorage, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("local asset directory is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve local asset directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0o750); err != nil {
		return nil, fmt.Errorf("create local asset directory: %w", err)
	}
	return &LocalAssetStorage{root: absolute, baseURL: strings.TrimRight(baseURL, "/"), pending: make(map[string]localPendingAsset), now: time.Now}, nil
}

func (storage *LocalAssetStorage) Prepare(_ context.Context, request AssetRequest) (*PreparedAsset, error) {
	key := assetObjectKey(request.Name, storage.now())
	expiresAt := storage.now().Add(15 * time.Minute)
	storage.mu.Lock()
	storage.pruneLocked()
	storage.pending[key] = localPendingAsset{ContentType: request.ContentType, Size: request.Size, ExpiresAt: expiresAt}
	storage.mu.Unlock()
	publicURL := storage.baseURL + "/media/" + key
	return &PreparedAsset{
		UploadURL:  storage.baseURL + "/studio/assets/local/" + key,
		PublicURL:  publicURL,
		Method:     http.MethodPut,
		Headers:    map[string]string{"Content-Type": request.ContentType},
		Kind:       request.Kind,
		Name:       request.Name,
		ObjectKey:  key,
		ValidUntil: expiresAt,
	}, nil
}

func (storage *LocalAssetStorage) Put(ctx context.Context, key, contentType string, size int64, body io.Reader) error {
	key = strings.TrimPrefix(key, "/")
	storage.mu.Lock()
	storage.pruneLocked()
	pending, ok := storage.pending[key]
	if ok {
		delete(storage.pending, key)
	}
	storage.mu.Unlock()
	if !ok {
		return errors.New("upload ticket is invalid or expired")
	}
	if normalizeContentType(contentType) != pending.ContentType || size != pending.Size {
		return errors.New("upload does not match its ticket")
	}
	destination, err := storage.destination(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
		return fmt.Errorf("create asset directory: %w", err)
	}
	temporary := destination + ".part-" + secureRandom(8)
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return fmt.Errorf("create asset: %w", err)
	}
	written, copyErr := io.Copy(file, io.LimitReader(body, pending.Size+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil || written != pending.Size || ctx.Err() != nil {
		_ = os.Remove(temporary)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if copyErr != nil {
			return fmt.Errorf("write asset: %w", copyErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close asset: %w", closeErr)
		}
		return fmt.Errorf("asset size mismatch: got %d bytes, expected %d", written, pending.Size)
	}
	if err := os.Rename(temporary, destination); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("finish asset: %w", err)
	}
	return nil
}

func (storage *LocalAssetStorage) Handler() http.Handler {
	return http.FileServer(http.Dir(storage.root))
}

func (storage *LocalAssetStorage) destination(key string) (string, error) {
	destination := filepath.Join(storage.root, filepath.FromSlash(key))
	relative, err := filepath.Rel(storage.root, destination)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", errors.New("invalid asset key")
	}
	return destination, nil
}

func (storage *LocalAssetStorage) pruneLocked() {
	now := storage.now()
	for key, pending := range storage.pending {
		if now.After(pending.ExpiresAt) {
			delete(storage.pending, key)
		}
	}
}

func validateAssetRequest(request AssetRequest, maximum int64) (AssetRequest, error) {
	request.Name = sanitizeAssetName(request.Name)
	request.ContentType = normalizeContentType(request.ContentType)
	request.ContentType = canonicalAssetContentType(request.ContentType)
	request.Alt = strings.TrimSpace(request.Alt)
	if request.Name == "" {
		return request, errors.New("file name is required")
	}
	if request.Size <= 0 {
		return request, errors.New("file is empty")
	}
	if maximum <= 0 {
		maximum = DefaultMaxAssetBytes
	}
	if request.Size > maximum {
		return request, fmt.Errorf("file is larger than the %s upload limit", humanBytes(maximum))
	}

	if request.ContentType == "audio/x-m4a" {
		request.ContentType = "audio/mp4"
	}
	extension := strings.ToLower(filepath.Ext(request.Name))
	allowed := map[string]struct {
		Kind       AssetKind
		Extensions map[string]bool
		Maximum    int64
	}{
		"image/jpeg":      {AssetImage, extensions(".jpg", ".jpeg"), 25 << 20},
		"image/png":       {AssetImage, extensions(".png"), 25 << 20},
		"image/gif":       {AssetImage, extensions(".gif"), 25 << 20},
		"image/webp":      {AssetImage, extensions(".webp"), 25 << 20},
		"image/avif":      {AssetImage, extensions(".avif"), 25 << 20},
		"video/mp4":       {AssetVideo, extensions(".mp4", ".m4v"), maximum},
		"video/webm":      {AssetVideo, extensions(".webm"), maximum},
		"video/quicktime": {AssetVideo, extensions(".mov"), maximum},
		"audio/mpeg":      {AssetAudio, extensions(".mp3"), maximum},
		"audio/mp4":       {AssetAudio, extensions(".m4a", ".mp4"), maximum},
		"audio/ogg":       {AssetAudio, extensions(".ogg", ".oga"), maximum},
		"audio/wav":       {AssetAudio, extensions(".wav"), maximum},
		"application/pdf": {AssetDocument, extensions(".pdf"), 50 << 20},
		"application/zip": {AssetDocument, extensions(".zip"), 50 << 20},
		"text/plain":      {AssetDocument, extensions(".txt", ".md"), 10 << 20},
	}
	rule, ok := allowed[request.ContentType]
	if !ok || !rule.Extensions[extension] {
		return request, errors.New("supported files are JPG, PNG, GIF, WebP, AVIF, MP4, WebM, MOV, MP3, M4A, OGG, WAV, PDF, ZIP, TXT, and Markdown")
	}
	if request.Size > rule.Maximum {
		return request, fmt.Errorf("%s files are limited to %s", rule.Kind, humanBytes(rule.Maximum))
	}
	request.Kind = rule.Kind
	return request, nil
}

func assetMarkdown(asset *PreparedAsset, alt string) string {
	label := markdownLabel(strings.TrimSpace(alt))
	if label == "" {
		label = markdownLabel(strings.TrimSuffix(asset.Name, filepath.Ext(asset.Name)))
	}
	switch asset.Kind {
	case AssetImage:
		return fmt.Sprintf("![%s](%s)", label, asset.PublicURL)
	case AssetVideo:
		return fmt.Sprintf("![%s](%s \"video\")", label, asset.PublicURL)
	case AssetAudio:
		return fmt.Sprintf("![%s](%s \"audio\")", label, asset.PublicURL)
	default:
		return fmt.Sprintf("[%s](%s)", markdownLabel(asset.Name), asset.PublicURL)
	}
}

func assetObjectKey(name string, now time.Time) string {
	return "insider/" + now.UTC().Format("2006/01") + "/" + secureRandom(12) + "-" + sanitizeAssetName(name)
}

func sanitizeAssetName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	var out strings.Builder
	dash := false
	for _, current := range name {
		if current >= 'a' && current <= 'z' || current >= 'A' && current <= 'Z' || current >= '0' && current <= '9' || current == '.' || current == '_' || current == '-' {
			out.WriteRune(current)
			dash = false
		} else if out.Len() > 0 && !dash {
			out.WriteByte('-')
			dash = true
		}
		if out.Len() >= 120 {
			break
		}
	}
	return strings.Trim(out.String(), ".-_ ")
}

func normalizeContentType(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if index := strings.IndexByte(value, ';'); index >= 0 {
		value = strings.TrimSpace(value[:index])
	}
	return value
}

func canonicalAssetContentType(value string) string {
	aliases := map[string]string{
		"application/x-zip-compressed": "application/zip",
		"audio/x-m4a":                  "audio/mp4",
		"audio/x-wav":                  "audio/wav",
		"text/markdown":                "text/plain",
		"video/x-m4v":                  "video/mp4",
	}
	if canonical := aliases[value]; canonical != "" {
		return canonical
	}
	return value
}

func extensions(values ...string) map[string]bool {
	result := make(map[string]bool, len(values))
	for _, value := range values {
		result[value] = true
	}
	return result
}

func markdownLabel(value string) string {
	return strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]").Replace(value)
}

func humanBytes(value int64) string {
	const mebibyte = 1 << 20
	if value%mebibyte == 0 {
		return fmt.Sprintf("%d MB", value/mebibyte)
	}
	return fmt.Sprintf("%d bytes", value)
}
