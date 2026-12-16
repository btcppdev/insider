CREATE TABLE insider_x_article_staging (
 publication_id uuid PRIMARY KEY REFERENCES insider_publications(id) ON DELETE CASCADE,
 source_digest text NOT NULL,
 article_id text NOT NULL DEFAULT '',
 state text NOT NULL CHECK (state IN ('creating','ready','failed')),
 attempt uuid NOT NULL,
 lease_until timestamptz NOT NULL,
 retry_at timestamptz NOT NULL,
 last_error text NOT NULL DEFAULT '',
 obsolete_ids jsonb NOT NULL DEFAULT '[]',
 updated_at timestamptz NOT NULL DEFAULT now()
);
