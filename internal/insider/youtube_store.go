package insider

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type YouTubeConnection struct {
	ChannelID, ChannelName string
	RefreshCipher          []byte
	ConnectedAt            time.Time
}

type YouTubeUpload struct {
	Key, ChannelID, Title, Description, MediaURL, MIMEType string
	Bytes, Offset                                          int64
	SourceETag, SessionURL, VideoID, State                 string
	CreatedAt                                              time.Time
}

type YouTubeStore interface {
	YouTubeConnection(context.Context) (*YouTubeConnection, error)
	SaveYouTubeConnection(context.Context, *YouTubeConnection) error
	YouTubeUpload(context.Context, *Delivery, YouTubeUpload) (YouTubeUpload, error)
	SaveYouTubeUpload(context.Context, *Delivery, YouTubeUpload) error
}

func (s *MemoryStore) YouTubeConnection(_ context.Context) (*YouTubeConnection, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.youtubeConnection == nil {
		return nil, ErrNotFound
	}
	copy := *s.youtubeConnection
	copy.RefreshCipher = append([]byte(nil), copy.RefreshCipher...)
	return &copy, nil
}
func (s *MemoryStore) SaveYouTubeConnection(_ context.Context, c *YouTubeConnection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c == nil {
		s.youtubeConnection = nil
		return nil
	}
	copy := *c
	copy.RefreshCipher = append([]byte(nil), copy.RefreshCipher...)
	s.youtubeConnection = &copy
	return nil
}
func (s *MemoryStore) youtubeLeaseLocked(d *Delivery) bool {
	for _, current := range s.deliveries[d.PublicationID] {
		if current.ID == d.ID && current.Destination == DestinationYouTube && current.IdempotencyKey == d.IdempotencyKey && current.Status == DeliveryProcessing && current.LeasedBy == d.LeasedBy && current.Attempts == d.Attempts && current.LeaseUntil != nil && d.LeaseUntil != nil && current.LeaseUntil.Equal(*d.LeaseUntil) && current.LeaseUntil.After(time.Now()) {
			return true
		}
	}
	return false
}
func (s *MemoryStore) YouTubeUpload(_ context.Context, d *Delivery, initial YouTubeUpload) (YouTubeUpload, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.youtubeLeaseLocked(d) {
		return YouTubeUpload{}, ErrNotFound
	}
	if s.youtubeUploads == nil {
		s.youtubeUploads = map[string]YouTubeUpload{}
	}
	if current, ok := s.youtubeUploads[d.IdempotencyKey]; ok {
		return current, nil
	}
	initial.Key = d.IdempotencyKey
	s.youtubeUploads[d.IdempotencyKey] = initial
	return initial, nil
}
func (s *MemoryStore) SaveYouTubeUpload(_ context.Context, d *Delivery, upload YouTubeUpload) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.youtubeLeaseLocked(d) || upload.Key != d.IdempotencyKey {
		return ErrNotFound
	}
	if _, ok := s.youtubeUploads[upload.Key]; !ok {
		return ErrNotFound
	}
	s.youtubeUploads[upload.Key] = upload
	return nil
}

func (s *PostgresStore) YouTubeConnection(ctx context.Context) (*YouTubeConnection, error) {
	c := new(YouTubeConnection)
	err := s.pool.QueryRow(ctx, `SELECT channel_id,channel_name,refresh_token_cipher,connected_at FROM insider_youtube_connection WHERE singleton`).Scan(&c.ChannelID, &c.ChannelName, &c.RefreshCipher, &c.ConnectedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}
func (s *PostgresStore) SaveYouTubeConnection(ctx context.Context, c *YouTubeConnection) error {
	if c == nil {
		_, err := s.pool.Exec(ctx, `DELETE FROM insider_youtube_connection WHERE singleton`)
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO insider_youtube_connection(singleton,channel_id,channel_name,refresh_token_cipher,connected_at) VALUES(true,$1,$2,$3,$4) ON CONFLICT(singleton) DO UPDATE SET channel_id=excluded.channel_id,channel_name=excluded.channel_name,refresh_token_cipher=excluded.refresh_token_cipher,connected_at=excluded.connected_at`, c.ChannelID, c.ChannelName, c.RefreshCipher, c.ConnectedAt)
	return err
}
func lockYouTubeLease(ctx context.Context, tx pgx.Tx, d *Delivery) error {
	var id string
	err := tx.QueryRow(ctx, `SELECT id::text FROM insider_deliveries WHERE id=$1 AND publication_id=$2 AND destination='youtube' AND status='processing' AND leased_by=$3 AND attempts=$4 AND lease_until>now() AND lease_until=$5 AND idempotency_key=$6 FOR UPDATE`, d.ID, d.PublicationID, d.LeasedBy, d.Attempts, d.LeaseUntil, d.IdempotencyKey).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
func (s *PostgresStore) YouTubeUpload(ctx context.Context, d *Delivery, initial YouTubeUpload) (YouTubeUpload, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return YouTubeUpload{}, err
	}
	defer tx.Rollback(ctx)
	if err = lockYouTubeLease(ctx, tx, d); err != nil {
		return YouTubeUpload{}, err
	}
	initial.Key = d.IdempotencyKey
	raw, err := json.Marshal(initial)
	if err != nil {
		return YouTubeUpload{}, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO insider_youtube_uploads(job_key,snapshot) VALUES($1,$2) ON CONFLICT DO NOTHING`, d.IdempotencyKey, raw); err != nil {
		return YouTubeUpload{}, err
	}
	if err = tx.QueryRow(ctx, `SELECT snapshot FROM insider_youtube_uploads WHERE job_key=$1`, d.IdempotencyKey).Scan(&raw); err != nil {
		return YouTubeUpload{}, err
	}
	var current YouTubeUpload
	if err = json.Unmarshal(raw, &current); err != nil {
		return current, err
	}
	return current, tx.Commit(ctx)
}
func (s *PostgresStore) SaveYouTubeUpload(ctx context.Context, d *Delivery, u YouTubeUpload) error {
	if u.Key != d.IdempotencyKey {
		return ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lockYouTubeLease(ctx, tx, d); err != nil {
		return err
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return err
	}
	result, err := tx.Exec(ctx, `UPDATE insider_youtube_uploads SET snapshot=$2,updated_at=now() WHERE job_key=$1`, u.Key, raw)
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}
