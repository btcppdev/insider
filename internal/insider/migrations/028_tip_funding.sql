ALTER TABLE insider_open_access_contribution_events
  DROP CONSTRAINT insider_open_access_contribution_events_source_kind_check,
  DROP CONSTRAINT insider_open_access_contribution_events_person_id_check,
  DROP CONSTRAINT insider_open_access_contribution_events_amount_cents_check;
ALTER TABLE insider_open_access_contribution_events
  ADD CONSTRAINT insider_open_access_contribution_events_source_kind_check
    CHECK (source_kind IN ('annual_membership','article_unlock','direct_funding','lightning_tip')),
  ADD CONSTRAINT insider_open_access_contribution_events_person_id_check
    CHECK (length(person_id)>0 OR source_kind='lightning_tip'),
  ADD CONSTRAINT insider_open_access_contribution_events_amount_cents_check
    CHECK (amount_cents<=100000000 AND (amount_cents>0 OR (source_kind='lightning_tip' AND amount_cents=0)));
