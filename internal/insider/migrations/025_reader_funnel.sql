CREATE TABLE insider_funnel_events (
 journey_id uuid NOT NULL,
 article_id text NOT NULL DEFAULT '',
 stage text NOT NULL CHECK(stage IN ('paywall_view','offer_selected','checkout_view','signin_started','signin_completed','checkout_started','article_opened')),
 offer text NOT NULL DEFAULT '' CHECK(offer IN ('','article','monthly','annual')),
 provider text NOT NULL DEFAULT '' CHECK(provider IN ('','stripe','opennode')),
 audience text NOT NULL CHECK(audience IN ('anonymous','signed_in')),
 device text NOT NULL CHECK(device IN ('mobile','desktop')),
 created_at timestamptz NOT NULL,
 PRIMARY KEY(journey_id,article_id,stage,offer,provider)
);
CREATE INDEX insider_funnel_events_created ON insider_funnel_events(created_at);

CREATE TABLE insider_funnel_checkouts (
 key text PRIMARY KEY,
 person_id text NOT NULL,
 journey_id uuid NOT NULL,
 article_id text NOT NULL DEFAULT '',
 offer text NOT NULL CHECK(offer IN ('article','monthly','annual')),
 provider text NOT NULL CHECK(provider IN ('stripe','opennode')),
 audience text NOT NULL CHECK(audience IN ('anonymous','signed_in')),
 device text NOT NULL CHECK(device IN ('mobile','desktop')),
 order_id text NOT NULL DEFAULT '',
 checkout_id text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX insider_funnel_checkouts_order ON insider_funnel_checkouts(order_id) WHERE order_id<>'';
CREATE UNIQUE INDEX insider_funnel_checkouts_recurring ON insider_funnel_checkouts(checkout_id) WHERE checkout_id<>'';
CREATE INDEX insider_funnel_checkouts_created ON insider_funnel_checkouts(created_at);

-- Retain minimal, verified settlement correlation for 30 days. A webhook may
-- arrive before its checkout response, or after the reader closes the tab.
CREATE TABLE insider_funnel_payments (
 event_id text PRIMARY KEY,
 person_id text NOT NULL,
 offer text NOT NULL CHECK(offer IN ('article','monthly','annual')),
 provider text NOT NULL CHECK(provider IN ('stripe','opennode')),
 order_id text NOT NULL DEFAULT '',
 checkout_id text NOT NULL DEFAULT '',
 paid_at timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX insider_funnel_payments_created ON insider_funnel_payments(created_at);
CREATE INDEX insider_funnel_payments_order ON insider_funnel_payments(order_id);
CREATE INDEX insider_funnel_payments_checkout ON insider_funnel_payments(checkout_id);

CREATE FUNCTION insider_erase_funnel() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 DELETE FROM insider_funnel_events WHERE journey_id IN (SELECT journey_id FROM insider_funnel_checkouts WHERE person_id=NEW.person_id);
 DELETE FROM insider_funnel_checkouts WHERE person_id=NEW.person_id;
 DELETE FROM insider_funnel_payments WHERE person_id=NEW.person_id;
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_erase_funnel AFTER INSERT ON insider_account_deletions
FOR EACH ROW EXECUTE FUNCTION insider_erase_funnel();
