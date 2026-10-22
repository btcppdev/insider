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
