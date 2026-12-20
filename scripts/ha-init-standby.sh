#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

PRIMARY_HOST=""
PRIMARY_PORT="5432"
REPL_USER=""
REPL_PASS=""
REPL_SLOT="smoker_standby_1"
STANDBY_BIND_IP="127.0.0.1"
AUTO_YES="false"
DRY_RUN="false"

usage() {
  cat <<'EOF'
Smoker HA Warm Standby Initializer (VM B / Proxmox B or VPS)

Initializes or re-syncs this node as a Hot Standby replica of VM A (Primary):
  - Stops local Smoker containers and runs pg_basebackup from Primary into tsdb_data
  - Configures HA_MODE=active_passive, HA_ROLE=standby, LOCAL_PROBE_AUTO_ENROLL=false
  - Starts db, central (standby /readyz=503), web, and gateway (and optional standby-probe)

Usage:
  ./scripts/ha-init-standby.sh --primary-host <PRIMARY_WG_IP> [options]

Options:
  --primary-host IP      Primary VM A WireGuard/private IP (required)
  --primary-port PORT    Primary PostgreSQL port (default: 5432)
  --repl-user USER       Replication username (default: from .env or smoker_repl)
  --repl-password PASS   Replication password (default: from .env or interactive prompt)
  --slot NAME            Physical replication slot on Primary (default: smoker_standby_1)
  --bind-ip IP           Local PG bind IP for future reverse-replication (default: 127.0.0.1)
  -y, --yes              Skip destructive PGDATA overwrite confirmation
  --dry-run              Preview planned actions without modifying data or containers
  -h, --help             Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --primary-host) PRIMARY_HOST="${2:-}"; shift 2 ;;
    --primary-port) PRIMARY_PORT="${2:-}"; shift 2 ;;
    --repl-user) REPL_USER="${2:-}"; shift 2 ;;
    --repl-password) REPL_PASS="${2:-}"; shift 2 ;;
    --slot) REPL_SLOT="${2:-}"; shift 2 ;;
    --bind-ip) STANDBY_BIND_IP="${2:-}"; shift 2 ;;
    -y|--yes) AUTO_YES="true"; shift ;;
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

if [[ ! -f "${ROOT_DIR}/.env" ]]; then
  log_err "Missing ${ROOT_DIR}/.env. Copy .env (matching JWT_SECRET, APP_ENCRYPTION_KEY, POSTGRES_*) from VM A or run ./scripts/setup.sh --role central --ha standby --dry-run first."
  exit 1
fi
if [[ -z "$PRIMARY_HOST" ]]; then
  log_err "--primary-host is required (e.g. --primary-host 10.99.0.1)"
  exit 1
fi
if ! [[ "$PRIMARY_HOST" =~ ^[A-Za-z0-9.:-]+$ ]]; then
  log_err "Invalid --primary-host '${PRIMARY_HOST}'"
  exit 1
fi
if ! [[ "$PRIMARY_PORT" =~ ^[0-9]+$ ]] || [[ "$PRIMARY_PORT" -lt 1 || "$PRIMARY_PORT" -gt 65535 ]]; then
  log_err "Invalid --primary-port '${PRIMARY_PORT}'"
  exit 1
fi
if ! [[ "$STANDBY_BIND_IP" =~ ^[A-Za-z0-9.:-]+$ ]]; then
  log_err "Invalid --bind-ip '${STANDBY_BIND_IP}'"
  exit 1
fi

REPL_USER="${REPL_USER:-$(read_env_var "${ROOT_DIR}/.env" "REPLICATOR_USER")}"
REPL_USER="${REPL_USER:-smoker_repl}"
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
if [[ -z "$REPL_PASS" && "$DRY_RUN" != "true" ]]; then
  if [[ "$AUTO_YES" == "true" ]]; then
    log_err "--repl-password (or REPLICATOR_PASSWORD in .env) is required"
    exit 1
  fi
  read -r -s -p "Enter REPLICATOR_PASSWORD for ${REPL_USER}@${PRIMARY_HOST}: " REPL_PASS
  echo ""
fi

compose_files=(-f "${ROOT_DIR}/docker-compose.yml")
[[ -f "${ROOT_DIR}/docker-compose.override.yml" ]] && compose_files+=(-f "${ROOT_DIR}/docker-compose.override.yml")
access_mode="$(read_env_var "${ROOT_DIR}/.env" "EXTERNAL_ACCESS_MODE")"
public_ports="$(read_env_var "${ROOT_DIR}/.env" "GATEWAY_PUBLIC_PORTS_ENABLED")"
profile_args=()
if [[ "$access_mode" == "domain" || "$access_mode" == "embedded_tls" || "$public_ports" == "true" ]]; then
  compose_files+=(-f "${ROOT_DIR}/docker-compose.domain.yml")
elif [[ "$access_mode" == "tunnel" ]]; then
  log_info "Cloudflared Tunnel mode detected: keeping smoker-cloudflared stopped while Standby (ha-promote.sh starts it automatically on failover)."
