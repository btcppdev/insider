CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS citext;

CREATE TABLE IF NOT EXISTS insider_schema_migrations (
  version text PRIMARY KEY,
  applied_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE insider_publications (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9]+(?:-[a-z0-9]+)*$'),
  kind text NOT NULL CHECK (kind IN ('article', 'post', 'podcast', 'video')),
  status text NOT NULL CHECK (status IN ('draft', 'in_review', 'scheduled', 'published')),
  access text NOT NULL CHECK (access IN ('public', 'subscribers', 'members')),
  series text NOT NULL DEFAULT 'deep-dives' CHECK (series IN (
    'last-week-in-bitcoin', 'bitcoin-core', 'deep-dives',
    'interviews', 'podcasts', 'friday-show'
  )),
  access_reason text NOT NULL DEFAULT '',
  title text NOT NULL,
  dek text NOT NULL DEFAULT '',
  markdown text NOT NULL,
  html text NOT NULL,
  cover_url text NOT NULL DEFAULT '',
  cover_alt text NOT NULL DEFAULT '',
  tags text[] NOT NULL DEFAULT '{}',
  authors jsonb NOT NULL CHECK (jsonb_typeof(authors) = 'array' AND jsonb_array_length(authors) > 0),
  media jsonb,
  podcast_guid text NOT NULL DEFAULT '' CHECK (length(podcast_guid) <= 500 AND podcast_guid !~ '[\r\n]'),
  search_document tsvector NOT NULL DEFAULT ''::tsvector,
  publish_at timestamptz,
  published_at timestamptz,
  public_at timestamptz,
  destinations text[] NOT NULL DEFAULT ARRAY['web','nostr','x']::text[] CHECK (
    destinations <@ ARRAY['web','email','nostr','x','podcast_rss']::text[]
  ),
  email_streams text[] NOT NULL DEFAULT '{}'::text[] CHECK (
    email_streams <@ ARRAY[
      'insider.last-week-in-bitcoin',
      'insider.bitcoin-core',
      'insider.deep-dives',
      'insider.interviews',
      'insider.podcasts',
      'insider.friday-show'
    ]::text[]
  ),
  email_subject text NOT NULL DEFAULT '',
  email_preview text NOT NULL DEFAULT '',
  email_send_at timestamptz,
  permanent_paywall_acknowledged boolean NOT NULL DEFAULT false,
  public_access_credit jsonb,
  public_access_credits jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(public_access_credits) = 'array'),
  public_access_contributor_count integer NOT NULL DEFAULT 0 CHECK (
    public_access_contributor_count >= jsonb_array_length(public_access_credits)
  ),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (status <> 'scheduled' OR publish_at IS NOT NULL),
  CHECK (kind <> 'podcast' OR media IS NOT NULL),
  CHECK (kind = 'podcast' OR podcast_guid = ''),
  CHECK (public_access_credit IS NULL OR jsonb_typeof(public_access_credit) = 'object')
);

CREATE UNIQUE INDEX insider_publications_podcast_guid_idx
  ON insider_publications(podcast_guid) WHERE podcast_guid <> '';

COMMENT ON COLUMN insider_publications.public_access_credit IS
  'Legacy single-reader public credit; new releases use public_access_credits.';
COMMENT ON COLUMN insider_publications.public_access_credits IS
  'Presentation-safe Bitcoin++ identity snapshots for readers who opted into public-release credit.';

CREATE FUNCTION insider_publication_search_update() RETURNS trigger AS $$
BEGIN
  NEW.search_document :=
    setweight(to_tsvector('english', coalesce(NEW.title, '')), 'A') ||
    setweight(to_tsvector('english', coalesce(NEW.dek, '')), 'B') ||
    setweight(to_tsvector('english', array_to_string(coalesce(NEW.tags, '{}'), ' ')), 'B') ||
    CASE WHEN NEW.access = 'public'
      THEN setweight(to_tsvector('english', coalesce(NEW.markdown, '')), 'D')
      ELSE ''::tsvector
    END;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER insider_publication_search_trigger
BEFORE INSERT OR UPDATE OF title, dek, tags, markdown, access
ON insider_publications FOR EACH ROW EXECUTE FUNCTION insider_publication_search_update();

CREATE INDEX insider_publications_search_idx
  ON insider_publications USING gin(search_document);
CREATE INDEX insider_publications_title_trgm_idx
  ON insider_publications USING gin(title gin_trgm_ops);
CREATE INDEX insider_publications_published_idx
  ON insider_publications(published_at DESC) WHERE status = 'published';
CREATE INDEX insider_publications_series_published_idx
  ON insider_publications(series, published_at DESC) WHERE status = 'published';
CREATE INDEX insider_publications_public_release_idx
  ON insider_publications(public_at)
  WHERE status = 'published' AND access <> 'public' AND public_at IS NOT NULL;

CREATE TABLE insider_deliveries (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  publication_id uuid NOT NULL REFERENCES insider_publications(id) ON DELETE CASCADE,
  destination text NOT NULL CHECK (destination IN ('web', 'email', 'nostr', 'x', 'podcast_rss')),
  status text NOT NULL CHECK (status IN (
    'pending', 'processing', 'accepted', 'published',
    'waiting_configuration', 'failed', 'canceled'
  )),
  external_id text NOT NULL DEFAULT '',
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  last_error text NOT NULL DEFAULT '',
  idempotency_key text NOT NULL UNIQUE,
  available_at timestamptz NOT NULL DEFAULT now(),
  lease_until timestamptz,
  leased_by text NOT NULL DEFAULT '',
  max_attempts integer NOT NULL DEFAULT 8 CHECK (max_attempts > 0),
  completed_at timestamptz,
  payload jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object'),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (publication_id, destination)
);

CREATE INDEX insider_deliveries_claim_idx
  ON insider_deliveries(available_at, created_at)
  WHERE status IN ('pending', 'failed', 'processing');

CREATE TABLE insider_nostr_signings (
  publication_id uuid PRIMARY KEY REFERENCES insider_publications(id) ON DELETE CASCADE,
  request_id uuid NOT NULL,
  state text NOT NULL CHECK (state IN ('requesting', 'awaiting_approval', 'signed', 'failed')),
  source_digest text NOT NULL CHECK (source_digest ~ '^[0-9a-f]{64}$'),
  unsigned_event jsonb NOT NULL CHECK (jsonb_typeof(unsigned_event) = 'object'),
  signed_event jsonb CHECK (signed_event IS NULL OR jsonb_typeof(signed_event) = 'object'),
  authorization_url text NOT NULL DEFAULT '',
  event_id text NOT NULL DEFAULT '',
  signer_pubkey text NOT NULL DEFAULT '',
  requested_by text NOT NULL CHECK (length(requested_by) > 0),
  last_error text NOT NULL DEFAULT '',
  requested_at timestamptz NOT NULL DEFAULT now(),
  signed_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (state = 'signed' AND signed_event IS NOT NULL AND event_id ~ '^[0-9a-f]{64}$' AND
      signer_pubkey ~ '^[0-9a-f]{64}$' AND signed_at IS NOT NULL) OR
    (state <> 'signed' AND signed_event IS NULL AND event_id = '' AND signed_at IS NULL)
  )
);

