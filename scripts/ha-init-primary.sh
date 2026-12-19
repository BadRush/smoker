#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

HA_DB_BIND_ADDR=""
HA_DB_PORT="5432"
HA_PEER_CIDR=""
REPL_USER="smoker_repl"
REPL_PASS=""
REPL_SLOT="smoker_standby_1"
DRY_RUN="false"

usage() {
  cat <<'EOF'
Smoker HA Primary Initializer (VM A / Proxmox A)

Configures an existing or newly installed Smoker Central node as an HA Active-Passive Primary:
  - Enables TimescaleDB PG16 streaming replication with bounded slot WAL retention (4 GB cap)
  - Binds PostgreSQL port 5432 strictly to your private/WireGuard IP (--bind-ip)
  - Creates a scram-sha-256 replication user, physical replication slot, and restricted pg_hba rule
  - Switches Central into HA_MODE=active_passive (advisory lease + role-aware /readyz)

Usage:
  ./scripts/ha-init-primary.sh --bind-ip <WG_OR_PRIVATE_IP> --peer-cidr <STANDBY_IP/32> [options]

Options:
  --bind-ip IP           Private/WireGuard IP on this host for PG streaming replication (required)
  --peer-cidr CIDR       Standby node IP/CIDR allowed in pg_hba.conf (e.g. 10.99.0.2/32, required)
  --port PORT            Host PostgreSQL replication port (default: 5432)
  --repl-user USER       PostgreSQL replication username (default: smoker_repl)
  --repl-password PASS   PostgreSQL replication password (default: preserved or auto-generated)
  --slot NAME            Physical replication slot name (default: smoker_standby_1)
  --dry-run              Preview actions without changing .env or containers
  -h, --help             Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --bind-ip) HA_DB_BIND_ADDR="${2:-}"; shift 2 ;;
    --peer-cidr) HA_PEER_CIDR="${2:-}"; shift 2 ;;
    --port) HA_DB_PORT="${2:-}"; shift 2 ;;
    --repl-user) REPL_USER="${2:-}"; shift 2 ;;
    --repl-password) REPL_PASS="${2:-}"; shift 2 ;;
    --slot) REPL_SLOT="${2:-}"; shift 2 ;;
    --dry-run) DRY_RUN="true"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

log_info() { printf '\033[1;32m[smoker-ha]\033[0m %s\n' "$*"; }
log_warn() { printf '\033[1;33m[warn]\033[0m %s\n' "$*"; }
log_err()  { printf '\033[1;31m[error]\033[0m %s\n' "$*" >&2; }

