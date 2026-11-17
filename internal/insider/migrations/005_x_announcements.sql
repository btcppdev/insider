ALTER TABLE insider_deliveries DROP CONSTRAINT insider_deliveries_status_check;
ALTER TABLE insider_deliveries ADD CONSTRAINT insider_deliveries_status_check CHECK(status IN('pending','processing','accepted','published','waiting_configuration','failed','canceled','needs_review'));
CREATE TABLE insider_x_posts (
 job_key text PRIMARY KEY REFERENCES insider_deliveries(idempotency_key) ON DELETE CASCADE,
 text text NOT NULL,
 attempt uuid NOT NULL,
 state text NOT NULL CHECK(state IN('sending','retry','accepted')),
 post_id text NOT NULL DEFAULT ''
);