COMMENT ON TABLE insider_nostr_signings IS
  'Exact NIP-23 events approved and signed before publication; never contains an organization secret key.';

CREATE TABLE insider_subscribers (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  person_id text NOT NULL DEFAULT '',
  email citext NOT NULL,
  shared_contact_id text NOT NULL DEFAULT '',
  paused_until timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (email::text = '' OR (email::text = lower(btrim(email::text)) AND position('@' IN email::text) > 1))
);

CREATE UNIQUE INDEX insider_subscribers_email_idx ON insider_subscribers(email) WHERE email::text <> '';

CREATE UNIQUE INDEX insider_subscribers_person_idx
  ON insider_subscribers(person_id) WHERE person_id <> '';
CREATE INDEX insider_subscribers_pause_idx
  ON insider_subscribers(paused_until) WHERE paused_until IS NOT NULL;

CREATE TABLE insider_subscription_preferences (
  subscriber_id uuid NOT NULL REFERENCES insider_subscribers(id) ON DELETE CASCADE,
  stream text NOT NULL CHECK (stream IN (
    'insider.last-week-in-bitcoin', 'insider.bitcoin-core', 'insider.deep-dives',
    'insider.interviews', 'insider.podcasts', 'insider.friday-show'
  )),
  status text NOT NULL CHECK (status IN ('never_selected','subscribed','unsubscribed')),
  delivery_mode text NOT NULL CHECK (delivery_mode IN ('as_published','weekly_digest')),
  source text NOT NULL CHECK (source <> ''),
  consented_at timestamptz,
  unsubscribed_at timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(subscriber_id,stream),
  CHECK (delivery_mode = 'as_published' OR stream IN (
    'insider.deep-dives','insider.interviews','insider.podcasts'
  )),
  CHECK (
    (status = 'never_selected' AND consented_at IS NULL AND unsubscribed_at IS NULL) OR
    (status = 'subscribed' AND consented_at IS NOT NULL AND unsubscribed_at IS NULL) OR
    (status = 'unsubscribed' AND unsubscribed_at IS NOT NULL)
  )
);

CREATE INDEX insider_subscription_preferences_audience_idx
  ON insider_subscription_preferences(stream,delivery_mode,subscriber_id)
  WHERE status='subscribed';

CREATE TABLE insider_subscription_events (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  subscriber_id uuid NOT NULL REFERENCES insider_subscribers(id) ON DELETE RESTRICT,
  stream text NOT NULL,
  previous_status text NOT NULL CHECK (previous_status IN ('never_selected','subscribed','unsubscribed')),
  status text NOT NULL CHECK (status IN ('never_selected','subscribed','unsubscribed')),
  delivery_mode text NOT NULL CHECK (delivery_mode IN ('as_published','weekly_digest')),
  source text NOT NULL CHECK (source <> ''),
  occurred_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX insider_subscription_events_subscriber_idx
  ON insider_subscription_events(subscriber_id,occurred_at DESC);

CREATE TABLE insider_import_records (
  source_system text NOT NULL CHECK (source_system IN ('substack')),
  object_kind text NOT NULL CHECK (object_kind IN ('post','subscriber')),
  source_id text NOT NULL CHECK (length(source_id) BETWEEN 1 AND 200),
  local_id uuid NOT NULL,
  source_sha256 bytea NOT NULL CHECK (octet_length(source_sha256) = 32),
  imported_by text NOT NULL CHECK (length(imported_by) > 0),
  imported_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(source_system,object_kind,source_id),
  UNIQUE(object_kind,local_id)
);

COMMENT ON TABLE insider_import_records IS
  'Immutable reconciliation evidence for dry-run-reviewed legacy imports; contains no article body or subscriber email.';

CREATE FUNCTION insider_reject_import_record_mutation() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'import reconciliation records are immutable';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER insider_import_records_immutable
BEFORE UPDATE OR DELETE ON insider_import_records
FOR EACH ROW EXECUTE FUNCTION insider_reject_import_record_mutation();

CREATE TABLE insider_legacy_membership_imports (
  source_reference text PRIMARY KEY CHECK (length(source_reference) BETWEEN 1 AND 200),
  subscriber_id uuid NOT NULL REFERENCES insider_subscribers(id) ON DELETE RESTRICT,
  email citext NOT NULL,
  plan text NOT NULL CHECK (length(plan) BETWEEN 1 AND 100),
  started_at timestamptz NOT NULL,
  paid_through timestamptz NOT NULL CHECK (paid_through > started_at),
  source_sha256 bytea NOT NULL CHECK (octet_length(source_sha256) = 32),
  imported_by text NOT NULL CHECK (length(imported_by) > 0),
  reason text NOT NULL CHECK (length(reason) > 0),
  state text NOT NULL CHECK (state IN ('pending_identity','resolved','expired')),
  person_id text NOT NULL DEFAULT '',
  access_grant_id uuid,
  imported_at timestamptz NOT NULL DEFAULT now(),
  resolved_at timestamptz,
  resolved_by text NOT NULL DEFAULT '',
  CHECK (
    (state = 'pending_identity' AND person_id = '' AND access_grant_id IS NULL AND resolved_at IS NULL AND resolved_by = '') OR
    (state = 'resolved' AND person_id <> '' AND access_grant_id IS NOT NULL AND resolved_at IS NOT NULL AND resolved_by <> '') OR
    (state = 'expired' AND person_id = '' AND access_grant_id IS NULL AND resolved_at IS NULL AND resolved_by = '')
  )
);

CREATE INDEX insider_legacy_membership_pending_email_idx
  ON insider_legacy_membership_imports(email) WHERE state = 'pending_identity';

COMMENT ON TABLE insider_legacy_membership_imports IS
  'Substack paid-tier terms awaiting a verified Bitcoin++ identity; these are policy grants, never payment records.';

CREATE FUNCTION insider_guard_legacy_membership_import() RETURNS trigger AS $$
DECLARE linked_person text;
BEGIN
  IF TG_OP='INSERT' THEN
    -- Serialize imports with deletion before recording a contact address.
    SELECT person_id INTO linked_person FROM insider_subscribers WHERE id=NEW.subscriber_id FOR UPDATE;
    IF NEW.email::text='' OR EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id IN (linked_person,NEW.person_id)) THEN
      RAISE EXCEPTION 'cannot import contact data for a deleted account';
    END IF;
    RETURN NEW;
  END IF;
  IF TG_OP='UPDATE' AND NEW.email::text='' AND
    (to_jsonb(NEW)-'email')=(to_jsonb(OLD)-'email') AND EXISTS(
      SELECT 1 FROM insider_account_deletions d WHERE d.person_id=OLD.person_id OR EXISTS(
        SELECT 1 FROM insider_subscribers s WHERE s.id=OLD.subscriber_id AND s.person_id=d.person_id)
    ) THEN
    RETURN NEW;
  END IF;
  IF TG_OP='UPDATE' AND (OLD.email::text='' OR EXISTS(
    SELECT 1 FROM insider_account_deletions d WHERE d.person_id IN (OLD.person_id,NEW.person_id) OR EXISTS(
      SELECT 1 FROM insider_subscribers s WHERE s.id=OLD.subscriber_id AND s.person_id=d.person_id)
  )) THEN
    RAISE EXCEPTION 'deleted legacy import cannot be restored or resolved';
  END IF;
  IF TG_OP = 'UPDATE' AND OLD.state = 'pending_identity' AND NEW.state = 'resolved' AND
    OLD.source_reference = NEW.source_reference AND OLD.subscriber_id = NEW.subscriber_id AND
    OLD.email = NEW.email AND OLD.plan = NEW.plan AND OLD.started_at = NEW.started_at AND
    OLD.paid_through = NEW.paid_through AND OLD.source_sha256 = NEW.source_sha256 AND
    OLD.imported_by = NEW.imported_by AND OLD.reason = NEW.reason AND
    OLD.imported_at = NEW.imported_at AND NEW.person_id <> '' AND
    NEW.access_grant_id IS NOT NULL AND NEW.resolved_at IS NOT NULL AND NEW.resolved_by <> '' THEN
    RETURN NEW;
  END IF;
  IF TG_OP = 'UPDATE' AND OLD.state = 'pending_identity' AND NEW.state = 'expired' AND
    OLD.source_reference = NEW.source_reference AND OLD.subscriber_id = NEW.subscriber_id AND
    OLD.email = NEW.email AND OLD.plan = NEW.plan AND OLD.started_at = NEW.started_at AND
    OLD.paid_through = NEW.paid_through AND OLD.source_sha256 = NEW.source_sha256 AND
    OLD.imported_by = NEW.imported_by AND OLD.reason = NEW.reason AND
    OLD.imported_at = NEW.imported_at AND NEW.person_id = '' AND
    NEW.access_grant_id IS NULL AND NEW.resolved_at IS NULL AND NEW.resolved_by = '' THEN
    RETURN NEW;
  END IF;
  RAISE EXCEPTION 'legacy membership imports are immutable except for verified identity resolution';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER insider_legacy_membership_imports_guard
