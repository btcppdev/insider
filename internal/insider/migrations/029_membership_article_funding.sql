ALTER TABLE insider_open_access_contribution_events
  ADD COLUMN access_action text NOT NULL DEFAULT '',
  DROP CONSTRAINT insider_open_access_contribution_events_source_kind_check,
  DROP CONSTRAINT insider_open_access_contribution_events_amount_cents_check,
  DROP CONSTRAINT insider_open_access_contribution_events_check1;

ALTER TABLE insider_open_access_contribution_events
  ADD CONSTRAINT insider_open_access_contribution_events_source_kind_check
    CHECK (source_kind IN ('annual_membership','monthly_membership','article_unlock','direct_funding','lightning_tip')),
  ADD CONSTRAINT insider_open_access_contribution_events_amount_cents_check
    CHECK (amount_cents BETWEEN 0 AND 100000000 AND
      (amount_cents>0 OR source_kind='lightning_tip' OR
       (event_kind='reversed' AND source_kind IN ('annual_membership','monthly_membership') AND access_action IN ('retain','revoke')))),
  ADD CONSTRAINT insider_open_access_contribution_events_access_action_check
    CHECK (access_action='' OR (event_kind='reversed' AND source_kind IN ('annual_membership','monthly_membership') AND access_action IN ('retain','revoke'))),
  ADD CONSTRAINT insider_open_access_contribution_events_check1 CHECK (
    (event_kind='settled' AND source_kind IN ('annual_membership','monthly_membership') AND
      access_starts_at IS NOT NULL AND access_ends_at > access_starts_at) OR
    ((event_kind<>'settled' OR source_kind NOT IN ('annual_membership','monthly_membership')) AND
      access_starts_at IS NULL AND access_ends_at IS NULL)
  );
