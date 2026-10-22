# Shared email directory

New production signups stay on Insider and create or link a bitcoin++ account after
mailbox confirmation. No password or profile form is required. The confirmation
transaction queues account provisioning durably; bitcoin++ supplies the existing
default avatar. Imports do not silently provision accounts from unverified addresses.

Set `EMAIL_DIRECTORY_TOKEN` in the root `.env` to the separate 32+ character secret
configured as `EMAIL_DIRECTORY_INSIDER_TOKEN` on bitcoin++. `BTCPP_BASE_URL` selects
the central origin. Production startup requires this configuration. Apply bitcoin++
migrations 129 and 130 and deploy its directory API before deploying Insider. Directory tables and triggers are included in Insider's
initial schema; there is no separate pre-launch upgrade migration.

The worker maintains `shared_contact_id` and local stream projections. Preference
changes and confirmed signup proofs have durable queues. Idempotency and expected
versions prevent delayed opt-ins from overriding newer central choices. The worker
imports only missing central memberships; existing opt-outs win. Central changes
are projected back without generating another outgoing update. Delivery is held
while synchronization is pending or the directory cannot be reached, and each
recipient's central consent is checked immediately before mailer submission.

Existing Insider preference and one-click unsubscribe links remain valid. The
preference page also links to bitcoin++'s `/email-preferences` for cross-service
management by an emailed short-lived link, without a login. Preferences, billing,
and Telegram remain separate. New subscribers are accounts; legacy contact-only
records can still manage mail without first registering.

Account-deletion processing clears local directory links and pending account
provisioning work. bitcoin++ erases central address identity on account deletion.
The existing mailer suppression/cancellation workers continue to cancel queued mail;
a message already being delivered cannot be recalled.

Local PostgreSQL tests cover verified signup, linking, synchronization, outage retry,
unsubscribe and account deletion. Real email delivery, production credentials and
production deployment still require a launch rehearsal.

Pre-launch schema changes are folded into the initial schema. Fresh databases
include the directory queues and triggers directly. Old development databases
are not automatically upgraded; use a fresh database for a clean rehearsal.