BEFORE INSERT OR UPDATE OR DELETE ON insider_legacy_membership_imports
FOR EACH ROW EXECUTE FUNCTION insider_guard_legacy_membership_import();

CREATE TABLE insider_subscriber_tokens (
  token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash)=32),
  subscriber_id uuid NOT NULL REFERENCES insider_subscribers(id) ON DELETE CASCADE,
  purpose text NOT NULL CHECK (purpose IN ('confirmation','preferences')),
  stream text NOT NULL DEFAULT '',
  source text NOT NULL CHECK (source <> ''),
  expires_at timestamptz NOT NULL,
  consumed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (purpose='confirmation' AND stream IN (
      'insider.last-week-in-bitcoin', 'insider.bitcoin-core', 'insider.deep-dives',
      'insider.interviews', 'insider.podcasts', 'insider.friday-show'
    )) OR (purpose='preferences' AND stream='')
  ),
  CHECK (expires_at > created_at),
  CHECK (purpose='confirmation' OR consumed_at IS NULL)
);

CREATE INDEX insider_subscriber_tokens_expiry_idx
  ON insider_subscriber_tokens(expires_at);

CREATE TABLE insider_campaign_audiences (
  delivery_id uuid PRIMARY KEY REFERENCES insider_deliveries(id) ON DELETE CASCADE,
  publication_id uuid NOT NULL REFERENCES insider_publications(id) ON DELETE CASCADE,
  idempotency_key text NOT NULL UNIQUE CHECK (length(idempotency_key) > 0),
  streams text[] NOT NULL CHECK (
    cardinality(streams) > 0 AND streams <@ ARRAY[
      'insider.last-week-in-bitcoin', 'insider.bitcoin-core', 'insider.deep-dives',
      'insider.interviews', 'insider.podcasts', 'insider.friday-show'
    ]::text[]
  ),
  delivery_mode text NOT NULL CHECK (delivery_mode IN ('as_published','weekly_digest')),
  suppressed_count integer NOT NULL DEFAULT 0 CHECK (suppressed_count >= 0),
  frozen_at timestamptz NOT NULL,
  UNIQUE(delivery_id,publication_id),
  UNIQUE(delivery_id,idempotency_key)
);

COMMENT ON TABLE insider_campaign_audiences IS
  'Immutable local-consent and shared-suppression snapshot; the mailer may deliver but never expand it.';

CREATE TABLE insider_campaign_audience_recipients (
  delivery_id uuid NOT NULL,
  subscriber_id uuid NOT NULL REFERENCES insider_subscribers(id) ON DELETE RESTRICT,
  email citext NOT NULL,
  shared_contact_id text NOT NULL DEFAULT '',
  PRIMARY KEY(delivery_id,subscriber_id),
  FOREIGN KEY(delivery_id) REFERENCES insider_campaign_audiences(delivery_id) ON DELETE CASCADE,
  CHECK (email::text = '' OR (email::text = lower(btrim(email::text)) AND position('@' IN email::text) > 1))
);

CREATE UNIQUE INDEX insider_campaign_recipient_email_idx ON insider_campaign_audience_recipients(delivery_id,email) WHERE email::text <> '';

CREATE FUNCTION insider_reject_campaign_audience_mutation() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'campaign audiences are immutable';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER insider_campaign_audiences_immutable
BEFORE UPDATE ON insider_campaign_audiences
FOR EACH ROW EXECUTE FUNCTION insider_reject_campaign_audience_mutation();


CREATE FUNCTION insider_reject_subscription_event_mutation() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'subscription consent events are append-only';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER insider_subscription_events_immutable
BEFORE UPDATE OR DELETE ON insider_subscription_events
FOR EACH ROW EXECUTE FUNCTION insider_reject_subscription_event_mutation();

