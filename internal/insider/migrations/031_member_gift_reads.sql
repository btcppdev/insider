-- Gifted access is a membership benefit, not a payment or funding contribution.
ALTER TABLE insider_access_grants DROP CONSTRAINT insider_access_grants_check2;
ALTER TABLE insider_access_grants ADD CONSTRAINT insider_access_grants_check2 CHECK (
  (source_kind='commerce' AND policy_key IN ('paid_membership','article_purchase')) OR
  (source_kind='manual' AND policy_key='complimentary') OR
  (source_kind='legacy_import' AND policy_key='substack_paid_through') OR
  (source_kind='btcpp_benefit' AND policy_key IN ('ticket_bundle','contributor','member_gift')) OR
  (source_kind='promotion' AND policy_key='trial')
);
ALTER TABLE insider_access_grants ADD CONSTRAINT insider_member_gift_article_check
  CHECK (policy_key <> 'member_gift' OR benefit='article');

CREATE TABLE insider_member_gift_claims (
  grant_id uuid PRIMARY KEY REFERENCES insider_access_grants(id) ON DELETE RESTRICT,
  link_id uuid NOT NULL REFERENCES insider_gift_links(id) ON DELETE RESTRICT,
  owner_id text NOT NULL,
  person_id text NOT NULL,
  period_start timestamptz NOT NULL,
  slot integer NOT NULL CHECK (slot BETWEEN 1 AND 21),
  claimed_at timestamptz NOT NULL,
  CHECK (owner_id <> person_id),
  CHECK (period_start = date_trunc('month', claimed_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'),
  UNIQUE(owner_id, period_start, slot)
);
CREATE INDEX insider_member_gift_link_idx ON insider_member_gift_claims(link_id);
CREATE TRIGGER insider_member_gift_claims_immutable BEFORE UPDATE OR DELETE ON insider_member_gift_claims
FOR EACH ROW EXECUTE FUNCTION insider_gift_immutable();
