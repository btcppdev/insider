ALTER TABLE insider_transactional_email_outbox DROP CONSTRAINT insider_transactional_email_outbox_kind_check;
ALTER TABLE insider_transactional_email_outbox ADD CONSTRAINT insider_transactional_email_outbox_kind_check CHECK (kind IN (
 'insider.subscription_confirmation','insider.editorial_test','insider.receipt','insider.receipt_adjustment','insider.subscription_cancellation','insider.subscription_renewal_reminder'
));

ALTER TABLE insider_transactional_email_outbox DROP CONSTRAINT insider_transactional_email_outbox_state_check;
ALTER TABLE insider_transactional_email_outbox ADD CONSTRAINT insider_transactional_email_outbox_state_check CHECK (state IN (
 'pending','processing','sent','erased','cancelled'
));
