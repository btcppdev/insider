CREATE TABLE insider_sessions (
 token_hash bytea PRIMARY KEY CHECK(octet_length(token_hash)=32),
 person_id text NOT NULL DEFAULT '',
 subscriber_id text NOT NULL DEFAULT '',
 profile jsonb NOT NULL,
 csrf text NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE INDEX insider_sessions_expiry ON insider_sessions(expires_at);
CREATE INDEX insider_sessions_person ON insider_sessions(person_id);
CREATE INDEX insider_sessions_subscriber ON insider_sessions(subscriber_id);
CREATE TABLE insider_oauth_attempts (
 token_hash bytea PRIMARY KEY CHECK(octet_length(token_hash)=32),
 payload jsonb NOT NULL,
 expires_at timestamptz NOT NULL
);
CREATE INDEX insider_oauth_attempts_expiry ON insider_oauth_attempts(expires_at);

CREATE FUNCTION insider_guard_session() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE linked_person text;
BEGIN
 -- Account deletion locks the account before subscriber rows. Use the same order.
 linked_person := NULLIF(NEW.person_id,'');
 IF linked_person IS NULL AND NEW.subscriber_id<>'' THEN
  SELECT person_id INTO linked_person FROM insider_subscribers WHERE id::text=NEW.subscriber_id;
 END IF;
 IF linked_person IS NOT NULL THEN
  PERFORM pg_advisory_xact_lock(hashtextextended('insider-account:'||linked_person,0));
 END IF;
 IF NEW.subscriber_id<>'' THEN
  PERFORM 1 FROM insider_subscribers WHERE id::text=NEW.subscriber_id FOR SHARE;
 END IF;
 IF EXISTS(SELECT 1 FROM insider_account_deletions d WHERE d.person_id=NEW.person_id
   OR d.person_id IN(SELECT person_id FROM insider_subscribers WHERE id::text=NEW.subscriber_id)) THEN
  RAISE EXCEPTION 'account is deleted';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_guard_session BEFORE INSERT OR UPDATE ON insider_sessions FOR EACH ROW EXECUTE FUNCTION insider_guard_session();

CREATE FUNCTION insider_delete_account_sessions() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 DELETE FROM insider_sessions WHERE person_id=NEW.person_id OR subscriber_id IN(SELECT id::text FROM insider_subscribers WHERE person_id=NEW.person_id);
 RETURN NEW;
END;
$$;
CREATE TRIGGER insider_delete_account_sessions AFTER INSERT ON insider_account_deletions FOR EACH ROW EXECUTE FUNCTION insider_delete_account_sessions();
