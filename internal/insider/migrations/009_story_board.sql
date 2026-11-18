CREATE TABLE insider_stories (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  title text NOT NULL,
  brief text NOT NULL DEFAULT '',
  notes text NOT NULL DEFAULT '',
  assignee text NOT NULL DEFAULT '',
  assignee_id text NOT NULL DEFAULT '',
  due_date text NOT NULL DEFAULT '',
  stage text NOT NULL DEFAULT 'idea' CHECK (stage IN ('idea','assigned')),
  archived boolean NOT NULL DEFAULT false,
  publication_id uuid UNIQUE REFERENCES insider_publications(id) ON DELETE CASCADE,
  version bigint NOT NULL DEFAULT 1,
  created_by text NOT NULL DEFAULT '',
  updated_by text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX insider_stories_created ON insider_stories(created_at DESC, id DESC);

-- Every real post starts on the board, including posts created through the API.
-- The linked post remains the sole authority for draft/review/publication state.
CREATE FUNCTION insider_add_story_card() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.kind <> 'digest' THEN
    INSERT INTO insider_stories(title,brief,assignee,assignee_id,publication_id,created_by,updated_by,created_at,updated_at)
    VALUES(NEW.title,NEW.dek,coalesce(NEW.authors->0->>'Name',''),coalesce(NEW.authors->0->>'PersonID',''),NEW.id,
      coalesce(NEW.authors->0->>'PersonID',''),coalesce(NEW.authors->0->>'PersonID',''),NEW.created_at,NEW.updated_at);
  END IF;
  RETURN NEW;
END; $$;
CREATE TRIGGER insider_add_story_card AFTER INSERT ON insider_publications FOR EACH ROW EXECUTE FUNCTION insider_add_story_card();

INSERT INTO insider_stories(title,brief,assignee,assignee_id,publication_id,created_by,updated_by,created_at,updated_at)
SELECT title,dek,coalesce(authors->0->>'Name',''),coalesce(authors->0->>'PersonID',''),id,
  coalesce(authors->0->>'PersonID',''),coalesce(authors->0->>'PersonID',''),created_at,updated_at
FROM insider_publications WHERE kind <> 'digest';
