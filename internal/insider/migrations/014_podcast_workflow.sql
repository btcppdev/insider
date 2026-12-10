CREATE TABLE insider_podcast_show (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    version bigint NOT NULL CHECK (version > 0),
    settings jsonb NOT NULL
);
ALTER TABLE insider_publications ADD COLUMN podcast_metadata jsonb NOT NULL DEFAULT '{}';
