#!/usr/bin/env bash
set -euo pipefail

mode="${1:-backup}"
database_url="${INSIDER_BACKUP_DATABASE_URL:-postgresql:///btcpp-insider?host=/run/postgresql}"
repository="${INSIDER_BACKUP_REPOSITORY:-}"
backup_host="${INSIDER_BACKUP_HOST:-btcpp-insider}"
status_file="${INSIDER_BACKUP_STATUS_FILE:-/var/lib/btcpp-insider-backup/status.json}"
runtime_directory="${RUNTIME_DIRECTORY:-/run/btcpp-insider-backup}"
state_directory="${STATE_DIRECTORY:-/var/lib/btcpp-insider-backup}"
cache_directory="${CACHE_DIRECTORY:-/var/cache/btcpp-insider-backup}"
tag="btcpp-insider-postgres"

for name in INSIDER_BACKUP_REPOSITORY INSIDER_BACKUP_ACCESS_KEY INSIDER_BACKUP_SECRET_KEY INSIDER_BACKUP_PASSWORD; do
  if [[ -z "${!name:-}" ]]; then
    echo "$name is required" >&2
    exit 1
  fi
done
case "$repository" in
  s3:https://*) ;;
  *)
    echo "INSIDER_BACKUP_REPOSITORY must be an HTTPS S3 repository" >&2
    exit 1
    ;;
esac
case "$mode" in
  backup | verify) ;;
  *)
    echo "usage: btcpp-insider-backup [backup|verify]" >&2
    exit 2
    ;;
esac

export RESTIC_REPOSITORY="$repository"
export RESTIC_PASSWORD="$INSIDER_BACKUP_PASSWORD"
export RESTIC_CACHE_DIR="$cache_directory"
export AWS_ACCESS_KEY_ID="$INSIDER_BACKUP_ACCESS_KEY"
export AWS_SECRET_ACCESS_KEY="$INSIDER_BACKUP_SECRET_KEY"
export AWS_DEFAULT_REGION="${INSIDER_BACKUP_REGION:-nyc3}"

mkdir -p "$runtime_directory" "$state_directory" "$cache_directory"
exec 9>"$state_directory/backup.lock"
if ! flock -n 9; then
  echo "another Insider backup or verification is already running" >&2
  exit 1
fi

dump_file="$runtime_directory/btcpp-insider.dump"
remote_dump="$runtime_directory/btcpp-insider.remote.dump"
verify_database=""

cleanup() {
  if [[ -n "$verify_database" ]]; then
    dropdb --if-exists "$verify_database" >/dev/null 2>&1 || true
  fi
  rm -f "$dump_file" "$remote_dump"
}
trap cleanup EXIT

if ! restic cat config >/dev/null 2>&1; then
  echo "backup repository is not initialized; initializing it now"
  restic init
fi

latest_snapshot() {
  restic snapshots --json --latest 1 --host "$backup_host" --tag "$tag" |
    jq -er 'if length == 1 then .[0].id else error("no matching snapshot") end'
}

restore_and_verify() {
  local snapshot_id="$1"
  local local_hash remote_hash

  restic dump "$snapshot_id" btcpp-insider.dump >"$remote_dump"
  [[ -s "$remote_dump" ]] || {
    echo "restored backup is empty" >&2
    return 1
  }
  pg_restore --list "$remote_dump" >/dev/null

  if [[ -s "$dump_file" ]]; then
    local_hash="$(sha256sum "$dump_file" | awk '{print $1}')"
    remote_hash="$(sha256sum "$remote_dump" | awk '{print $1}')"
    if [[ "$local_hash" != "$remote_hash" ]]; then
      echo "downloaded backup does not match the uploaded archive" >&2
      return 1
    fi
  fi

  local verify_candidate
  verify_candidate="insider_backup_verify_$(date -u +%Y%m%d%H%M%S)_$$_${RANDOM}"
  createdb --template=template0 "$verify_candidate"
  verify_database="$verify_candidate"
  pg_restore --exit-on-error --no-owner --no-privileges --dbname="$verify_database" "$remote_dump"
  if [[ "$(psql --no-align --tuples-only --set=ON_ERROR_STOP=1 --dbname="$verify_database" --command="SELECT to_regclass('public.insider_publications') IS NOT NULL AND to_regclass('public.insider_schema_migrations') IS NOT NULL")" != "t" ]]; then
    echo "restored database is missing the Insider schema" >&2
    return 1
  fi
  if [[ "$(psql --no-align --tuples-only --set=ON_ERROR_STOP=1 --dbname="$verify_database" --command='SELECT count(*) > 0 FROM insider_schema_migrations')" != "t" ]]; then
    echo "restored database has no recorded Insider migrations" >&2
    return 1
  fi
  dropdb "$verify_database"
  verify_database=""
}

if [[ "$mode" == "verify" ]]; then
  snapshot_id="$(latest_snapshot)"
  restore_and_verify "$snapshot_id"
  echo "restore-verified Insider database snapshot ${snapshot_id:0:12}"
  exit 0
fi

pg_dump \
  --dbname="$database_url" \
  --format=custom \
  --compress=zstd:6 \
  --no-owner \
  --file="$dump_file"
[[ -s "$dump_file" ]] || {
  echo "PostgreSQL produced an empty backup archive" >&2
  exit 1
}
pg_restore --list "$dump_file" >/dev/null

backup_output="$(restic backup --json --host "$backup_host" --tag "$tag" --stdin --stdin-filename btcpp-insider.dump <"$dump_file")"
snapshot_id="$(jq -er 'select(.message_type == "summary") | .snapshot_id' <<<"$backup_output" | tail -n 1)"
[[ -n "$snapshot_id" ]] || {
  echo "restic did not report a completed snapshot" >&2
  exit 1
}

# A successful upload is not enough. Download the exact new snapshot, compare
# its archive bytes, and restore it into a disposable PostgreSQL database.
restore_and_verify "$snapshot_id"

# Retention runs only after the new remote snapshot has passed a full restore.
restic forget \
  --host "$backup_host" \
  --tag "$tag" \
  --keep-last 12 \
  --keep-daily 14 \
  --keep-weekly 8 \
  --keep-monthly 12 \
  --prune

created_at="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
archive_bytes="$(stat -c %s "$dump_file")"
status_tmp="${status_file}.tmp"
jq -n \
  --arg snapshotId "$snapshot_id" \
  --arg createdAt "$created_at" \
  --arg host "$backup_host" \
  --argjson archiveBytes "$archive_bytes" \
  '{verified:true,snapshotId:$snapshotId,createdAt:$createdAt,host:$host,archiveBytes:$archiveBytes,restoreTest:"passed"}' \
  >"$status_tmp"
chmod 0600 "$status_tmp"
mv "$status_tmp" "$status_file"

echo "uploaded and restore-verified Insider database snapshot ${snapshot_id:0:12} archive_bytes=$archive_bytes"
