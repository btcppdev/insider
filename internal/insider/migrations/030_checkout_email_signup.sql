CREATE TABLE insider_checkout_signups (
  token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash)=32),
  subscriber_id uuid NOT NULL REFERENCES insider_subscribers(id) ON DELETE CASCADE,
  request_id text NOT NULL UNIQUE,
  article_slug text NOT NULL DEFAULT '',
  return_to text NOT NULL,
  term text NOT NULL CHECK (term IN ('','monthly','annual')),
  provider text NOT NULL CHECK (provider IN ('stripe','opennode')),
  amount_cents bigint NOT NULL CHECK (amount_cents>0),
  recurring boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  consumed_at timestamptz,
  CHECK (expires_at>created_at),
  CHECK (NOT recurring OR (provider='stripe' AND article_slug='')),
  CHECK ((article_slug='' AND term<>'') OR (article_slug<>'' AND term=''))
);
CREATE INDEX insider_checkout_signups_subscriber_created ON insider_checkout_signups(subscriber_id,created_at);

ALTER TABLE insider_transactional_email_outbox DROP CONSTRAINT insider_transactional_email_outbox_kind_check;
ALTER TABLE insider_transactional_email_outbox ADD CONSTRAINT insider_transactional_email_outbox_kind_check CHECK (kind IN (
 'insider.subscription_confirmation','insider.checkout_confirmation','insider.editorial_test','insider.receipt','insider.receipt_adjustment','insider.subscription_cancellation','insider.subscription_renewal_reminder'
));
