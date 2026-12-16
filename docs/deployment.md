# Deploying the Insider beta to DigitalOcean

The beta copies the proven `accts` deployment shape and does not use Docker:

```text
OpenTofu ──► Droplet + protected volume + firewall + beta.btcpp.dev A record
                  │
                  ▼
       nixos-anywhere installs pinned NixOS
                  │
                  ▼
      nginx/ACME ──► Insider ──► local PostgreSQL 18
                         │
                         └─────► DigitalOcean Spaces media
```

The disposable `/dev/vda` boot disk is the only disk `disko` formats. The
separately attached `btcpp-insider-beta-data` volume is mounted at
`/var/lib/postgresql`, is outside the disko layout, and has a Terraform
`prevent_destroy` guard. Insider and PostgreSQL listen only on loopback/Unix
sockets. The DigitalOcean and NixOS firewalls expose only SSH, HTTP, and HTTPS.

## Prerequisites

1. Put this source in a Git repository and commit or stage every release file.
   A flake backed by Git omits untracked files, so deployment intentionally
   refuses an untracked tree.
2. Copy `terraform/terraform.tfvars.example` to
   `terraform/terraform.tfvars`. Review the region and size, set the correct SSH
   key, and restrict `ssh_source_addresses` to trusted CIDRs if practical.
3. Copy `.env.beta.example` to `.env` and fill in its values. Generate the
   session secret with `nix develop -c make key`.
   Set `EMAIL_DIRECTORY_TOKEN` to the 32+ character value configured as
   `EMAIL_DIRECTORY_INSIDER_TOKEN` on btcpp.dev. It is required for production
   startup and is included in the application secret allowlist.
4. Register a confidential bitcoin++ OAuth client with the exact callback
   `https://beta.btcpp.dev/auth/callback` and allow `identity:self:read`,
   `profile:self:read`, and `offline_access`. Add the last scope to existing
   clients before deploying remembered sign-in (migration 021). Existing sessions
   retain their original expiry; the next sign-in establishes the 30-day session.
5. Configure the dedicated media Space as described below. Terraform manages
   its CORS, CDN, HTTPS certificate, and `media.insider.btcpp.dev` DNS record.
   The app uses a separate bucket-scoped upload key.
6. Create a **separate private Space** for database backups. Disable its CDN and
   do not configure a public bucket policy or browser CORS. Give a dedicated key
   read, write, list, and delete access only to that Space, set
   `INSIDER_BACKUP_REPOSITORY` to its S3-compatible HTTPS restic path, and
   generate `INSIDER_BACKUP_PASSWORD` with `nix develop -c make backup-key`.
   Keep that password in a second secure location: losing both the host and the
   password makes the encrypted backups unrecoverable.
7. For Nostr delivery, create a dedicated Insider NIP-46 client key with
   `nix develop -c make nostr-client-key`, provision an organization connection
   in `bunker.btcpp.dev` without a reusable connection secret, and record the
   intended organization's hex pubkey. Configure `NOSTR_BUNKER_URI`,
   `NOSTR_CLIENT_SECRET`, `NOSTR_PUBLISHER_PUBKEY`, and `NOSTR_RELAYS` together.
   Never copy the organization `nsec` to the Insider host.

`INSIDER_DIGITALOCEAN_TOKEN` is used only by local OpenTofu. The environment
installer uses an explicit allowlist, so it is never copied to the server.
Application credentials are written to
`/var/lib/btcpp-insider-secrets/environment` as root-owned mode `0400`.
Backup credentials are kept out of the application process and written to the
separate root-owned `/var/lib/btcpp-insider-secrets/backup-environment` file.
If the workstation's saved DigitalOcean login has expired, create a fresh
limited-scope token in DigitalOcean, place it in `.env.beta`, and validate it
without leaving the Nix shell:

```sh
set -a; source .env.beta; set +a
DIGITALOCEAN_ACCESS_TOKEN="$INSIDER_DIGITALOCEAN_TOKEN" nix develop -c doctl account get
```

## Media domain and storage

Terraform manages a protected, dedicated `btcpp-insider` Space in `nyc3`,
a DigitalOcean CDN endpoint, a managed Let's Encrypt certificate, and the CNAME
for `media.insider.btcpp.dev`. DigitalOcean must host the `btcpp.dev` DNS zone
for managed certificate issuance. The CDN serves media directly; nginx on the
Insider host does not proxy these files. The same media hostname serves beta and
production.

Set `media_bucket_name` and `media_region` in `terraform/terraform.tfvars` if
using another bucket name or region. For an existing Space, set these to its
exact values and import it **before** planning:

```sh
nix develop -c make media-import MEDIA_IMPORT_ID=nyc3,btcpp-insider
```

