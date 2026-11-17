ALTER TABLE insider_publications DROP CONSTRAINT insider_publications_destinations_check;
ALTER TABLE insider_publications ADD CONSTRAINT insider_publications_destinations_check CHECK(destinations <@ ARRAY['web','email','nostr','x','podcast_rss','youtube']::text[]);
ALTER TABLE insider_deliveries DROP CONSTRAINT insider_deliveries_destination_check;
ALTER TABLE insider_deliveries ADD CONSTRAINT insider_deliveries_destination_check CHECK(destination IN('web','email','nostr','x','podcast_rss','youtube'));

CREATE TABLE insider_youtube_connection (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 channel_id text NOT NULL,
 channel_name text NOT NULL,
 refresh_token_cipher bytea NOT NULL,
 connected_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE insider_youtube_uploads (
 job_key text PRIMARY KEY REFERENCES insider_deliveries(idempotency_key) ON DELETE CASCADE,
 snapshot jsonb NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now()
);
