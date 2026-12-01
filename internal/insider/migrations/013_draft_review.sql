CREATE TABLE insider_draft_reviews (
 publication_id uuid PRIMARY KEY REFERENCES insider_publications(id) ON DELETE CASCADE,
 data jsonb NOT NULL DEFAULT '{"versions":[],"suggestions":[],"comments":[]}'::jsonb
);