If its CDN, certificate, or DNS record already exists too, import those resources
before applying rather than attempting to create duplicates. The bucket is
protected from destruction; its listing stays private and individual uploaded
objects receive public-read ACLs. CORS permits PUT/GET/HEAD from the beta and
production site origins with the headers used by Insider's signed uploads.

Two different credential pairs are needed in the local `.env`:

- `INSIDER_SPACES_ACCESS_KEY_ID` / `INSIDER_SPACES_SECRET_ACCESS_KEY`: a Spaces
  administration key able to create/read the bucket and manage its ACL and CORS.
  OpenTofu uses this pair locally; the installer never copies it to the host.
  A bucket-scoped upload-only key is insufficient for bucket creation.
- `SPACES_KEY` / `SPACES_SECRET`: the application's key, scoped to the dedicated
  media bucket. For a new bucket, create this scoped key after `infra-apply`.

`INSIDER_DIGITALOCEAN_TOKEN` also needs access to manage CDN endpoints, certificates,
and DNS, in addition to the existing compute infrastructure.

```sh
nix develop -c make infra-plan
# Review the saved plan, then:
nix develop -c make infra-apply
# Configure the scoped runtime upload key, then:
nix develop -c make check-beta-env
nix develop -c make install-environment
nix develop -c make deploy
```

For a fresh host, run `first-deploy` after `check-beta-env` instead of the last
two commands. The installer reads Terraform's `media_environment` output and
writes `/var/lib/btcpp-insider-secrets/media-environment`. Nix loads it after the
application secret file. It supplies `SPACES_ENDPOINT`, `SPACES_REGION`,
`SPACES_BUCKET`, and `SPACES_PUBLIC_URL=https://media.insider.btcpp.dev`;
local `.env` values for these four settings are not installed. Re-run
`install-environment` and restart/deploy after changing media infrastructure.
GitHub releases use this already-installed configuration.

After DNS propagates, upload an image through the beta editor and open its
`https://media.insider.btcpp.dev/insider/...` URL to verify upload CORS, public
object access, DNS, and TLS together. Existing article URLs are not rewritten
when the public media URL changes. The database backup Space remains separate
and private, without a CDN.

## Integration configuration

See [membership, login, email and social setup](integrations.md) for recurring
billing endpoints, the lifecycle receiver, persistent login, required mailer
capabilities, and Nostr/X credentials. Apply the normal additive migrations before
enabling these integrations. Recurring checkout is disabled by default.

For a signup-capable beta, configure all four `MAILER_*` values for the shared
mailer; signup confirmation cannot complete without email delivery. The old
`BTCPP_CAMPAIGN_*`, `BTCPP_AUDIENCE_*`, and `BTCPP_TRANSACTIONAL_*` settings are
no longer consumed by Insider. Publication audience and consent now come from
Insider and the central email directory, with transport through the shared mailer.

The beta's `btcpp-insider-mailer-tunnel` service forwards `127.0.0.1:8889` to the
existing mailer on the SSH gateway at `45.55.129.100`. Set `MAILER_ENDPOINT` to
`http://127.0.0.1:8889`. Install its dedicated Ed25519 private key at
`/var/lib/btcpp-insider-secrets/mailer-tunnel-key`, owned by root with mode `0400`.
The gateway authorizes only that key's forwarding to `127.0.0.1:9998`, with
interactive commands disabled. Its verified host key is pinned in the NixOS
configuration. systemd loads the private key as a service credential; neither
the application nor the Nix store receives it.

Configure `INSIDER_ACCOUNT_EVENTS_TOKEN` (32+ characters) to match btcpp.dev and
point its `INSIDER_ACCOUNT_EVENTS_ENDPOINT` at
`https://beta.btcpp.dev/api/internal/account-events`. Configure shared commerce
and subscriber projections before testing paid access and dashboard membership.
Keep these secrets separate from the directory and mailer credentials.

Run `nix develop -c make check-beta-env` after applying infrastructure and before installation.
`first-deploy` also runs this check before touching the host. Optional integrations
produce warnings; a passing preflight alone does not prove signup, payment,
email, or Nostr delivery. Rehearse those paths with designated test accounts.

## First deployment

Provisioning and installation are separate review points:

```sh
nix develop -c make check
nix develop -c make infra-plan
# Review terraform/btcpp-insider-beta.tfplan before continuing.
nix develop -c make infra-apply
nix develop -c make first-deploy
nix develop -c make health
```

`infra-apply` creates the Droplet, volume, firewall, and the
`beta.btcpp.dev` DNS record. `first-deploy` verifies both block-device targets,
preserves the provisioned SSH authorization and host keys, replaces Ubuntu with
NixOS through `nixos-anywhere`, installs the secret environment, and activates
the host. It builds on the x86_64 target, so this works from Apple silicon.

If `nixos-anywhere` stops after entering its temporary installer, correct the
configuration and rerun `make first-deploy`; the target check accepts both the
original Ubuntu state and the nixos-anywhere installer state.

