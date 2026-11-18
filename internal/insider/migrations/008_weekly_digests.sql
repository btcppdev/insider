ALTER TABLE insider_publications DROP CONSTRAINT insider_publications_kind_check;
ALTER TABLE insider_publications ADD COLUMN digest_links jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(digest_links)='object');
ALTER TABLE insider_publications ADD CONSTRAINT insider_publications_kind_check
  CHECK (kind IN ('article', 'post', 'podcast', 'video', 'digest'));
ALTER TABLE insider_publications ADD CONSTRAINT insider_publications_digest_check CHECK (
  kind <> 'digest' OR (status='published' AND access='public' AND destinations=ARRAY['email']::text[] AND cardinality(email_streams)=1)
);

CREATE TABLE insider_weekly_digest_schedules (
  stream text PRIMARY KEY CHECK (stream IN ('insider.deep-dives','insider.interviews','insider.podcasts')),
  enabled boolean NOT NULL DEFAULT false,
  weekday integer NOT NULL CHECK (weekday BETWEEN 0 AND 6),
  hour integer NOT NULL CHECK (hour BETWEEN 0 AND 23),
  minute integer NOT NULL CHECK (minute BETWEEN 0 AND 59),
  timezone text NOT NULL,
  next_send_at timestamptz NOT NULL,
  last_cutoff timestamptz NOT NULL,
  version bigint NOT NULL CHECK (version > 0),
  updated_by text NOT NULL,
  updated_at timestamptz NOT NULL
);