CREATE TABLE insider_delivery_events (
  id bigserial PRIMARY KEY,
  delivery_id uuid NOT NULL REFERENCES insider_deliveries(id) ON DELETE CASCADE,
  from_status text NOT NULL DEFAULT '',
  to_status text NOT NULL,
  attempt integer NOT NULL DEFAULT 0,
  detail text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX insider_delivery_events_delivery_idx
  ON insider_delivery_events(delivery_id, created_at);

CREATE TABLE insider_deleted_tracking_recipients (
 recipient_hash text PRIMARY KEY CHECK (recipient_hash ~ '^[0-9a-f]{24}$')
);

CREATE TABLE insider_email_open_events (
  id bigserial PRIMARY KEY,
  publication_id uuid NOT NULL REFERENCES insider_publications(id) ON DELETE CASCADE,
  token_hash text NOT NULL,
  recipient_hash text NOT NULL DEFAULT '',
  opened_at timestamptz NOT NULL,
  user_agent_hash text NOT NULL DEFAULT ''
);

CREATE INDEX insider_email_open_publication_idx
  ON insider_email_open_events(publication_id, opened_at DESC);
CREATE INDEX insider_email_open_recipient_idx ON insider_email_open_events(recipient_hash);
CREATE INDEX insider_email_open_token_idx
  ON insider_email_open_events(token_hash);

CREATE TABLE insider_publication_metrics (
  publication_id uuid PRIMARY KEY REFERENCES insider_publications(id) ON DELETE CASCADE,
  recipient_count integer NOT NULL DEFAULT 0 CHECK (recipient_count >= 0),
  web_views integer NOT NULL DEFAULT 0 CHECK (web_views >= 0),
  scheduled_count integer NOT NULL DEFAULT 0 CHECK (scheduled_count >= 0),
  sent_count integer NOT NULL DEFAULT 0 CHECK (sent_count >= 0),
  delivered_count integer NOT NULL DEFAULT 0 CHECK (delivered_count >= 0),
  bounced_count integer NOT NULL DEFAULT 0 CHECK (bounced_count >= 0),
  complained_count integer NOT NULL DEFAULT 0 CHECK (complained_count >= 0),
  estimated_unique_opens integer NOT NULL DEFAULT 0 CHECK (estimated_unique_opens >= 0),
  estimated_total_opens integer NOT NULL DEFAULT 0 CHECK (estimated_total_opens >= 0),
  campaign_status text NOT NULL DEFAULT '',
  campaign_last_error text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE insider_open_access_campaigns (
  publication_id uuid PRIMARY KEY REFERENCES insider_publications(id) ON DELETE RESTRICT,
  state text NOT NULL DEFAULT 'funding' CHECK (state IN ('funding', 'unlocked')),
  target_cents bigint NOT NULL CHECK (target_cents > 0 AND target_cents <= 100000000),
  article_price_cents bigint NOT NULL CHECK (article_price_cents > 0 AND article_price_cents <= 100000),
  production_cost_cents bigint NOT NULL DEFAULT 0 CHECK (production_cost_cents >= 0 AND production_cost_cents <= 80000000),
  funded_cents bigint NOT NULL DEFAULT 0 CHECK (funded_cents >= 0),
  contributor_count integer NOT NULL DEFAULT 0 CHECK (contributor_count >= 0),
  anonymous_contributor_count integer NOT NULL DEFAULT 0 CHECK (
    anonymous_contributor_count >= 0 AND anonymous_contributor_count <= contributor_count
  ),
  named_contributors jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(named_contributors) = 'array'),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  unlocked_at timestamptz,
  CHECK (target_cents >= greatest(
    210000::bigint,
    article_price_cents * 1000,
    (production_cost_cents * 125 + 99) / 100
  )),
  CHECK (
    (state = 'funding' AND unlocked_at IS NULL) OR
    (state = 'unlocked' AND unlocked_at IS NOT NULL)
  )
);

CREATE TABLE insider_open_access_contribution_events (
  event_id text PRIMARY KEY CHECK (length(event_id) BETWEEN 1 AND 200),
  publication_id uuid NOT NULL REFERENCES insider_open_access_campaigns(publication_id) ON DELETE RESTRICT,
  event_kind text NOT NULL CHECK (event_kind IN ('settled', 'reversed')),
  source_kind text NOT NULL CHECK (source_kind IN ('annual_membership', 'article_unlock', 'direct_funding')),
  source_reference text NOT NULL CHECK (length(source_reference) BETWEEN 1 AND 200),
  person_id text NOT NULL CHECK (length(person_id) > 0),
  amount_cents bigint NOT NULL CHECK (amount_cents > 0 AND amount_cents <= 100000000),
  reverses_event_id text REFERENCES insider_open_access_contribution_events(event_id) ON DELETE RESTRICT,
  public_credit jsonb CHECK (public_credit IS NULL OR jsonb_typeof(public_credit) = 'object'),
  access_starts_at timestamptz,
  access_ends_at timestamptz,
  occurred_at timestamptz NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (event_kind = 'settled' AND reverses_event_id IS NULL) OR
    (event_kind = 'reversed' AND reverses_event_id IS NOT NULL)
  ),
  CHECK (
    (event_kind = 'settled' AND source_kind = 'annual_membership' AND
      access_starts_at IS NOT NULL AND access_ends_at > access_starts_at) OR
    ((event_kind <> 'settled' OR source_kind <> 'annual_membership') AND
      access_starts_at IS NULL AND access_ends_at IS NULL)
  )
);

CREATE UNIQUE INDEX insider_open_access_settlement_source_idx
  ON insider_open_access_contribution_events(source_reference)
  WHERE event_kind = 'settled';
CREATE INDEX insider_open_access_events_publication_idx
  ON insider_open_access_contribution_events(publication_id, recorded_at);

CREATE FUNCTION insider_reject_open_access_event_mutation() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'open-access contribution events are append-only';
END;
$$ LANGUAGE plpgsql;


CREATE TABLE insider_membership_commerce_events (
  event_id text PRIMARY KEY CHECK (length(event_id) BETWEEN 1 AND 200),
  event_kind text NOT NULL CHECK (event_kind IN ('settled', 'reversed')),
  product_code text NOT NULL CHECK (product_code IN ('insider.membership.annual','insider.membership.monthly')),
  source_reference text NOT NULL CHECK (length(source_reference) BETWEEN 1 AND 200),
  person_id text NOT NULL CHECK (length(person_id) > 0),
  amount_cents bigint NOT NULL CHECK (
    (product_code='insider.membership.annual' AND amount_cents=21000) OR
    (product_code='insider.membership.monthly' AND amount_cents=2100)
  ),
  reverses_event_id text REFERENCES insider_membership_commerce_events(event_id) ON DELETE RESTRICT,
  occurred_at timestamptz NOT NULL,
  access_starts_at timestamptz,
  access_ends_at timestamptz,
  recorded_at timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (event_kind='settled' AND reverses_event_id IS NULL AND access_starts_at IS NOT NULL AND access_ends_at > access_starts_at) OR
    (event_kind='reversed' AND reverses_event_id IS NOT NULL AND access_starts_at IS NULL AND access_ends_at IS NULL)
  )
);

CREATE UNIQUE INDEX insider_membership_settlement_source_idx
  ON insider_membership_commerce_events(source_reference) WHERE event_kind='settled';

CREATE TRIGGER insider_membership_events_immutable
BEFORE UPDATE OR DELETE ON insider_membership_commerce_events
FOR EACH ROW EXECUTE FUNCTION insider_reject_open_access_event_mutation();

CREATE TABLE insider_article_purchase_events (
  event_id text PRIMARY KEY CHECK (length(event_id) BETWEEN 1 AND 200),
  event_kind text NOT NULL CHECK (event_kind IN ('settled','reversed')),
  publication_id uuid NOT NULL REFERENCES insider_publications(id) ON DELETE RESTRICT,
  source_reference text NOT NULL CHECK (length(source_reference) BETWEEN 1 AND 200),
  person_id text NOT NULL CHECK (length(person_id) > 0),
  amount_cents bigint NOT NULL CHECK (amount_cents=210),
  reverses_event_id text REFERENCES insider_article_purchase_events(event_id) ON DELETE RESTRICT,
  occurred_at timestamptz NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT now(),
  CHECK ((event_kind='settled' AND reverses_event_id IS NULL) OR (event_kind='reversed' AND reverses_event_id IS NOT NULL))
);

