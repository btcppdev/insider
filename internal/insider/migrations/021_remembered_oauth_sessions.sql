ALTER TABLE insider_sessions ADD COLUMN oauth_token_cipher bytea;
ALTER TABLE insider_sessions ADD COLUMN verified_at timestamptz;
