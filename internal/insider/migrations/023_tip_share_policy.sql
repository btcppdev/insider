CREATE TABLE insider_tip_share_policy_history (
    version bigint PRIMARY KEY CHECK (version > 0),
    settings jsonb NOT NULL,
    changed_by text NOT NULL,
    publication_id text NOT NULL DEFAULT '',
    changed_at timestamptz NOT NULL DEFAULT now()
);
