package insider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Freeze rendered headers before signing. An approved image URL must continue
// serving the same bytes after edits, source removal, or an application restart.
type articleHeaderStore interface {
	ArticleHeader(context.Context, string) ([]byte, error)
	SaveArticleHeader(context.Context, string, []byte) error
}

func articleHeaderSource(p *Publication, canonical string) (key, source string, err error) {
	base, err := url.Parse(canonical)
	if err != nil || base.Host == "" {
		return "", "", errors.New("article header needs a canonical URL")
	}
	ref, err := url.Parse(p.CoverURL)
	if err != nil || p.CoverURL == "" {
		return "", "", errors.New("article header needs a cover image")
	}
	ref = base.ResolveReference(ref)
	if ref.User != nil || ref.Host == "" || (ref.Scheme != "https" && ref.Scheme != "http") || !validXCoverPosition(p.XCoverPosition) {
		return "", "", errors.New("invalid article header image or crop")
	}
	position := p.XCoverPosition
	if position == "center" {
		position = ""
	}
	source = ref.String()
	digest := sha256.Sum256([]byte(xCoverDesign + "\x00" + source + "\x00" + position))
	return hex.EncodeToString(digest[:]), source, nil
}

func nostrHeaderURL(p *Publication, canonical string) string {
	key, _, err := articleHeaderSource(p, canonical)
	if err != nil {
		return p.CoverURL
	}
	base, _ := url.Parse(canonical)
	return base.ResolveReference(&url.URL{Path: "/article-headers/" + key + ".jpg"}).String()
}

func (server *Server) ensureNostrHeader(ctx context.Context, p *Publication) error {
	if p.CoverURL == "" {
		return nil
	}
	store, ok := server.store.(articleHeaderStore)
	if !ok {
		return errors.New("article header storage is unavailable")
	}
	key, source, err := articleHeaderSource(p, server.publisher.canonicalURL(p))
	if err != nil {
		return err
	}
	if _, err := store.ArticleHeader(ctx, key); err == nil {
		return nil
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	cover, err := server.socialCover(ctx, source)
	if err != nil || cover == nil {
		return errors.New("could not load the Nostr header; check the cover in Artwork & media")
	}
	data, err := xCoverJPEG(cover, p.XCoverPosition)
	if err != nil {
		return err
	}
	return store.SaveArticleHeader(ctx, key, data)
}

func (server *Server) articleHeader(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	file := r.PathValue("file")
	key := strings.TrimSuffix(file, ".jpg")
	store, ok := server.store.(articleHeaderStore)
	if !ok || file == key || !validArticleHeaderKey(key) {
		http.NotFound(w, r)
		return
	}
	data, err := store.ArticleHeader(r.Context(), key)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		server.internalError(w, err)
		return
	}
	digest := sha256.Sum256(data)
	w.Header().Set("ETag", `"`+hex.EncodeToString(digest[:])+`"`)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, file, time.Time{}, bytes.NewReader(data))
}

func validArticleHeaderKey(key string) bool {
	decoded, err := hex.DecodeString(key)
	return err == nil && len(decoded) == sha256.Size && strings.ToLower(key) == key
}

func validateArticleHeader(key string, data []byte) error {
	if !validArticleHeaderKey(key) || len(data) == 0 || len(data) > 5_000_000 {
		return errors.New("invalid article header")
	}
	return nil
}

func (store *MemoryStore) ArticleHeader(_ context.Context, key string) ([]byte, error) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	data, ok := store.articleHeaders[key]
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(data), nil
}

func (store *MemoryStore) SaveArticleHeader(_ context.Context, key string, data []byte) error {
	if err := validateArticleHeader(key, data); err != nil {
		return err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.articleHeaders == nil {
		store.articleHeaders = make(map[string][]byte)
	}
	if _, ok := store.articleHeaders[key]; !ok {
		store.articleHeaders[key] = bytes.Clone(data)
	}
	return nil
}

func (store *PostgresStore) ArticleHeader(ctx context.Context, key string) ([]byte, error) {
	var data []byte
	err := store.pool.QueryRow(ctx, `SELECT jpeg FROM insider_article_headers WHERE source_digest=$1`, key).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return data, err
}

func (store *PostgresStore) SaveArticleHeader(ctx context.Context, key string, data []byte) error {
	if err := validateArticleHeader(key, data); err != nil {
		return err
	}
	_, err := store.pool.Exec(ctx, `INSERT INTO insider_article_headers(source_digest,jpeg) VALUES($1,$2) ON CONFLICT(source_digest) DO NOTHING`, key, data)
	if err != nil {
		return fmt.Errorf("save article header: %w", err)
	}
	return nil
}
