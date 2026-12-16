package insider

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type XConnection struct {
	UserID, Username, DisplayName        string
	TokenCipher                          []byte
	ExpiresAt, ConnectedAt               time.Time
	PublishingEnabled, ReconnectRequired bool
}

type XConnectionStore interface {
	XConnection(context.Context) (*XConnection, error)
	SaveXConnection(context.Context, *XConnection) error
	// Hold the connection lock through refresh and durable token rotation, including
	// across different server processes. A failed callback leaves it unchanged.
	UpdateXConnection(context.Context, func(*XConnection) error) error
}

func cloneXConnection(c *XConnection) *XConnection {
	if c == nil {
		return nil
	}
	copy := *c
	copy.TokenCipher = append([]byte(nil), c.TokenCipher...)
	return &copy
}

func (s *MemoryStore) XConnection(_ context.Context) (*XConnection, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.xConnection == nil {
		return nil, ErrNotFound
	}
	return cloneXConnection(s.xConnection), nil
}
func (s *MemoryStore) SaveXConnection(_ context.Context, c *XConnection) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.xConnection = cloneXConnection(c)
	return nil
}
func (s *MemoryStore) UpdateXConnection(_ context.Context, update func(*XConnection) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.xConnection == nil {
		return ErrNotFound
	}
	c := cloneXConnection(s.xConnection)
	if err := update(c); err != nil {
		return err
	}
	s.xConnection = c
	return nil
}

const xConnectionSelect = `SELECT user_id,username,display_name,token_cipher,expires_at,connected_at,publishing_enabled,reconnect_required FROM insider_x_connection WHERE singleton`

func scanXConnection(row pgx.Row) (*XConnection, error) {
	c := new(XConnection)
	err := row.Scan(&c.UserID, &c.Username, &c.DisplayName, &c.TokenCipher, &c.ExpiresAt, &c.ConnectedAt, &c.PublishingEnabled, &c.ReconnectRequired)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}
func (s *PostgresStore) XConnection(ctx context.Context) (*XConnection, error) {
	return scanXConnection(s.pool.QueryRow(ctx, xConnectionSelect))
}
func (s *PostgresStore) SaveXConnection(ctx context.Context, c *XConnection) error {
	if c == nil {
		_, err := s.pool.Exec(ctx, `DELETE FROM insider_x_connection WHERE singleton`)
		return err
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO insider_x_connection(singleton,user_id,username,display_name,token_cipher,expires_at,connected_at,publishing_enabled,reconnect_required) VALUES(true,$1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(singleton) DO UPDATE SET user_id=excluded.user_id,username=excluded.username,display_name=excluded.display_name,token_cipher=excluded.token_cipher,expires_at=excluded.expires_at,connected_at=excluded.connected_at,publishing_enabled=excluded.publishing_enabled,reconnect_required=excluded.reconnect_required`, c.UserID, c.Username, c.DisplayName, c.TokenCipher, c.ExpiresAt, c.ConnectedAt, c.PublishingEnabled, c.ReconnectRequired)
	return err
}
func (s *PostgresStore) UpdateXConnection(ctx context.Context, update func(*XConnection) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	c, err := scanXConnection(tx.QueryRow(ctx, xConnectionSelect+` FOR UPDATE`))
	if err != nil {
		return err
	}
	if err = update(c); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE insider_x_connection SET user_id=$1,username=$2,display_name=$3,token_cipher=$4,expires_at=$5,connected_at=$6,publishing_enabled=$7,reconnect_required=$8 WHERE singleton`, c.UserID, c.Username, c.DisplayName, c.TokenCipher, c.ExpiresAt, c.ConnectedAt, c.PublishingEnabled, c.ReconnectRequired)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
