ALTER TABLE insider_publications ADD COLUMN x_format text NOT NULL DEFAULT '' CHECK (x_format IN ('','post','article'));
ALTER TABLE insider_x_posts
 ADD COLUMN format text NOT NULL DEFAULT 'post' CHECK (format IN ('post','article')),
 ADD COLUMN payload jsonb NOT NULL DEFAULT '{}'::jsonb,
 ADD COLUMN article_id text NOT NULL DEFAULT '';
ALTER TABLE insider_x_posts DROP CONSTRAINT insider_x_posts_state_check;
ALTER TABLE insider_x_posts ADD CONSTRAINT insider_x_posts_state_check
 CHECK (state IN ('sending','retry','accepted','drafting','drafted','publishing'));
