ALTER TABLE insider_deliveries ADD COLUMN report_after timestamptz NOT NULL DEFAULT now();
CREATE INDEX insider_deliveries_report_due ON insider_deliveries(report_after) WHERE destination='email' AND status IN('accepted','published','canceled');
CREATE TABLE insider_mailer_results (
 job_key text PRIMARY KEY,
 result jsonb NOT NULL CHECK(jsonb_typeof(result)='object')
);
