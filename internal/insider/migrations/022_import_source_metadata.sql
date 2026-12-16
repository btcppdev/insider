ALTER TABLE insider_import_records ADD COLUMN source_metadata jsonb NOT NULL DEFAULT '{}'::jsonb;
COMMENT ON COLUMN insider_import_records.source_metadata IS
  'Source consent dates, plan review, and newsletter mapping evidence; no email addresses or article bodies.';