CREATE UNIQUE INDEX insider_article_purchase_settlement_source_idx
  ON insider_article_purchase_events(source_reference) WHERE event_kind='settled';

CREATE TRIGGER insider_article_purchase_events_immutable
BEFORE UPDATE OR DELETE ON insider_article_purchase_events
FOR EACH ROW EXECUTE FUNCTION insider_reject_open_access_event_mutation();

CREATE TABLE insider_author_earnings_preferences (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  person_id text NOT NULL CHECK (length(person_id) > 0),
  destination text NOT NULL CHECK (destination IN ('author', 'charity')),
  charity_id text NOT NULL DEFAULT '',
  allocation_bps integer NOT NULL DEFAULT 0 CHECK (allocation_bps BETWEEN 0 AND 10000),
  selected_at timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (destination = 'author' AND charity_id = '' AND allocation_bps = 0) OR
    (destination = 'charity' AND charity_id <> '' AND allocation_bps = 10000)
  )
);

CREATE INDEX insider_author_earnings_preferences_person_idx
  ON insider_author_earnings_preferences(person_id, selected_at DESC);

CREATE FUNCTION insider_reject_earnings_preference_mutation() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'author earnings preferences are append-only';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER insider_author_earnings_preferences_immutable
BEFORE UPDATE OR DELETE ON insider_author_earnings_preferences
FOR EACH ROW EXECUTE FUNCTION insider_reject_earnings_preference_mutation();

CREATE TABLE insider_access_grants (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  person_id text NOT NULL CHECK (length(person_id) > 0),
  benefit text NOT NULL CHECK (benefit IN ('membership', 'article')),
  publication_id uuid REFERENCES insider_publications(id) ON DELETE RESTRICT,
  source_kind text NOT NULL CHECK (source_kind IN (
    'commerce', 'manual', 'legacy_import', 'btcpp_benefit', 'promotion'
  )),
  source_reference text NOT NULL CHECK (length(source_reference) > 0),
  policy_key text NOT NULL CHECK (length(policy_key) > 0),
  starts_at timestamptz NOT NULL,
  ends_at timestamptz,
  created_by text NOT NULL DEFAULT '',
  reason text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  revoked_at timestamptz,
  revoked_by text NOT NULL DEFAULT '',
  revocation_reason text NOT NULL DEFAULT '',
  CHECK (
    (benefit = 'membership' AND publication_id IS NULL) OR
    (benefit = 'article' AND publication_id IS NOT NULL)
  ),
  CHECK (ends_at IS NULL OR ends_at > starts_at),
	CHECK (
	  (source_kind = 'commerce' AND policy_key IN ('paid_membership','article_purchase')) OR
	  (source_kind = 'manual' AND policy_key = 'complimentary') OR
	  (source_kind = 'legacy_import' AND policy_key = 'substack_paid_through') OR
	  (source_kind = 'btcpp_benefit' AND policy_key IN ('ticket_bundle','contributor')) OR
	  (source_kind = 'promotion' AND policy_key = 'trial')
	),
	CHECK (source_kind = 'commerce' OR (created_by <> '' AND reason <> '')),
	CHECK (
	  policy_key NOT IN ('trial','substack_paid_through') OR
	  (benefit = 'membership' AND ends_at IS NOT NULL)
	),
	CHECK (policy_key NOT IN ('ticket_bundle','contributor','paid_membership') OR benefit = 'membership'),
	CHECK (policy_key <> 'article_purchase' OR benefit = 'article'),
  CHECK (
    (revoked_at IS NULL AND revoked_by = '' AND revocation_reason = '') OR
    (revoked_at IS NOT NULL AND revocation_reason <> '')
  )
);

CREATE UNIQUE INDEX insider_access_grants_source_idx
  ON insider_access_grants(source_kind,source_reference);
CREATE INDEX insider_access_grants_active_person_idx
  ON insider_access_grants(person_id, starts_at, ends_at) WHERE revoked_at IS NULL;

ALTER TABLE insider_legacy_membership_imports
  ADD CONSTRAINT insider_legacy_membership_access_grant_fk
  FOREIGN KEY(access_grant_id) REFERENCES insider_access_grants(id) ON DELETE RESTRICT;

CREATE FUNCTION insider_guard_access_grant_mutation() RETURNS trigger AS $$
BEGIN
	IF TG_OP = 'UPDATE' AND OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL AND
	  NEW.revoked_by <> '' AND NEW.revocation_reason <> '' AND
	  OLD.id = NEW.id AND OLD.person_id = NEW.person_id AND OLD.benefit = NEW.benefit AND
	  OLD.publication_id IS NOT DISTINCT FROM NEW.publication_id AND OLD.source_kind = NEW.source_kind AND
	  OLD.source_reference = NEW.source_reference AND OLD.policy_key = NEW.policy_key AND
	  OLD.starts_at = NEW.starts_at AND OLD.ends_at IS NOT DISTINCT FROM NEW.ends_at AND
	  OLD.created_by = NEW.created_by AND OLD.reason = NEW.reason AND OLD.created_at = NEW.created_at THEN
		RETURN NEW;
	END IF;
	RAISE EXCEPTION 'access grants are immutable except for a one-way audited revocation';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER insider_access_grants_guard
BEFORE UPDATE OR DELETE ON insider_access_grants
FOR EACH ROW EXECUTE FUNCTION insider_guard_access_grant_mutation();

