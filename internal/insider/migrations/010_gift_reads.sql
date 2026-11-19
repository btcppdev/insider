CREATE TABLE insider_gift_links (
  id uuid PRIMARY KEY,
  publication_id uuid NOT NULL REFERENCES insider_publications(id) ON DELETE RESTRICT,
  person_id text NOT NULL,
  created_at timestamptz NOT NULL,
  UNIQUE(publication_id, person_id)
);

CREATE TABLE insider_gift_purchase_events (
  event_id text PRIMARY KEY,
  link_id uuid NOT NULL REFERENCES insider_gift_links(id) ON DELETE RESTRICT,
  publication_id uuid NOT NULL REFERENCES insider_publications(id) ON DELETE RESTRICT,
  person_id text NOT NULL,
  source_reference text NOT NULL,
  contribution_publication_id uuid CHECK(contribution_publication_id=publication_id),
  event_kind text NOT NULL CHECK(event_kind IN ('settled','reversed')),
  quantity integer NOT NULL CHECK(quantity BETWEEN 1 AND 1000),
  include_buyer boolean NOT NULL,
  amount_cents bigint NOT NULL CHECK(amount_cents = 210 * (quantity + CASE WHEN include_buyer THEN 1 ELSE 0 END)),
  reverses_event_id text REFERENCES insider_gift_purchase_events(event_id) ON DELETE RESTRICT,
  access_action text NOT NULL CHECK(access_action IN ('','retain','revoke')),
  occurred_at timestamptz NOT NULL,
  CHECK((event_kind='settled' AND reverses_event_id IS NULL AND access_action='') OR
        (event_kind='reversed' AND reverses_event_id IS NOT NULL AND access_action IN ('retain','revoke')))
);
CREATE UNIQUE INDEX insider_gift_purchase_source_idx ON insider_gift_purchase_events(source_reference) WHERE event_kind='settled';
CREATE INDEX insider_gift_purchase_link_idx ON insider_gift_purchase_events(link_id);
CREATE INDEX insider_gift_purchase_reversal_idx ON insider_gift_purchase_events(reverses_event_id) WHERE event_kind='reversed';

CREATE TABLE insider_gift_claims (
  grant_id uuid PRIMARY KEY REFERENCES insider_access_grants(id) ON DELETE RESTRICT,
  link_id uuid NOT NULL REFERENCES insider_gift_links(id) ON DELETE RESTRICT,
  person_id text NOT NULL,
  settlement_id text NOT NULL REFERENCES insider_gift_purchase_events(event_id) ON DELETE RESTRICT,
  claimed_at timestamptz NOT NULL,
  UNIQUE(settlement_id, person_id)
);
CREATE INDEX insider_gift_claim_link_idx ON insider_gift_claims(link_id);

CREATE FUNCTION insider_gift_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'Gift purchase and claim evidence is immutable'; END;
$$;
CREATE TRIGGER insider_gift_events_immutable BEFORE UPDATE OR DELETE ON insider_gift_purchase_events
FOR EACH ROW EXECUTE FUNCTION insider_gift_immutable();
CREATE TRIGGER insider_gift_claims_immutable BEFORE UPDATE OR DELETE ON insider_gift_claims
FOR EACH ROW EXECUTE FUNCTION insider_gift_immutable();
