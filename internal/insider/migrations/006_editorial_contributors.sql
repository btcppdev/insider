ALTER TABLE insider_publications
  ADD COLUMN contributors jsonb NOT NULL DEFAULT '[]'::jsonb,
  ADD COLUMN pending_revision jsonb,
  ADD COLUMN revision_author text NOT NULL DEFAULT '';

-- Deleted accounts cannot be restored by an old assignment or revision form.
CREATE OR REPLACE FUNCTION insider_redact_publication_attribution() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 NEW.authors=insider_redact_deleted_attribution(NEW.authors);
 NEW.public_access_credit=insider_redact_deleted_attribution(NEW.public_access_credit);
 NEW.public_access_credits=insider_redact_deleted_attribution(NEW.public_access_credits);
 SELECT coalesce(jsonb_agg(item ORDER BY ordinal),'[]'::jsonb) INTO NEW.contributors
 FROM jsonb_array_elements(NEW.contributors) WITH ORDINALITY AS assigned(item,ordinal)
 WHERE NOT EXISTS (SELECT 1 FROM insider_account_deletions WHERE person_id=item->>'PersonID');
 IF NEW.pending_revision IS NOT NULL THEN
  NEW.pending_revision=jsonb_set(NEW.pending_revision,'{Authors}',insider_redact_deleted_attribution(coalesce(NEW.pending_revision->'Authors','[]'::jsonb)));
  NEW.pending_revision=jsonb_set(NEW.pending_revision,'{PublicAccessCredit}',insider_redact_deleted_attribution(coalesce(NEW.pending_revision->'PublicAccessCredit','null'::jsonb)));
  NEW.pending_revision=jsonb_set(NEW.pending_revision,'{PublicAccessCredits}',insider_redact_deleted_attribution(coalesce(NEW.pending_revision->'PublicAccessCredits','[]'::jsonb)));
 END IF;
 RETURN NEW;
END;
$$;
