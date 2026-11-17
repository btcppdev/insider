ALTER TABLE insider_transactional_email_outbox DROP CONSTRAINT insider_transactional_email_outbox_kind_check;
ALTER TABLE insider_transactional_email_outbox ADD CONSTRAINT insider_transactional_email_outbox_kind_check CHECK (kind IN (
 'insider.subscription_confirmation','insider.editorial_test','insider.receipt','insider.receipt_adjustment','insider.subscription_cancellation'
));

CREATE TABLE insider_billing_lifecycle (
 checkout_id uuid NOT NULL,
 revision bigint NOT NULL CHECK(revision>0),
 event_id text NOT NULL UNIQUE,
 payload jsonb NOT NULL CHECK(jsonb_typeof(payload)='object'),
 received_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(checkout_id,revision)
);

CREATE FUNCTION insider_erase_billing_lifecycle_contact() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 UPDATE insider_billing_lifecycle SET payload=jsonb_set(payload,'{buyer_email}','""'::jsonb)
 WHERE payload->>'person_id'=NEW.person_id;
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_erase_billing_lifecycle_contact
AFTER INSERT ON insider_account_deletions FOR EACH ROW EXECUTE FUNCTION insider_erase_billing_lifecycle_contact();
