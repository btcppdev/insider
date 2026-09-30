SHELL := /usr/bin/env bash
.SHELLFLAGS := -eu -o pipefail -c

APP := btcpp-insider
TERRAFORM := $(shell if command -v terraform >/dev/null 2>&1; then command -v terraform; elif command -v tofu >/dev/null 2>&1; then command -v tofu; else echo 'nix develop . --command tofu'; fi)
NIXOS_REBUILD := $(shell if command -v nixos-rebuild >/dev/null 2>&1; then command -v nixos-rebuild; else echo 'nix develop . --command env TMPDIR=/tmp nixos-rebuild'; fi)
NIXOS_ANYWHERE_BIN := $(shell command -v nixos-anywhere 2>/dev/null)
ifeq ($(NIXOS_ANYWHERE_BIN),)
NIXOS_ANYWHERE := nix run .\#nixos-anywhere --
else
NIXOS_ANYWHERE := $(NIXOS_ANYWHERE_BIN)
endif
BETA_ENV ?= .env.beta
BETA_IP = $(shell $(TERRAFORM) -chdir=terraform output -raw ipv4 2>/dev/null)
SSH_OPTS := -o StrictHostKeyChecking=accept-new

.PHONY: help build test vet fmt check run key nostr-client-key backup-key \
	terraform-init infra-plan infra-apply infra-up infra-output check-beta-env \
	check-deploy-tree wait-for-bootstrap check-install-target prepare-install-files \
	install-nixos wait-for-nixos install-environment first-deploy deploy deploy-dry \
	ssh status logs timers health db-backup backup-now backup-logs backup-status backup-verify

help: ## Show available commands.
	@awk 'BEGIN {FS = ":.*##"; print "Usage: make <target>\n"} /^[a-zA-Z_-]+:.*?##/ { printf "  %-24s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

build: ## Build the local Go binary.
	mkdir -p target
	CGO_ENABLED=0 go build -o target/$(APP) ./cmd/insider

test: ## Run the Go test suite.
	go test ./...

vet: ## Run Go static analysis.
	go vet ./...

fmt: ## Format Go source.
	gofmt -w cmd internal

check: fmt test vet build ## Format, test, vet, and build.

run: ## Run Insider locally.
	go run ./cmd/insider

key: ## Print a new base64 session secret.
	openssl rand -base64 48

nostr-client-key: ## Print a NIP-46 client secret (never the organization nsec).
	openssl rand -hex 32

backup-key: ## Print a new, separate database-backup repository password.
	openssl rand -base64 48

terraform-init: ## Install the pinned DigitalOcean provider locally.
	$(TERRAFORM) -chdir=terraform init

infra-plan: terraform-init ## Plan the beta Droplet, volume, firewall, and DNS record.
	set -a; [[ ! -f "$(BETA_ENV)" ]] || source "$(BETA_ENV)"; set +a; \
	export DIGITALOCEAN_TOKEN="$${INSIDER_DIGITALOCEAN_TOKEN:-$${DIGITALOCEAN_TOKEN:-}}"; \
	: "$${DIGITALOCEAN_TOKEN:?Set INSIDER_DIGITALOCEAN_TOKEN in $(BETA_ENV)}"; \
	plan_file=terraform/btcpp-insider-beta.tfplan; \
	rm -f "$$plan_file"; \
	trap 'rm -f "$$plan_file"' ERR; \
	$(TERRAFORM) -chdir=terraform plan -out=btcpp-insider-beta.tfplan

infra-apply: ## Apply the reviewed beta infrastructure plan.
	@test -f terraform/btcpp-insider-beta.tfplan || { echo 'No saved plan; run make infra-plan first.'; exit 1; }
	@test terraform/btcpp-insider-beta.tfplan -nt terraform/main.tf && test terraform/btcpp-insider-beta.tfplan -nt terraform/cloud-init.yaml && { test ! -f terraform/terraform.tfvars || test terraform/btcpp-insider-beta.tfplan -nt terraform/terraform.tfvars; } || { echo 'Terraform inputs changed; run make infra-plan again before applying.'; exit 1; }
	set -a; [[ ! -f "$(BETA_ENV)" ]] || source "$(BETA_ENV)"; set +a; \
	export DIGITALOCEAN_TOKEN="$${INSIDER_DIGITALOCEAN_TOKEN:-$${DIGITALOCEAN_TOKEN:-}}"; \
	: "$${DIGITALOCEAN_TOKEN:?Set INSIDER_DIGITALOCEAN_TOKEN in $(BETA_ENV)}"; \
	$(TERRAFORM) -chdir=terraform apply btcpp-insider-beta.tfplan