CREATE TABLE insider_receipts (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  receipt_number text NOT NULL UNIQUE CHECK (length(receipt_number) BETWEEN 5 AND 100),
  source_reference text NOT NULL UNIQUE CHECK (length(source_reference) BETWEEN 1 AND 200),
  order_public_id text NOT NULL UNIQUE CHECK (length(order_public_id) > 0),
  person_id text NOT NULL CHECK (length(person_id) > 0),
  buyer_email citext NOT NULL,
  product_code text NOT NULL CHECK (length(product_code) > 0),
  resource_id text NOT NULL DEFAULT '',
  description text NOT NULL CHECK (length(description) > 0),
  provider text NOT NULL CHECK (provider IN ('stripe','opennode')),
  provider_reference text NOT NULL CHECK (length(provider_reference) > 0),
	merchant_name text NOT NULL CHECK (length(merchant_name) > 0),
  amount_cents bigint NOT NULL CHECK (amount_cents > 0),
	tax_cents bigint NOT NULL CHECK (tax_cents >= 0 AND tax_cents <= amount_cents),
	settled_sats bigint NOT NULL DEFAULT 0 CHECK (settled_sats >= 0),
  currency text NOT NULL CHECK (currency='USD'),
	quoted_at timestamptz NOT NULL,
  paid_at timestamptz NOT NULL,
	access_ends_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX insider_receipts_person_idx ON insider_receipts(person_id,paid_at DESC);


CREATE TABLE insider_receipt_adjustments (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  adjustment_number text NOT NULL UNIQUE CHECK (length(adjustment_number) BETWEEN 8 AND 120),
  source_reference text NOT NULL UNIQUE CHECK (length(source_reference) BETWEEN 1 AND 255),
  receipt_id uuid NOT NULL REFERENCES insider_receipts(id) ON DELETE RESTRICT,
  provider_reference text NOT NULL CHECK (length(provider_reference) BETWEEN 1 AND 255),
  amount_cents bigint NOT NULL CHECK (amount_cents >= 0),
  amount_satoshis bigint NOT NULL DEFAULT 0 CHECK (amount_satoshis BETWEEN 0 AND 2100000000000000),
  CHECK (amount_cents > 0 OR amount_satoshis > 0),
  currency text NOT NULL CHECK (currency='USD'),
  reason text NOT NULL DEFAULT '',
  adjusted_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX insider_receipt_adjustments_receipt_idx
  ON insider_receipt_adjustments(receipt_id,adjusted_at,id);

CREATE TRIGGER insider_receipt_adjustments_immutable
BEFORE UPDATE OR DELETE ON insider_receipt_adjustments
FOR EACH ROW EXECUTE FUNCTION insider_reject_open_access_event_mutation();

CREATE TABLE insider_transactional_email_outbox (
 subscriber_id text NOT NULL DEFAULT '',
 person_id text NOT NULL DEFAULT '',
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  idempotency_key text NOT NULL UNIQUE CHECK (length(idempotency_key) BETWEEN 1 AND 200),
  kind text NOT NULL CHECK (kind IN (
    'insider.subscription_confirmation','insider.editorial_test','insider.receipt','insider.receipt_adjustment'
  )),
  recipient_email citext NOT NULL,
  subject text NOT NULL CHECK (length(subject) <= 200),
  text_body text NOT NULL CHECK (octet_length(text_body) <= 1048576),
  html_body text NOT NULL CHECK (octet_length(html_body) <= 1048576),
  state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','processing','sent','erased')),
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  available_at timestamptz NOT NULL DEFAULT now(),
  lease_until timestamptz,
  leased_by text NOT NULL DEFAULT '',
  last_error text NOT NULL DEFAULT '',
  accepted_at timestamptz,
  erased_at timestamptz,
  CHECK ((erased_at IS NULL AND state<>'erased' AND recipient_email<>'' AND subject<>'' AND text_body<>'' AND html_body<>'') OR
    (erased_at IS NOT NULL AND state='erased' AND recipient_email='' AND subject='' AND text_body='' AND html_body='' AND last_error='')),

  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  CHECK (
    (state = 'processing' AND lease_until IS NOT NULL AND leased_by <> '') OR
    (state <> 'processing' AND lease_until IS NULL AND leased_by = '')
  ),
  CHECK ((state = 'sent' AND accepted_at IS NOT NULL) OR state <> 'sent')
);

CREATE INDEX insider_transactional_email_claim_idx
  ON insider_transactional_email_outbox(available_at,created_at,id)
  WHERE state IN ('pending','processing');

CREATE FUNCTION insider_guard_transactional_email_mutation() RETURNS trigger AS $$
BEGIN
  IF TG_OP='UPDATE' AND OLD.erased_at IS NULL AND NEW.erased_at IS NOT NULL AND NEW.state='erased' AND
    OLD.id=NEW.id AND OLD.idempotency_key=NEW.idempotency_key AND OLD.kind=NEW.kind AND
    OLD.person_id=NEW.person_id AND OLD.subscriber_id=NEW.subscriber_id AND
    OLD.created_at=NEW.created_at AND OLD.attempts=NEW.attempts AND
    OLD.accepted_at IS NOT DISTINCT FROM NEW.accepted_at AND
    NEW.recipient_email='' AND NEW.subject='' AND NEW.text_body='' AND NEW.html_body='' AND NEW.last_error='' AND
    NEW.lease_until IS NULL AND NEW.leased_by='' AND EXISTS(
      SELECT 1 FROM insider_account_deletions d WHERE d.person_id=OLD.person_id OR EXISTS(
        SELECT 1 FROM insider_subscribers s WHERE s.id::text=OLD.subscriber_id AND s.person_id=d.person_id)
    ) THEN RETURN NEW; END IF;
  IF TG_OP = 'UPDATE' AND OLD.erased_at IS NULL AND NEW.erased_at IS NULL AND OLD.state <> 'sent' AND
    OLD.id = NEW.id AND OLD.idempotency_key = NEW.idempotency_key AND OLD.kind = NEW.kind AND
    OLD.subscriber_id = NEW.subscriber_id AND OLD.person_id = NEW.person_id AND OLD.recipient_email = NEW.recipient_email AND OLD.subject = NEW.subject AND
    OLD.text_body = NEW.text_body AND OLD.html_body = NEW.html_body AND
    OLD.created_at = NEW.created_at AND NEW.attempts >= OLD.attempts THEN
    RETURN NEW;
  END IF;
  RAISE EXCEPTION 'transactional email content and sent records are immutable';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER insider_transactional_email_guard
BEFORE UPDATE OR DELETE ON insider_transactional_email_outbox
FOR EACH ROW EXECUTE FUNCTION insider_guard_transactional_email_mutation();

CREATE TABLE insider_subscriber_projection_outbox (
  subscriber_id uuid PRIMARY KEY REFERENCES insider_subscribers(id) ON DELETE CASCADE,
  person_id text NOT NULL CHECK (length(person_id) > 0),
  subscriber_tier text NOT NULL CHECK (subscriber_tier IN ('none','free','paid')),
  newsletter_status text NOT NULL CHECK (newsletter_status IN ('subscribed','not_subscribed')),
  version bigint NOT NULL DEFAULT 1 CHECK (version > 0),
  state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','processing','sent')),
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  available_at timestamptz NOT NULL DEFAULT now(),
  lease_until timestamptz,
  leased_by text NOT NULL DEFAULT '',
  last_error text NOT NULL DEFAULT '',
  as_of timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

COMMENT ON TABLE insider_subscriber_projection_outbox IS
  'Durable minimal private projection to btcpp.dev; never contains stream choices, payment facts, purchases, or grants.';

CREATE INDEX insider_subscriber_projection_claim_idx
  ON insider_subscriber_projection_outbox(available_at,updated_at)
  WHERE state IN ('pending','processing');

-- The shared commerce administrator decides whether a refund changes access.
ALTER TABLE insider_membership_commerce_events ADD COLUMN access_action text NOT NULL DEFAULT '' CHECK(access_action IN ('','retain','revoke'));
ALTER TABLE insider_article_purchase_events ADD COLUMN access_action text NOT NULL DEFAULT '' CHECK(access_action IN ('','retain','revoke'));

-- Durable mailer cancellation markers; acknowledgement is not provider recall.
CREATE TABLE insider_mailer_suppressions (
 job_key text PRIMARY KEY CHECK(length(job_key) BETWEEN 1 AND 512),
 created_at timestamptz NOT NULL DEFAULT now(),
 available_at timestamptz NOT NULL DEFAULT now(),
 acknowledged_at timestamptz,
 attempts integer NOT NULL DEFAULT 0,
 last_error text NOT NULL DEFAULT ''
);
CREATE INDEX insider_mailer_suppressions_pending_idx ON insider_mailer_suppressions(available_at)
 WHERE acknowledged_at IS NULL;

-- Pending until contact erasure, access revocation and remote erasure finish.
CREATE TABLE insider_account_deletions (
 person_id text PRIMARY KEY CHECK(length(person_id) BETWEEN 1 AND 200),
 event_id text NOT NULL UNIQUE,
 requested_at timestamptz NOT NULL DEFAULT now(),
 local_cleaned_at timestamptz,
 cleanup_available_at timestamptz NOT NULL DEFAULT now(),
 cleanup_attempts integer NOT NULL DEFAULT 0 CHECK(cleanup_attempts>=0),
 completed_at timestamptz
);

-- Empty contact fields are reserved for an account-deletion tombstone.
-- Keep its identity immutable so stale writes cannot detach it from deletion.
CREATE INDEX insider_account_deletion_cleanup_idx ON insider_account_deletions(cleanup_available_at,person_id) WHERE local_cleaned_at IS NULL AND completed_at IS NULL;

CREATE FUNCTION insider_guard_subscriber_contact() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='UPDATE' AND EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=OLD.person_id) THEN
  IF NEW.id IS DISTINCT FROM OLD.id OR NEW.person_id IS DISTINCT FROM OLD.person_id THEN
   RAISE EXCEPTION 'deleted subscriber identity is immutable';
  END IF;
 END IF;
 IF EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=NEW.person_id) THEN
  IF NEW.email::text <> '' OR NEW.shared_contact_id <> '' OR NEW.paused_until IS NOT NULL THEN
   RAISE EXCEPTION 'deleted subscriber contact cannot be restored';
  END IF;
 ELSIF NEW.email::text = '' THEN
  RAISE EXCEPTION 'subscriber email is required';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_subscriber_contact_guard BEFORE INSERT OR UPDATE ON insider_subscribers
FOR EACH ROW EXECUTE FUNCTION insider_guard_subscriber_contact();

-- Only deletion may redact a frozen recipient. Its original job identity
-- remains immutable, including after erasure, for replay suppression.
CREATE FUNCTION insider_guard_campaign_recipient() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='UPDATE' THEN
  IF NEW.delivery_id=OLD.delivery_id AND NEW.subscriber_id=OLD.subscriber_id
     AND NEW.email::text='' AND NEW.shared_contact_id=''
     AND EXISTS(SELECT 1 FROM insider_subscribers s JOIN insider_account_deletions d ON d.person_id=s.person_id WHERE s.id=OLD.subscriber_id) THEN
   RETURN NEW;
  END IF;
  RAISE EXCEPTION 'campaign recipients are immutable except for account erasure';
 END IF;
 IF NEW.email::text='' OR EXISTS(SELECT 1 FROM insider_subscribers s JOIN insider_account_deletions d ON d.person_id=s.person_id WHERE s.id=NEW.subscriber_id) THEN
  RAISE EXCEPTION 'deleted or empty campaign recipient';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_campaign_audience_recipients_immutable
BEFORE INSERT OR UPDATE ON insider_campaign_audience_recipients
FOR EACH ROW EXECUTE FUNCTION insider_guard_campaign_recipient();

CREATE FUNCTION insider_redact_deleted_attribution(value jsonb) RETURNS jsonb
LANGUAGE plpgsql AS $$
DECLARE result jsonb;
BEGIN
 IF value IS NULL THEN RETURN NULL; END IF;
 IF jsonb_typeof(value)='array' THEN
  SELECT coalesce(jsonb_agg(insider_redact_deleted_attribution(item) ORDER BY ordinal),'[]'::jsonb)
    INTO result FROM jsonb_array_elements(value) WITH ORDINALITY AS items(item,ordinal);
  RETURN result;
 END IF;
 IF jsonb_typeof(value)='object' AND EXISTS(
  SELECT 1 FROM insider_account_deletions WHERE person_id=coalesce(value->>'PersonID',value->>'person_id')
 ) THEN RETURN value - ARRAY['PublicID','PhotoURL','ProfileURL','public_id','photo_url','profile_url']; END IF;
 RETURN value;
END;
$$;
CREATE FUNCTION insider_redact_publication_attribution() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 NEW.authors=insider_redact_deleted_attribution(NEW.authors);
 NEW.public_access_credit=insider_redact_deleted_attribution(NEW.public_access_credit);
 NEW.public_access_credits=insider_redact_deleted_attribution(NEW.public_access_credits);
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_publication_attribution_guard BEFORE INSERT OR UPDATE ON insider_publications
 FOR EACH ROW EXECUTE FUNCTION insider_redact_publication_attribution();
CREATE FUNCTION insider_redact_campaign_attribution() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 NEW.named_contributors=insider_redact_deleted_attribution(NEW.named_contributors);
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_campaign_attribution_guard BEFORE INSERT OR UPDATE ON insider_open_access_campaigns
 FOR EACH ROW EXECUTE FUNCTION insider_redact_campaign_attribution();

CREATE TABLE insider_mailer_erasures (
 job_key text PRIMARY KEY CHECK(length(job_key) BETWEEN 1 AND 512),
 created_at timestamptz NOT NULL DEFAULT now(),
 available_at timestamptz NOT NULL DEFAULT now(),
 acknowledged_at timestamptz,
 attempts integer NOT NULL DEFAULT 0,
 last_error text NOT NULL DEFAULT ''
);
CREATE INDEX insider_mailer_erasures_pending_idx ON insider_mailer_erasures(available_at)
 WHERE acknowledged_at IS NULL;

CREATE INDEX insider_transactional_email_person_idx ON insider_transactional_email_outbox(person_id) WHERE person_id<>'';

CREATE INDEX insider_transactional_email_subscriber_idx ON insider_transactional_email_outbox(subscriber_id) WHERE subscriber_id<>'';

-- Durable erasure markers survive queue acknowledgement and sanitize stale
-- worker writes as well as the deletion cleanup pass.
CREATE FUNCTION insider_redact_email_payload(delivery_id uuid, value jsonb) RETURNS jsonb
LANGUAGE plpgsql VOLATILE AS $$
DECLARE kept jsonb;
BEGIN
 IF jsonb_typeof(value->'recipients')='array' THEN
  SELECT coalesce(jsonb_agg(item ORDER BY ordinal),'[]'::jsonb) INTO kept
  FROM jsonb_array_elements(value->'recipients') WITH ORDINALITY AS entries(item,ordinal)
  WHERE NOT EXISTS(SELECT 1 FROM insider_mailer_erasures e WHERE e.job_key='insider:campaign:'||delivery_id::text||':'||(item->>'subscriber_id'));
  value=jsonb_set(value,'{recipients}',kept);
 END IF;
 IF jsonb_typeof(value->'jobs')='array' THEN
  SELECT coalesce(jsonb_agg(item ORDER BY ordinal),'[]'::jsonb) INTO kept
  FROM jsonb_array_elements(value->'jobs') WITH ORDINALITY AS entries(item,ordinal)
  WHERE NOT EXISTS(SELECT 1 FROM insider_mailer_erasures e WHERE e.job_key=item->>'job_key');
  value=jsonb_set(value,'{jobs}',kept);
 END IF;
 RETURN value;
END;
$$;
CREATE FUNCTION insider_redact_delivery_payload() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.destination='email' THEN NEW.payload=insider_redact_email_payload(NEW.id,NEW.payload); END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_delivery_payload_erasure BEFORE INSERT OR UPDATE ON insider_deliveries
FOR EACH ROW EXECUTE FUNCTION insider_redact_delivery_payload();

CREATE FUNCTION insider_guard_receipt_erasure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  PERFORM pg_advisory_xact_lock(hashtextextended('insider-account:'||NEW.person_id,0));
  IF EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=NEW.person_id) THEN
   NEW.buyer_email='';
  ELSIF NEW.buyer_email::text='' THEN
   RAISE EXCEPTION 'receipt buyer email is required';
  END IF;
  RETURN NEW;
 END IF;
 IF TG_OP='UPDATE' AND NEW.buyer_email::text='' AND
  (to_jsonb(NEW)-'buyer_email')=(to_jsonb(OLD)-'buyer_email') AND
  EXISTS(SELECT 1 FROM insider_account_deletions WHERE person_id=OLD.person_id) THEN
  RETURN NEW;
 END IF;
 RAISE EXCEPTION 'receipt payment facts are immutable';
