-- Anonymous daily counts; no visitor or page identifiers are retained here.
-- Lifetime totals cannot be backfilled into days without inventing dates.
CREATE TABLE insider_article_reach_daily (
  publication_id uuid NOT NULL REFERENCES insider_publications(id) ON DELETE CASCADE,
  day date NOT NULL,
  full_views bigint NOT NULL DEFAULT 0 CHECK (full_views >= 0),
  preview_views bigint NOT NULL DEFAULT 0 CHECK (preview_views >= 0),
  PRIMARY KEY (publication_id, day)
);