## Routine releases

The local fallback path builds on the target:

```sh
nix develop -c make deploy-dry
nix develop -c make deploy
nix develop -c make health
```

For normal releases, configure a GitHub `beta` environment and these secrets:

- `BETA_HOST`: `beta.btcpp.dev`
- `BETA_SSH_KEY`: a dedicated Ed25519 deployment private key whose public key
  is authorized for root on the host
- `BETA_KNOWN_HOSTS`: the already verified
  `beta.btcpp.dev ssh-ed25519 ...` host-key line

After CI succeeds, dispatch **Deploy beta**. The workflow builds the complete
x86_64 NixOS closure, copies it to the host, activates it, and verifies the
health, discovery-feed, and podcast-feed endpoints. It never receives
application secrets or a DigitalOcean API token.

This repository uses SHA-256 Git objects. The workflows export the checked-out
commit with `git archive` and give Nix an explicit `path:` input outside the
checkout. This avoids Nix's libgit2 object-format limitation and includes only
committed source. Use the same export for manual releases; do not point a
`path:` input at the working tree, where ignored credentials and backups live.

Useful operations:

```sh
nix develop -c make status
nix develop -c make logs
nix develop -c make timers
nix develop -c make backup-status
nix develop -c make db-backup
```

`make db-backup` takes a consistent custom-format PostgreSQL dump and downloads
it to the ignored local `backups/` directory as an additional manual escape
hatch. It is not the primary backup.

The `btcpp-insider-backup.timer` runs every six hours, with a randomized delay.
Each run:

1. creates a transactionally consistent PostgreSQL custom-format dump;
2. verifies the local archive table of contents;
3. encrypts and uploads it to the private Space through restic;
4. downloads that exact snapshot and compares it byte-for-byte with the dump;
5. restores it into a new disposable PostgreSQL database and checks the Insider
   schema and migration history;
6. only after successful restoration, applies retention and writes
   `/var/lib/btcpp-insider-backup/status.json`.

Retention keeps the latest 12 snapshots, 14 daily snapshots, eight weekly
snapshots, and 12 monthly snapshots. The attached protected volume remains useful
for boot-disk replacement, but it is not itself a backup.

After installing or rotating backup credentials, activate the configuration and
prove the entire path immediately:

```sh
nix develop -c make install-environment
nix develop -c make deploy
nix develop -c make backup-now
nix develop -c make backup-status
nix develop -c make backup-verify
```

`backup-now` does not report success on upload alone: it performs the remote
download and disposable-database restore. `backup-verify` repeats that restore
test against the latest stored snapshot without creating a new one. Alert if the
verified `createdAt` in `backup-status` is older than eight hours. Never restore
over the live `btcpp-insider` database; recover into a new database, validate it,
then deliberately switch the application connection after taking another manual
snapshot.

## Beta acceptance and cutover

Keep Substack canonical while testing. Before switching
`insider.btcpp.dev`, verify:

- OAuth sign-in and current writer/editor role enforcement;
- direct image, document, audio, and video uploads from the beta origin;
- public, subscriber, member, timed-release, and per-article entitlements;
- signup confirmation and account linking through the central email directory;
- campaign creation, recipient-specific access links, central consent changes,
  unsubscribe behavior, suppression, and shared-mailer delivery reporting;
- article tips and verified settlement through the shared billing service;
- scheduled web/email delivery and retry behavior across a service restart;
- `/feed`, `/feed.xml`, and `/podcast/feed.xml` with imported production-like
  content, including stable `/p/{slug}` links and enclosures;
- an exact public Nostr article and an exact protected-preview article through
  schedule → Bunker approval → relay acknowledgement, including edit-and-resign,
  cancellation, signer-unavailable, relay retry, and a clear unconfigured state;
- X adapter delivery, or a clear `waiting_configuration` state when disabled;
- a database restore drill and 404/redirect inventory for imported Substack
  slugs.

Only after the Substack subscriber import is reconciled should DNS and the
NixOS `publicURL`/nginx hostname change to `insider.btcpp.dev`. Keep the beta
hostname available briefly for verification, but choose one canonical origin
so OAuth callbacks, email links, feed GUIDs, analytics, and search indexing do
not diverge.

## October 2026 security baseline

The committed Nix lock uses nixpkgs `da6dc0e7b26060f2f71ce3ef7088fb56ee44fa36`.
Deployment explicitly builds the Go service with Go 1.27.3 and selects nginx
1.30.6 stable. This includes the [nginx security fixes](https://nginx.org/en/security_advisories.html)
and the Go certificate-validation update; the pinned NixOS trust store also
removes the compromised eMudhra roots. Rebuild and deploy the entire NixOS
configuration to update both the application binary and host trust store.
Updating source or restarting the old binary alone does not apply these fixes.