END;
$$;
CREATE TRIGGER insider_receipts_immutable BEFORE INSERT OR UPDATE OR DELETE ON insider_receipts
FOR EACH ROW EXECUTE FUNCTION insider_guard_receipt_erasure();

CREATE FUNCTION insider_guard_contribution_attribution() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='INSERT' THEN
  NEW.public_credit=insider_redact_deleted_attribution(NEW.public_credit);
  RETURN NEW;
 END IF;
 IF TG_OP='UPDATE' AND (to_jsonb(NEW)-'public_credit')=(to_jsonb(OLD)-'public_credit') AND
  NEW.public_credit IS NOT DISTINCT FROM insider_redact_deleted_attribution(OLD.public_credit) THEN
  RETURN NEW;
 END IF;
 RAISE EXCEPTION 'contribution facts are immutable except for deleted profile attribution';
END;
$$;
CREATE TRIGGER insider_open_access_events_immutable BEFORE INSERT OR UPDATE OR DELETE ON insider_open_access_contribution_events
FOR EACH ROW EXECUTE FUNCTION insider_guard_contribution_attribution();

-- Verified service timing is independent of individual purchased periods.
CREATE TABLE insider_service_closure (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 as_of timestamptz NOT NULL,
 closes_at timestamptz CHECK(closes_at=date_trunc('second',closes_at))
);
CREATE FUNCTION insider_preserve_service_closure() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP='DELETE' THEN RAISE EXCEPTION 'verified closure timing cannot be deleted'; END IF;
 IF NEW.as_of<OLD.as_of OR (OLD.closes_at IS NOT NULL AND NEW.closes_at IS DISTINCT FROM OLD.closes_at) THEN
  RAISE EXCEPTION 'verified closure timing cannot be reversed';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_service_closure_preserved BEFORE UPDATE OR DELETE ON insider_service_closure
