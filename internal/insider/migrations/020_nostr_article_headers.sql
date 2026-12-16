CREATE TABLE insider_article_headers (
 source_digest text PRIMARY KEY CHECK (source_digest ~ '^[0-9a-f]{64}$'),
 jpeg bytea NOT NULL CHECK (octet_length(jpeg) BETWEEN 1 AND 5000000),
 created_at timestamptz NOT NULL DEFAULT now()
);

-- The new image URL changes the exact event. Preserve schedules while waiting
-- for approval; already published events retain their existing delivery state.
UPDATE insider_publications SET nostr_approval_required=true, updated_at=now()
 WHERE status='scheduled' AND 'nostr'=ANY(destinations) AND cover_url<>'';