read_env_var() {
  local file="$1" key="$2" val=""
  if [[ -f "$file" ]]; then
    val="$(grep -E "^${key}=" "$file" | head -n1 | cut -d'=' -f2- | tr -d '\r' || true)"
    if [[ ( "$val" == \"*\" && "$val" == *\" ) || ( "$val" == \'*\' && "$val" == *\' ) ]]; then
      val="${val:1:${#val}-2}"
    fi
  fi
  printf '%s' "$val"
}

upsert_env_var() {
  local file="$1" key="$2" val="$3"
  local tmp
  tmp="$(umask 077 && mktemp "${file}.tmp.XXXXXX")"
  if [[ -f "$file" ]] && grep -qE "^${key}=" "$file"; then
    awk -v k="$key" -v v="$val" '
      BEGIN { done = 0 }
      $0 ~ ("^" k "=") && !done { print k "=" v; done = 1; next }
      { print }
    ' "$file" > "$tmp"
  else
    [[ -f "$file" ]] && cat "$file" > "$tmp"
    printf '%s=%s\n' "$key" "$val" >> "$tmp"
  fi
  chmod 600 "$tmp"
  mv -f "$tmp" "$file"
}

gen_secret() {
  local bytes="${1:-24}"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$bytes"
  else
    head -c "$bytes" /dev/urandom | od -An -tx1 | tr -d ' \n'
  fi
}

if [[ ! -f "${ROOT_DIR}/.env" ]]; then
  log_err "Missing ${ROOT_DIR}/.env. Run ./scripts/setup.sh --role central first."
  exit 1
fi

HA_DB_BIND_ADDR="${HA_DB_BIND_ADDR:-$(read_env_var "${ROOT_DIR}/.env" "HA_DB_BIND_ADDR")}"
HA_PEER_CIDR="${HA_PEER_CIDR:-$(read_env_var "${ROOT_DIR}/.env" "HA_PEER_CIDR")}"
if [[ -z "$HA_DB_BIND_ADDR" || "$HA_DB_BIND_ADDR" == "0.0.0.0" ]] || ! [[ "$HA_DB_BIND_ADDR" =~ ^[A-Za-z0-9.:-]+$ ]]; then
  log_err "--bind-ip must be set to a valid private/WireGuard IP (never 0.0.0.0). Example: --bind-ip 10.99.0.1"
  exit 1
fi
if [[ -z "$HA_PEER_CIDR" ]] || ! [[ "$HA_PEER_CIDR" =~ ^[0-9A-Fa-f.:]+/[0-9]+$ ]]; then
  log_err "--peer-cidr is required and must be valid CIDR (e.g. --peer-cidr 10.99.0.2/32)"
  exit 1
fi
if ! [[ "$HA_DB_PORT" =~ ^[0-9]+$ ]] || [[ "$HA_DB_PORT" -lt 1 || "$HA_DB_PORT" -gt 65535 ]]; then
  log_err "Invalid --port '${HA_DB_PORT}'"
  exit 1
fi
if ! [[ "$REPL_USER" =~ ^[a-z_][a-z0-9_]*$ ]]; then
  log_err "Invalid --repl-user '${REPL_USER}' (use lowercase letters, digits, underscores)"
  exit 1
fi
if ! [[ "$REPL_SLOT" =~ ^[a-z_][a-z0-9_]*$ ]]; then
  log_err "Invalid --slot '${REPL_SLOT}' (use lowercase letters, digits, underscores)"
  exit 1
fi

if [[ -z "$REPL_PASS" ]]; then
  REPL_PASS="$(read_env_var "${ROOT_DIR}/.env" "REPLICATOR_PASSWORD")"
fi
generated_repl="false"
if [[ -z "$REPL_PASS" ]]; then
  REPL_PASS="smk_repl_$(gen_secret 20)"
  generated_repl="true"
fi

if [[ "$DRY_RUN" == "true" ]]; then
  log_info "[dry-run] Would set HA_MODE=active_passive, HA_ROLE=primary, HA_DB_BIND_ADDR=${HA_DB_BIND_ADDR}, HA_PEER_CIDR=${HA_PEER_CIDR}, REPLICATOR_USER=${REPL_USER}"
  log_info "[dry-run] Would bring up db+central with docker-compose.ha-primary.yml and configure slot '${REPL_SLOT}' + pg_hba.conf"
  exit 0
fi

upsert_env_var "${ROOT_DIR}/.env" "HA_MODE" "active_passive"
upsert_env_var "${ROOT_DIR}/.env" "HA_ROLE" "primary"
upsert_env_var "${ROOT_DIR}/.env" "HA_DB_BIND_ADDR" "${HA_DB_BIND_ADDR}"
upsert_env_var "${ROOT_DIR}/.env" "HA_DB_PORT" "${HA_DB_PORT}"
upsert_env_var "${ROOT_DIR}/.env" "HA_PEER_CIDR" "${HA_PEER_CIDR}"
upsert_env_var "${ROOT_DIR}/.env" "REPLICATOR_USER" "${REPL_USER}"
upsert_env_var "${ROOT_DIR}/.env" "REPLICATOR_PASSWORD" "${REPL_PASS}"

disable_local_probe="$(read_env_var "${ROOT_DIR}/.env" "HA_DISABLE_LOCAL_PROBE")"
if [[ -z "$disable_local_probe" ]]; then
  disable_local_probe="false"
  upsert_env_var "${ROOT_DIR}/.env" "HA_DISABLE_LOCAL_PROBE" "false"
fi

local_compose_files=(-f "${ROOT_DIR}/docker-compose.yml")
[[ -f "${ROOT_DIR}/docker-compose.override.yml" ]] && local_compose_files+=(-f "${ROOT_DIR}/docker-compose.override.yml")
access_mode="$(read_env_var "${ROOT_DIR}/.env" "EXTERNAL_ACCESS_MODE")"
public_ports="$(read_env_var "${ROOT_DIR}/.env" "GATEWAY_PUBLIC_PORTS_ENABLED")"
profile_args=()
if [[ "$access_mode" == "domain" || "$access_mode" == "embedded_tls" || "$public_ports" == "true" ]]; then
  local_compose_files+=(-f "${ROOT_DIR}/docker-compose.domain.yml")
elif [[ "$access_mode" == "tunnel" ]]; then
  profile_args+=(--profile tunnel)
fi
redis_url="$(read_env_var "${ROOT_DIR}/.env" "REDIS_URL")"
if [[ -n "$redis_url" && "$redis_url" =~ ^rediss?://([^@]+@)?(redis|smoker-redis)(:|/|$) ]]; then
  profile_args+=(--profile redis)
fi
if [[ "$disable_local_probe" == "true" ]]; then
  local_compose_files+=(-f "${ROOT_DIR}/docker-compose.ha-standby.yml")
  standby_probe_tok="$(read_env_var "${ROOT_DIR}/.env" "STANDBY_PROBE_TOKEN")"
  if [[ -n "$standby_probe_tok" ]]; then
    profile_args+=(--profile standby-probe)
  fi
else
  local_compose_files+=(-f "${ROOT_DIR}/docker-compose.ha-primary.yml")
fi

log_info "Starting/reloading HA Primary stack with streaming replication enabled..."
docker compose "${local_compose_files[@]}" ${profile_args[@]+"${profile_args[@]}"} up -d

pg_db="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_DB")"; pg_db="${pg_db:-smoker}"
pg_user="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_USER")"; pg_user="${pg_user:-smoker}"

log_info "Waiting for smoker-db readiness..."
for _ in $(seq 1 30); do
  if docker exec smoker-db pg_isready -h 127.0.0.1 -U "${pg_user}" -d "${pg_db}" >/dev/null 2>&1; then
    break
  fi
  sleep 2
done

log_info "Provisioning replication role '${REPL_USER}' and physical slot '${REPL_SLOT}'..."
escaped_pass="${REPL_PASS//\'/\'\'}"
docker exec -i smoker-db psql -U "${pg_user}" -d "${pg_db}" -v ON_ERROR_STOP=1 <<SQL
DO \$\$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '${REPL_USER}') THEN
    CREATE ROLE ${REPL_USER} WITH LOGIN REPLICATION ENCRYPTED PASSWORD '${escaped_pass}';
  ELSE
    ALTER ROLE ${REPL_USER} WITH LOGIN REPLICATION ENCRYPTED PASSWORD '${escaped_pass}';
  END IF;
END
\$\$;
SELECT CASE
  WHEN NOT EXISTS (SELECT 1 FROM pg_replication_slots WHERE slot_name = '${REPL_SLOT}')
  THEN (pg_create_physical_replication_slot('${REPL_SLOT}')).slot_name
  ELSE '${REPL_SLOT}'
END;
SQL

log_info "Ensuring pg_hba.conf restricts replication role '${REPL_USER}' to ${HA_PEER_CIDR}..."
hba_line="host replication ${REPL_USER} ${HA_PEER_CIDR} scram-sha-256"
docker exec smoker-db sh -c "
  HBA=/home/postgres/pgdata/data/pg_hba.conf
  grep -qxF '${hba_line}' \"\$HBA\" || printf '\n# Smoker HA Standby Replication\n%s\n' '${hba_line}' >> \"\$HBA\"
"
docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -tAc "SELECT pg_reload_conf();" >/dev/null

log_info "Verifying Central Primary /readyz..."
ready_body="$(docker exec smoker-central wget -qO- http://127.0.0.1:8080/readyz 2>/dev/null || true)"
log_info "Primary /readyz -> ${ready_body}"

echo ""
echo "==================== SMOKER HA PRIMARY READY ===================="
echo "Replication Endpoint : ${HA_DB_BIND_ADDR}:${HA_DB_PORT}"
echo "Allowed Standby CIDR : ${HA_PEER_CIDR}"
echo "Replication User     : ${REPL_USER}"
if [[ "$generated_repl" == "true" ]]; then
  echo "Replication Password : ${REPL_PASS}  (saved in .env)"
else
  echo "Replication Password : (preserved in .env)"
fi
echo "Replication Slot     : ${REPL_SLOT} (WAL cap: 4096 MB)"
echo ""
echo "Next steps on VM B (Warm Standby):"
echo "  1. Copy JWT_SECRET, APP_ENCRYPTION_KEY, POSTGRES_* and REPLICATOR_* securely from VM A .env"
echo "  2. Run: ./scripts/ha-init-standby.sh --primary-host ${HA_DB_BIND_ADDR} --primary-port ${HA_DB_PORT} --slot ${REPL_SLOT}"
echo "================================================================="