FOR EACH ROW EXECUTE FUNCTION insider_preserve_service_closure();

-- Central email directory projections and durable preference/account queues.
CREATE TABLE insider_directory_links(subscriber_id uuid PRIMARY KEY REFERENCES insider_subscribers(id) ON DELETE CASCADE,contact_id text NOT NULL,checked_at timestamptz NOT NULL);
CREATE TABLE insider_directory_versions(subscriber_id uuid REFERENCES insider_subscribers(id) ON DELETE CASCADE,stream text NOT NULL,version bigint NOT NULL,PRIMARY KEY(subscriber_id,stream));
CREATE TABLE insider_directory_changes(subscriber_id uuid REFERENCES insider_subscribers(id) ON DELETE CASCADE,stream text NOT NULL,request_key text NOT NULL DEFAULT gen_random_uuid()::text,PRIMARY KEY(subscriber_id,stream));
CREATE FUNCTION insider_queue_directory_preference() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF current_setting('insider.directory_apply',true)='yes' THEN RETURN NEW; END IF;
 IF TG_OP='UPDATE' AND (NEW.status,NEW.delivery_mode) IS NOT DISTINCT FROM (OLD.status,OLD.delivery_mode) THEN RETURN NEW; END IF;
 IF NEW.status='never_selected' THEN RETURN NEW; END IF;
 INSERT INTO insider_directory_changes(subscriber_id,stream) VALUES(NEW.subscriber_id,NEW.stream)
 ON CONFLICT(subscriber_id,stream) DO UPDATE SET request_key=gen_random_uuid()::text;
 RETURN NEW;
END $$;
CREATE TRIGGER insider_directory_preference AFTER INSERT OR UPDATE ON insider_subscription_preferences FOR EACH ROW EXECUTE FUNCTION insider_queue_directory_preference();
CREATE FUNCTION insider_queue_directory_pause() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF current_setting('insider.directory_apply',true)='yes' OR NEW.paused_until IS NOT DISTINCT FROM OLD.paused_until THEN RETURN NEW; END IF;
 INSERT INTO insider_directory_changes(subscriber_id,stream) SELECT subscriber_id,stream FROM insider_subscription_preferences WHERE subscriber_id=NEW.id AND status<>'never_selected'
 ON CONFLICT(subscriber_id,stream) DO UPDATE SET request_key=gen_random_uuid()::text;
 RETURN NEW;
END $$;
CREATE TRIGGER insider_directory_pause AFTER UPDATE OF paused_until ON insider_subscribers FOR EACH ROW EXECUTE FUNCTION insider_queue_directory_pause();
CREATE TABLE insider_directory_accounts(subscriber_id uuid PRIMARY KEY REFERENCES insider_subscribers(id) ON DELETE CASCADE,proof_id text NOT NULL);
CREATE FUNCTION insider_queue_verified_account() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.purpose='confirmation' AND OLD.consumed_at IS NULL AND NEW.consumed_at IS NOT NULL THEN
 INSERT INTO insider_directory_accounts VALUES(NEW.subscriber_id,encode(NEW.token_hash,'hex')) ON CONFLICT DO NOTHING;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER insider_verified_account AFTER UPDATE OF consumed_at ON insider_subscriber_tokens FOR EACH ROW EXECUTE FUNCTION insider_queue_verified_account();