fi
redis_url="$(read_env_var "${ROOT_DIR}/.env" "REDIS_URL")"
if [[ -n "$redis_url" && "$redis_url" =~ ^rediss?://([^@]+@)?(redis|smoker-redis)(:|/|$) ]]; then
  profile_args+=(--profile redis)
fi
standby_probe_tok="$(read_env_var "${ROOT_DIR}/.env" "STANDBY_PROBE_TOKEN")"
if [[ -n "$standby_probe_tok" ]]; then
  profile_args+=(--profile standby-probe)
fi
compose_files+=(-f "${ROOT_DIR}/docker-compose.ha-standby.yml")

if [[ "$DRY_RUN" == "true" ]]; then
  log_info "[dry-run] Would stop local Smoker containers, wipe tsdb_data PGDATA, and stream pg_basebackup from ${PRIMARY_HOST}:${PRIMARY_PORT} (slot=${REPL_SLOT})"
  log_info "[dry-run] Would configure HA_MODE=active_passive, HA_ROLE=standby, LOCAL_PROBE_AUTO_ENROLL=false"
  log_info "[dry-run] Would run: docker compose ${compose_files[*]} ${profile_args[*]:-} up -d"
  exit 0
fi

if [[ "$AUTO_YES" != "true" ]]; then
  log_warn "This will REPLACE all local PostgreSQL data on THIS host with a streaming replica from ${PRIMARY_HOST}:${PRIMARY_PORT}."
  read -r -p "Type 'yes' to continue: " confirm
  if [[ "$confirm" != "yes" ]]; then
    log_info "Aborted."
    exit 0
  fi
fi

upsert_env_var "${ROOT_DIR}/.env" "HA_MODE" "active_passive"
upsert_env_var "${ROOT_DIR}/.env" "HA_ROLE" "standby"
upsert_env_var "${ROOT_DIR}/.env" "LOCAL_PROBE_AUTO_ENROLL" "false"
existing_disable_lp="$(read_env_var "${ROOT_DIR}/.env" "HA_DISABLE_LOCAL_PROBE")"
if [[ -z "$existing_disable_lp" ]]; then
  upsert_env_var "${ROOT_DIR}/.env" "HA_DISABLE_LOCAL_PROBE" "true"
fi
upsert_env_var "${ROOT_DIR}/.env" "HA_DB_BIND_ADDR" "${STANDBY_BIND_IP}"
upsert_env_var "${ROOT_DIR}/.env" "REPLICATOR_USER" "${REPL_USER}"
upsert_env_var "${ROOT_DIR}/.env" "REPLICATOR_PASSWORD" "${REPL_PASS}"

log_info "Stopping local Smoker containers before basebackup..."
docker compose "${compose_files[@]}" ${profile_args[@]+"${profile_args[@]}"} stop central web gateway db probe-local 2>/dev/null || true
docker rm -f smoker-cloudflared >/dev/null 2>&1 || true

# Resolve exact Docker volume name backing tsdb_data
project_name="$(docker compose "${compose_files[@]}" config --format json 2>/dev/null | sed -n 's/.*"name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1 || true)"
project_name="${project_name:-$(basename "${ROOT_DIR}" | tr '[:upper:]' '[:lower:]' | tr -cd 'a-z0-9_-')}"
tsdb_vol="${project_name}_tsdb_data"
docker volume create "${tsdb_vol}" >/dev/null

log_info "Streaming pg_basebackup from ${PRIMARY_HOST}:${PRIMARY_PORT} into volume '${tsdb_vol}' (slot=${REPL_SLOT})..."
docker run --rm --network host \
  -e PGPASSWORD="${REPL_PASS}" \
  -v "${tsdb_vol}:/home/postgres/pgdata/data" \
  timescale/timescaledb-ha:pg16 \
  sh -c "
    set -e
    rm -rf /home/postgres/pgdata/data/* /home/postgres/pgdata/data/.[!.]* 2>/dev/null || true
    pg_basebackup -h '${PRIMARY_HOST}' -p '${PRIMARY_PORT}' -U '${REPL_USER}' \
      -D /home/postgres/pgdata/data -Fp -Xs -c fast -P -R -S '${REPL_SLOT}'
    chmod 700 /home/postgres/pgdata/data
  "

log_info "Starting HA Warm Standby stack..."
docker compose "${compose_files[@]}" ${profile_args[@]+"${profile_args[@]}"} up -d

pg_db="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_DB")"; pg_db="${pg_db:-smoker}"
pg_user="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_USER")"; pg_user="${pg_user:-smoker}"

log_info "Waiting for Standby PostgreSQL and Central liveness..."
for _ in $(seq 1 30); do
  if docker exec smoker-db pg_isready -h 127.0.0.1 -U "${pg_user}" -d "${pg_db}" >/dev/null 2>&1; then
    break
  fi
  sleep 2
done
in_rec="$(docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -tAc "SELECT pg_is_in_recovery();" 2>/dev/null | tr -d '[:space:]' || true)"
if [[ "$in_rec" != "t" ]]; then
  log_err "Expected smoker-db to be in streaming recovery (pg_is_in_recovery()='t'), got '${in_rec}'!"
  exit 1
fi

sleep 3
health_body="$(docker exec smoker-central wget -qO- http://127.0.0.1:8080/healthz 2>/dev/null || true)"
log_info "Standby verified: pg_is_in_recovery=t | Central /healthz -> ${health_body} | /readyz -> 503 (standby)"
echo ""
echo "==================== SMOKER HA STANDBY READY ===================="
echo "Primary Source : ${PRIMARY_HOST}:${PRIMARY_PORT} (slot=${REPL_SLOT})"
echo "Status Check   : ./scripts/ha-status.sh"
echo "Failover Cmd   : ./scripts/ha-promote.sh  (run ONLY when VM A is confirmed down)"
echo "================================================================="
