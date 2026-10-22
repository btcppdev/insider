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
3. Copy `.env.beta.example` to `.env.beta` and fill in its values. Generate the
   session secret with `nix develop -c make key`.
4. Register a confidential Bitcoin++ OAuth client with the exact callback
   `https://beta.btcpp.dev/auth/callback`.
5. Use a Spaces key scoped to the selected public media bucket. Configure that
   bucket's CORS policy to allow `PUT` from `https://beta.btcpp.dev` with
   `Content-Type`, `Cache-Control`, and `x-amz-acl` request headers. Objects are
   public, use randomized immutable names below `insider/YYYY/MM/`, and the
   Spaces credentials never reach a browser or the Insider database.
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
- campaign creation, recipient-specific access links, unsubscribe behavior,
  suppression, and estimated-open reporting through `btcpp.dev`;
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
