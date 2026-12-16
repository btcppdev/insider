CREATE TABLE insider_x_connection (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 user_id text NOT NULL,
 username text NOT NULL,
 display_name text NOT NULL,
 token_cipher bytea NOT NULL,
 expires_at timestamptz NOT NULL,
 connected_at timestamptz NOT NULL,
 publishing_enabled boolean NOT NULL DEFAULT false,
 reconnect_required boolean NOT NULL DEFAULT false
);
