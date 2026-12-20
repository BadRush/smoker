#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

OLD_PRIMARY_CHECK_URL=""
FORCE="false"
DRY_RUN="false"
NO_TUNNEL_START="false"

usage() {
  cat <<'EOF'
Smoker HA Safe Promotion Script (Run on Warm Standby VM B when VM A is down)

Promotes the local TimescaleDB Hot Standby to writable Primary.
Smoker Central automatically detects pg_is_in_recovery()=false within ~2s, runs migrations/WarmCache,
acquires the HA advisory lock, and transitions /readyz from 503 (standby) -> 200 OK (primary).
If EXTERNAL_ACCESS_MODE=tunnel is configured, automatically starts smoker-cloudflared once Primary is ready.

Usage:
  ./scripts/ha-promote.sh [options]

Options:
  --check-primary-url URL   Optional old Primary /readyz URL to verify it is unreachable before promoting
  --no-tunnel-start         Do not auto-start smoker-cloudflared after promotion (e.g. separate per-node CF LB tunnels)
  --force                   Skip interactive confirmation (use ONLY when VM A is fenced/confirmed dead)
  --dry-run                 Check standby readiness without promoting
  -h, --help                Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --check-primary-url) OLD_PRIMARY_CHECK_URL="${2:-}"; shift 2 ;;
    --no-tunnel-start) NO_TUNNEL_START="true"; shift ;;
    --force) FORCE="true"; shift ;;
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

pg_db="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_DB")"; pg_db="${pg_db:-smoker}"
pg_user="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_USER")"; pg_user="${pg_user:-smoker}"

if ! docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-db'; then
  log_err "Container 'smoker-db' is not running on this host."
  exit 1
fi

in_rec="$(docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -tAc "SELECT pg_is_in_recovery();" 2>/dev/null | tr -d '[:space:]' || true)"
if [[ "$in_rec" != "t" ]]; then
  log_warn "Local smoker-db is already a writable Primary (pg_is_in_recovery='${in_rec}'). Nothing to promote."
  exit 0
fi

if [[ -n "$OLD_PRIMARY_CHECK_URL" ]]; then
  if curl -fsS --max-time 3 "$OLD_PRIMARY_CHECK_URL" >/dev/null 2>&1; then
    log_err "Old Primary at ${OLD_PRIMARY_CHECK_URL} STILL RESPONDED 200 OK! Aborting to prevent split-brain."
    log_err "Stop/fence VM A first, or re-run with --force ONLY if you have confirmed VM A is isolated."
    if [[ "$FORCE" != "true" ]]; then
      exit 1
    fi
  fi
fi

if [[ "$DRY_RUN" == "true" ]]; then
  log_info "[dry-run] Pre-flight OK: smoker-db is in standby recovery and eligible for promotion."
  exit 0
fi

if [[ "$FORCE" != "true" ]]; then
  echo ""
  log_warn "SPLIT-BRAIN WARNING: Ensure VM A (old Primary) is powered off or fenced before promoting VM B!"
  read -r -p "Type 'PROMOTE' to promote this standby to active Primary: " ans
  if [[ "$ans" != "PROMOTE" ]]; then
    log_info "Promotion cancelled."
    exit 0
  fi
fi

log_info "Promoting local TimescaleDB standby via pg_promote()..."
promoted="$(docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -tAc "SELECT pg_promote(wait => true, wait_seconds => 30);" | tr -d '[:space:]')"
if [[ "$promoted" != "t" ]]; then
  log_err "pg_promote() did not succeed (result='${promoted}'). Check 'docker logs smoker-db'."
  exit 1
fi

if [[ -f "${ROOT_DIR}/.env" ]]; then
  upsert_env_var "${ROOT_DIR}/.env" "HA_ROLE" "primary"
fi

log_info "Waiting for smoker-central to acquire HA primary lease and expose /readyz = 200 OK..."
ready="false"
for _ in $(seq 1 20); do
  if body="$(docker exec smoker-central wget -qO- http://127.0.0.1:8080/readyz 2>/dev/null)" && [[ "$body" == *'"role":"primary"'* ]]; then
    ready="true"
    log_info "Central promoted cleanly -> ${body}"
    break
  fi
  sleep 1
done

if [[ "$ready" != "true" ]]; then
  log_err "DB promoted, but smoker-central /readyz did not become primary within 20s. Check 'docker logs smoker-central'."
  exit 1
fi

access_mode="$(read_env_var "${ROOT_DIR}/.env" "EXTERNAL_ACCESS_MODE")"
tunnel_tok="$(read_env_var "${ROOT_DIR}/.env" "CLOUDFLARE_TUNNEL_TOKEN")"
tunnel_started="false"
if [[ "$NO_TUNNEL_START" != "true" && "$access_mode" == "tunnel" && -n "$tunnel_tok" ]]; then
  log_info "Cloudflared Tunnel mode detected; starting smoker-cloudflared on newly promoted Primary..."
  cf_files=(-f "${ROOT_DIR}/docker-compose.yml")
  [[ -f "${ROOT_DIR}/docker-compose.override.yml" ]] && cf_files+=(-f "${ROOT_DIR}/docker-compose.override.yml")
  cf_files+=(-f "${ROOT_DIR}/docker-compose.ha-standby.yml")
  if docker compose "${cf_files[@]}" --profile tunnel up -d --no-build cloudflared; then
    tunnel_started="true"
    log_info "smoker-cloudflared started; Cloudflare Edge will route traffic to this Primary within ~2-5s."
  else
    log_warn "Failed to auto-start smoker-cloudflared; start manually with 'docker compose -f docker-compose.yml -f docker-compose.ha-standby.yml --profile tunnel up -d cloudflared'."
  fi
fi

echo ""
echo "==================== FAILOVER COMPLETE (PRIMARY) ===================="
echo "Active Role : PRIMARY (/readyz = 200 OK)"
if [[ "$tunnel_started" == "true" ]]; then
  echo "Cloudflared : STARTED (active on this Primary)"
fi
echo "Next Steps  :"
if [[ "$tunnel_started" == "true" ]]; then
  echo "  1. Confirm Cloudflare Tunnel connects cleanly ('docker logs --tail=20 smoker-cloudflared')"
else
  echo "  1. Confirm BGP/LB routes your single public IP to this VM"
fi
echo "  2. Verify Remote Probes reconnect & drain SQLite WAL buffers in /cluster?tab=probes"
echo "  3. When old VM A recovers, re-attach it as Standby via ./scripts/ha-init-standby.sh"
echo "====================================================================="
