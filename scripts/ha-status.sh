#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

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

ha_mode="$(read_env_var "${ROOT_DIR}/.env" "HA_MODE")"; ha_mode="${ha_mode:-standalone}"
ha_role="$(read_env_var "${ROOT_DIR}/.env" "HA_ROLE")"; ha_role="${ha_role:-standalone}"
pg_db="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_DB")"; pg_db="${pg_db:-smoker}"
pg_user="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_USER")"; pg_user="${pg_user:-smoker}"

echo "==================== SMOKER HA STATUS ===================="
echo "Config (.env) : HA_MODE=${ha_mode} | HA_ROLE=${ha_role}"

if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-central'; then
  healthz="$(docker exec smoker-central wget -qO- http://127.0.0.1:8080/healthz 2>/dev/null || echo 'unreachable')"
  readyz="$(docker exec smoker-central sh -c 'wget -qO- http://127.0.0.1:8080/readyz 2>/dev/null || echo "HTTP_503_OR_ERR"' || true)"
  echo "Central       : /healthz=${healthz} | /readyz=${readyz}"
else
  echo "Central       : NOT RUNNING"
fi

if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-db'; then
  in_rec="$(docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -tAc "SELECT pg_is_in_recovery();" 2>/dev/null | tr -d '[:space:]' || echo 'error')"
  if [[ "$in_rec" == "f" ]]; then
    echo "TimescaleDB   : PRIMARY (writable)"
    echo ""
    echo "--- Active Replicas (pg_stat_replication) ---"
    docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -c \
      "SELECT application_name, client_addr, state, sync_state, pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn) AS replay_lag_bytes FROM pg_stat_replication;" 2>/dev/null || true
    echo "--- Replication Slots ---"
    docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -c \
      "SELECT slot_name, active, restart_lsn, safe_wal_size FROM pg_replication_slots;" 2>/dev/null || true
  elif [[ "$in_rec" == "t" ]]; then
    echo "TimescaleDB   : STANDBY (read-only hot standby)"
    docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -c \
      "SELECT status, sender_host, sender_port, slot_name, last_msg_receipt_time FROM pg_stat_wal_receiver;" 2>/dev/null || true
    docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -c \
      "SELECT pg_last_wal_receive_lsn() AS receive_lsn, pg_last_wal_replay_lsn() AS replay_lsn, pg_last_xact_replay_timestamp() AS last_replay_at, round(EXTRACT(EPOCH FROM (now() - pg_last_xact_replay_timestamp()))::numeric, 2) AS replay_age_sec;" 2>/dev/null || true
  else
    echo "TimescaleDB   : UNKNOWN (${in_rec})"
  fi
else
  echo "TimescaleDB   : NOT RUNNING"
fi
echo "=========================================================="
