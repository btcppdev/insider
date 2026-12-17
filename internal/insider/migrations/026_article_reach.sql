CREATE TABLE insider_article_reach (
  publication_id uuid PRIMARY KEY REFERENCES insider_publications(id) ON DELETE CASCADE,
  preview_views bigint NOT NULL DEFAULT 0 CHECK (preview_views >= 0),
  counted_since timestamptz,
  x_post_id text NOT NULL DEFAULT '',
  x_metrics jsonb,
  x_observed_at timestamptz,
  x_attempted_at timestamptz,
  x_error text NOT NULL DEFAULT ''
);

-- A random, single-page receipt prevents beacon retries from adding views.
-- It contains no visitor identifier, IP, user agent, referrer or account data.
CREATE TABLE insider_article_view_receipts (
  nonce uuid PRIMARY KEY,
  expires_at timestamptz NOT NULL
);
CREATE INDEX insider_article_view_receipts_expiry ON insider_article_view_receipts(expires_at);