infra-up: infra-plan infra-apply ## Provision the reviewed DigitalOcean beta infrastructure.

infra-output: ## Show the beta hostname, IP address, and data volume ID.
	$(TERRAFORM) -chdir=terraform output

check-beta-env: ## Validate the beta application environment without printing secrets.
	@test -f "$(BETA_ENV)" || { echo '$(BETA_ENV) is missing; copy .env.beta.example first.'; exit 1; }
	@set -a; source "$(BETA_ENV)"; set +a; \
	required=(BTCPP_OAUTH_CLIENT_ID BTCPP_OAUTH_CLIENT_SECRET SESSION_SECRET SPACES_ENDPOINT SPACES_REGION SPACES_BUCKET SPACES_KEY SPACES_SECRET INSIDER_BACKUP_REPOSITORY INSIDER_BACKUP_REGION INSIDER_BACKUP_ACCESS_KEY INSIDER_BACKUP_SECRET_KEY INSIDER_BACKUP_PASSWORD); \
	missing=(); \
	for name in "$${required[@]}"; do [[ -n "$${!name:-}" ]] || missing+=("$$name"); done; \
	if (($${#missing[@]})); then printf 'Missing required beta variables: %s\n' "$${missing[*]}"; exit 1; fi; \
	(($${#SESSION_SECRET} >= 32)) || { echo 'SESSION_SECRET must be at least 32 characters'; exit 1; }; \
	[[ "$$SPACES_ENDPOINT" == https://* ]] || { echo 'SPACES_ENDPOINT must use https://'; exit 1; }; \
	[[ "$$INSIDER_BACKUP_REPOSITORY" == s3:https://* ]] || { echo 'INSIDER_BACKUP_REPOSITORY must use s3:https://'; exit 1; }; \
	[[ "$$INSIDER_BACKUP_REPOSITORY" != *"/$$SPACES_BUCKET/"* ]] || { echo 'Database backups must not use the public media Space.'; exit 1; }; \
	nostr_names=(NOSTR_BUNKER_URI NOSTR_CLIENT_SECRET NOSTR_PUBLISHER_PUBKEY NOSTR_RELAYS); nostr_count=0; for name in "$${nostr_names[@]}"; do [[ -z "$${!name:-}" ]] || ((nostr_count+=1)); done; \
	((nostr_count == 0 || nostr_count == 4)) || { echo 'NOSTR_BUNKER_URI, NOSTR_CLIENT_SECRET, NOSTR_PUBLISHER_PUBKEY, and NOSTR_RELAYS must be configured together.'; exit 1; }; \
	((nostr_count == 0)) || [[ "$$NOSTR_BUNKER_URI" == bunker://* ]] || { echo 'NOSTR_BUNKER_URI must be a bunker:// connection URI.'; exit 1; }; \
	mailer_count=0; for name in MAILER_ENDPOINT MAILER_SECRET MAILER_FROM MAILER_DOMAIN; do [[ -z "$${!name:-}" ]] || ((mailer_count+=1)); done; \
	((mailer_count == 0 || mailer_count == 4)) || { echo 'MAILER_ENDPOINT, MAILER_SECRET, MAILER_FROM, and MAILER_DOMAIN must be configured together.'; exit 1; }; \
	for name in BTCPP_TIP_TOKEN BTCPP_CAMPAIGN_TOKEN BTCPP_AUDIENCE_TOKEN MAILER_SECRET BTCPP_PROJECTION_TOKEN BTCPP_COMMERCE_TOKEN INSIDER_COMMERCE_FULFILLMENT_TOKEN PUBLISH_WEBHOOK_URL; do [[ -n "$${!name:-}" ]] || echo "Warning: $$name is unset; that beta integration will remain unavailable."; done; \
	((nostr_count == 4)) || echo 'Warning: managed Nostr signing is unset; Nostr delivery will remain unavailable.'; \
	echo 'Beta application environment looks complete.'

check-deploy-tree: ## Ensure the Git-backed flake contains every release file.
	@git rev-parse --is-inside-work-tree >/dev/null 2>&1 || { echo 'Initialize and commit this repository before deployment; Nix flakes exclude untracked release files.'; exit 1; }
	@untracked="$$(git ls-files --others --exclude-standard)"; \
	if [[ -n "$$untracked" ]]; then echo 'Commit or git-add these untracked files before deploying:'; printf '%s\n' "$$untracked"; exit 1; fi

wait-for-bootstrap: ## Wait for SSH on the new Ubuntu Droplet.
	@test -n "$(BETA_IP)" || { echo 'No Terraform IP yet; run make infra-up first.'; exit 1; }
	@echo "Waiting for the bootstrap host at $(BETA_IP)..."
	@until ssh $(SSH_OPTS) -o ConnectTimeout=5 root@$(BETA_IP) 'true' >/dev/null 2>&1; do sleep 10; done
	@echo 'Bootstrap host is ready.'

prepare-install-files: wait-for-bootstrap ## Preserve root SSH authorization during NixOS installation.
	mkdir -p .deploy/nixos-anywhere/root/.ssh
	ssh $(SSH_OPTS) root@$(BETA_IP) 'cat /root/.ssh/authorized_keys' > .deploy/nixos-anywhere/root/.ssh/authorized_keys
	test -s .deploy/nixos-anywhere/root/.ssh/authorized_keys
	chmod 0700 .deploy/nixos-anywhere/root/.ssh
	chmod 0600 .deploy/nixos-anywhere/root/.ssh/authorized_keys

check-install-target: wait-for-bootstrap ## Verify the disposable boot disk and protected data volume.
	ssh $(SSH_OPTS) root@$(BETA_IP) 'test -b /dev/vda && test -b /dev/disk/by-id/scsi-0DO_Volume_btcpp-insider-beta-data && root_source="$$(findmnt -n -o SOURCE /)" && . /etc/os-release && { { test ! -e /etc/NIXOS && case "$$root_source" in /dev/vda*) true ;; *) false ;; esac; } || { test "$${VARIANT_ID:-}" = installer && test "$$root_source" = tmpfs; }; }'

install-nixos: check-deploy-tree check-install-target prepare-install-files ## Replace Ubuntu with the pinned NixOS flake.
	@test -n "$(BETA_IP)" || { echo 'No Terraform IP yet; run make infra-up first.'; exit 1; }
	$(NIXOS_ANYWHERE) --flake .\#btcpp-insider-beta --target-host root@$(BETA_IP) --build-on remote --copy-host-keys --extra-files .deploy/nixos-anywhere --chown /root/.ssh 0:0 --ssh-option StrictHostKeyChecking=accept-new

wait-for-nixos: ## Wait for nixos-anywhere to install and reboot.
	@test -n "$(BETA_IP)" || { echo 'No Terraform IP yet; run make infra-up first.'; exit 1; }
	@echo "Waiting for NixOS at $(BETA_IP)..."
	@until ssh $(SSH_OPTS) -o ConnectTimeout=5 root@$(BETA_IP) 'test -e /etc/NIXOS' >/dev/null 2>&1; do sleep 10; done
	@echo 'NixOS is ready.'

install-environment: check-beta-env ## Install the allowlisted beta secrets as a root-only environment file.
	@test -n "$(BETA_IP)" || { echo 'No Terraform IP yet; run make infra-up first.'; exit 1; }
	awk '{ line=$$0; sub(/^[[:space:]]*export[[:space:]]+/, "", line); if (line ~ /^[[:space:]]*(#|$$)/ || line ~ /^(BTCPP_OAUTH_CLIENT_ID|BTCPP_OAUTH_CLIENT_SECRET|SESSION_SECRET|SPACES_ENDPOINT|SPACES_REGION|SPACES_BUCKET|SPACES_KEY|SPACES_SECRET|SPACES_PUBLIC_URL|BTCPP_TIP_TOKEN|BTCPP_CAMPAIGN_TOKEN|BTCPP_AUDIENCE_TOKEN|MAILER_ENDPOINT|MAILER_FROM|MAILER_DOMAIN|MAILER_SECRET|BTCPP_PROJECTION_TOKEN|BTCPP_COMMERCE_TOKEN|INSIDER_COMMERCE_FULFILLMENT_TOKEN|PUBLISH_WEBHOOK_URL|PUBLISH_WEBHOOK_TOKEN|X_USER_ACCESS_TOKEN|NOSTR_BUNKER_URI|NOSTR_CLIENT_SECRET|NOSTR_PUBLISHER_PUBKEY|NOSTR_RELAYS)=/) print line }' "$(BETA_ENV)" | ssh $(SSH_OPTS) root@$(BETA_IP) 'install -d -o root -g root -m 0700 /var/lib/btcpp-insider-secrets && umask 077 && cat > /var/lib/btcpp-insider-secrets/environment && chown root:root /var/lib/btcpp-insider-secrets/environment && chmod 0400 /var/lib/btcpp-insider-secrets/environment'
	awk '{ line=$$0; sub(/^[[:space:]]*export[[:space:]]+/, "", line); if (line ~ /^(INSIDER_BACKUP_REPOSITORY|INSIDER_BACKUP_REGION|INSIDER_BACKUP_ACCESS_KEY|INSIDER_BACKUP_SECRET_KEY|INSIDER_BACKUP_PASSWORD)=/) print line }' "$(BETA_ENV)" | ssh $(SSH_OPTS) root@$(BETA_IP) 'umask 077 && cat > /var/lib/btcpp-insider-secrets/backup-environment && chown root:root /var/lib/btcpp-insider-secrets/backup-environment && chmod 0400 /var/lib/btcpp-insider-secrets/backup-environment'

first-deploy: check-deploy-tree ## Install NixOS, secrets, PostgreSQL, and Insider on a new host.
	$(MAKE) wait-for-bootstrap
	$(MAKE) install-nixos
	$(MAKE) wait-for-nixos
	$(MAKE) install-environment
	$(MAKE) deploy

deploy: check-deploy-tree ## Build on the x86_64 beta host and activate the NixOS configuration.
	@test -n "$(BETA_IP)" || { echo 'No Terraform IP yet; run make infra-up first.'; exit 1; }
	$(NIXOS_REBUILD) switch --flake .\#btcpp-insider-beta --target-host root@$(BETA_IP) --build-host root@$(BETA_IP) --no-reexec

deploy-dry: check-deploy-tree ## Evaluate a beta deployment without activating it.
	@test -n "$(BETA_IP)" || { echo 'No Terraform IP yet; run make infra-up first.'; exit 1; }
	$(NIXOS_REBUILD) dry-build --flake .\#btcpp-insider-beta --target-host root@$(BETA_IP) --build-host root@$(BETA_IP) --no-reexec

ssh: ## Open a root shell on the beta host.
	ssh $(SSH_OPTS) root@$(BETA_IP)

status: ## Show Insider and PostgreSQL service status.
	ssh $(SSH_OPTS) root@$(BETA_IP) 'systemctl status btcpp-insider.service postgresql.service --no-pager'

logs: ## Follow Insider logs.
	ssh $(SSH_OPTS) root@$(BETA_IP) 'journalctl -u btcpp-insider.service -f'

timers: ## Show the encrypted database-backup schedule.
	ssh $(SSH_OPTS) root@$(BETA_IP) 'systemctl list-timers btcpp-insider-backup.timer --all'

health: ## Check the public beta health endpoint.
	curl --fail --show-error --silent https://beta.btcpp.dev/healthz

db-backup: ## Download a consistent custom-format PostgreSQL backup into ignored backups/.
	@test -n "$(BETA_IP)" || { echo 'No Terraform IP yet; run make infra-up first.'; exit 1; }
	mkdir -p backups
	ssh $(SSH_OPTS) root@$(BETA_IP) 'runuser -u postgres -- pg_dump --format=custom --file=/tmp/btcpp-insider-beta.dump btcpp-insider'
	scp $(SSH_OPTS) root@$(BETA_IP):/tmp/btcpp-insider-beta.dump "backups/insider-$$(date -u +%Y%m%dT%H%M%SZ).dump"
	ssh $(SSH_OPTS) root@$(BETA_IP) 'rm -f /tmp/btcpp-insider-beta.dump'

backup-now: ## Create and fully restore-verify an encrypted off-host backup now.
	ssh $(SSH_OPTS) root@$(BETA_IP) 'systemctl start btcpp-insider-backup.service && systemctl status btcpp-insider-backup.service --no-pager'

backup-logs: ## Show encrypted backup and restore-verification logs.
	ssh $(SSH_OPTS) root@$(BETA_IP) 'journalctl -u btcpp-insider-backup.service -u btcpp-insider-backup-verify.service --since=-7d --no-pager'

backup-status: ## Show the last successfully restore-verified backup receipt.
	ssh $(SSH_OPTS) root@$(BETA_IP) 'cat /var/lib/btcpp-insider-backup/status.json'

backup-verify: ## Download and restore-verify the latest remote backup without creating one.
	ssh $(SSH_OPTS) root@$(BETA_IP) 'systemctl start btcpp-insider-backup-verify.service && systemctl status btcpp-insider-backup-verify.service --no-pager'
