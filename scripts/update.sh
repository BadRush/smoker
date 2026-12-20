#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

ORIG_ARGS=("$@")

ROLE="auto"
BRANCH=""
SKIP_PULL="false"
STASH_LOCAL="false"
DO_BACKUP="true"
BACKUP_KEEP="5"
NO_CACHE="false"
DO_PRUNE="true"
SERVICES_CSV=""
INSTANCE_FILTER=""
DRY_RUN="false"

usage() {
  cat <<'EOF'
Smoker Update Script (Central Server & Remote Probe)

Usage:
  ./scripts/update.sh [options]

Options:
  --role auto|central|probe|all   Target deployment role (default: auto via .env / .probe*.env)
  --branch BRANCH                 Git branch to pull (default: current active branch)
  --skip-pull                     Skip 'git pull --ff-only' and rebuild from local files only
  --stash                         Auto-stash dirty tracked files before 'git pull --ff-only'
  --no-backup                     Skip pre-update TimescaleDB pg_dump backup (Central)
  --backup-keep N                 Number of backups/*.sql.gz files to retain (default: 5)
  --services s1,s2,...            Comma-separated Central services to rebuild/restart (e.g. central,web)
  --instance NAME                 Update only a single named Remote Probe instance (e.g. pub1 or default)
  --no-cache                      Pass --no-cache to 'docker compose build'
  --no-prune                      Skip 'docker image prune -f' after successful update
  --dry-run                       Show planned actions without modifying git, backups, or containers
  -h, --help                      Show this help message

Examples:
  ./scripts/update.sh                              # Auto-detect role, backup DB, pull, rebuild & verify
  ./scripts/update.sh --services central,web       # Fast update of backend API + frontend only
  ./scripts/update.sh --role probe                 # Update all Remote Probe container instances on host
  ./scripts/update.sh --role probe --instance pub1 # Update only .probe.pub1.env instance
  ./scripts/update.sh --stash --no-cache           # Stash local edits, pull, and clean-rebuild
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --role) ROLE="${2:-}"; shift 2 ;;
    --branch) BRANCH="${2:-}"; shift 2 ;;
    --skip-pull) SKIP_PULL="true"; shift ;;
    --stash) STASH_LOCAL="true"; shift ;;
    --no-backup) DO_BACKUP="false"; shift ;;
    --backup-keep) BACKUP_KEEP="${2:-}"; shift 2 ;;
    --services) SERVICES_CSV="${2:-}"; shift 2 ;;
    --instance) INSTANCE_FILTER="${2:-}"; shift 2 ;;
    --no-cache) NO_CACHE="true"; shift ;;
    --no-prune) DO_PRUNE="false"; shift ;;
    --dry-run) DRY_RUN="true"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

log_info() { printf '\033[1;32m[smoker-update]\033[0m %s\n' "$*"; }
log_warn() { printf '\033[1;33m[warn]\033[0m %s\n' "$*"; }
log_err()  { printf '\033[1;31m[error]\033[0m %s\n' "$*" >&2; }

if ! [[ "$BACKUP_KEEP" =~ ^[0-9]+$ ]] || [[ "$BACKUP_KEEP" -lt 1 ]]; then
  log_err "--backup-keep must be a positive integer (got: '$BACKUP_KEEP')"
  exit 1
fi

case "$ROLE" in
  auto|central|probe|all) ;;
  *) log_err "Invalid --role '$ROLE' (expected auto|central|probe|all)"; exit 1 ;;
esac

check_docker() {
  if ! command -v docker >/dev/null 2>&1; then
    log_err "Docker is not installed."
    exit 1
  fi
  if ! docker compose version >/dev/null 2>&1; then
    log_err "Docker Compose v2 ('docker compose') is required."
    exit 1
  fi
}

read_env_var() {
  local file="$1"
  local key="$2"
  local val=""
  if [[ -f "$file" ]]; then
    val="$(grep -E "^${key}=" "$file" | head -n1 | cut -d'=' -f2- | tr -d '\r' || true)"
    if [[ ( "$val" == \"*\" && "$val" == *\" ) || ( "$val" == \'*\' && "$val" == *\' ) ]]; then
      val="${val:1:${#val}-2}"
    fi
  fi
  printf '%s' "$val"
}

is_bundled_redis_url() {
  local u="$1"
  [[ -n "$u" && "$u" =~ ^rediss?://([^@]+@)?(redis|smoker-redis)(:|/|$) ]]
}

is_buildable_central_service() {
  case "$1" in
    gateway|central|probe-local|probe-standby|web) return 0 ;;
    *) return 1 ;;
  esac
}

list_probe_env_files() {
  local -a files=()
  local f base inst
  if [[ -n "$INSTANCE_FILTER" ]]; then
    inst="$(echo "$INSTANCE_FILTER" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')"
    if [[ "$inst" == "default" ]]; then
      [[ -f "${ROOT_DIR}/.probe.env" ]] && echo "${ROOT_DIR}/.probe.env"
      return
    fi
    [[ -f "${ROOT_DIR}/.probe.${inst}.env" ]] && echo "${ROOT_DIR}/.probe.${inst}.env"
    return
  fi

  if [[ -f "${ROOT_DIR}/.probe.env" ]]; then
    files+=("${ROOT_DIR}/.probe.env")
  fi
  shopt -s nullglob
  for f in "${ROOT_DIR}"/.probe.*.env; do
    base="$(basename "$f")"
    if [[ "$base" == *.bak || "$base" == *.bak.* ]]; then
      continue
    fi
    files+=("$f")
  done
  shopt -u nullglob
  if [[ ${#files[@]} -gt 0 ]]; then
    printf '%s\n' "${files[@]}"
  fi
}

prune_env_backups() {
  local base_file="$1"
  local -a matches=()
  local f old_files old_file
  shopt -s nullglob
  for f in "${base_file}.bak."*; do
    matches+=("$f")
  done
  shopt -u nullglob
  if [[ ${#matches[@]} -le "$BACKUP_KEEP" ]]; then
    return
  fi
  old_files="$(ls -1t "${matches[@]}" 2>/dev/null | tail -n +"$((BACKUP_KEEP + 1))" || true)"
  if [[ -n "$old_files" ]]; then
    while IFS= read -r old_file; do
      [[ -n "$old_file" ]] && rm -f "$old_file"
    done <<< "$old_files"
  fi
}

backup_env_files() {
  local ts="$1"
  if [[ -f "${ROOT_DIR}/.env" ]]; then
    if [[ "$DRY_RUN" == "true" ]]; then
      log_info "[dry-run] Would back up .env -> .env.bak.${ts} (keep latest ${BACKUP_KEEP})"
    else
      (umask 077 && cp "${ROOT_DIR}/.env" "${ROOT_DIR}/.env.bak.${ts}")
      chmod 600 "${ROOT_DIR}/.env.bak.${ts}"
      log_info "Backed up .env -> .env.bak.${ts}"
      prune_env_backups "${ROOT_DIR}/.env"
    fi
  fi
  local pfile pbase
  while IFS= read -r pfile; do
    [[ -z "$pfile" ]] && continue
    pbase="$(basename "$pfile")"
    if [[ "$DRY_RUN" == "true" ]]; then
      log_info "[dry-run] Would back up ${pbase} -> ${pbase}.bak.${ts} (keep latest ${BACKUP_KEEP})"
    else
      (umask 077 && cp "$pfile" "${pfile}.bak.${ts}")
      chmod 600 "${pfile}.bak.${ts}"
      log_info "Backed up ${pbase} -> ${pbase}.bak.${ts}"
      prune_env_backups "${pfile}"
    fi
  done < <(list_probe_env_files)
}

detect_roles() {
  if [[ "$ROLE" != "auto" ]]; then
    case "$ROLE" in
      central|probe|all) echo "$ROLE"; return ;;
      *) log_err "Invalid --role '$ROLE' (expected auto|central|probe|all)"; exit 1 ;;
    esac
  fi

  local has_central="false"
  local has_probe="false"
  if [[ -f "${ROOT_DIR}/.env" ]] || docker ps -a --format '{{.Names}}' 2>/dev/null | awk '/^smoker-(central|db|web|gateway)$/ { found=1 } END { exit !found }'; then
    has_central="true"
  fi
  # Standalone remote probes require .probe.env / .probe.<instance>.env.
  # Only fall back to container-name detection (excluding built-in smoker-probe-local) when this host is not a Central server,
  # so leftover/unrelated smoker-probe* containers on a Master server never cause auto-detect to fail in update_probe.
  if [[ -n "$(list_probe_env_files)" ]]; then
    has_probe="true"
  elif [[ "$has_central" != "true" ]] && docker ps -a --format '{{.Names}}' 2>/dev/null | awk '/^smoker-probe($|-)/ && $0 != "smoker-probe-local" && $0 != "smoker-probe-standby" { found=1 } END { exit !found }'; then
    has_probe="true"
  fi

  if [[ "$has_central" == "true" && "$has_probe" == "true" ]]; then
    echo "all"
  elif [[ "$has_probe" == "true" ]]; then
    echo "probe"
  elif [[ "$has_central" == "true" ]]; then
    echo "central"
  else
    log_err "Could not auto-detect Smoker installation (.env or .probe*.env not found). Pass --role central|probe or run ./scripts/setup.sh first."
    exit 1
  fi
}

git_cmd() {
  git -c safe.directory="${ROOT_DIR}" "$@"
}

pull_updates() {
  local ts="$1"
  if [[ "$SKIP_PULL" == "true" ]]; then
    log_info "Skipping git pull (--skip-pull enabled)."
    return
  fi
  if [[ ! -d "${ROOT_DIR}/.git" ]]; then
    log_warn "No .git repository directory found; skipping git pull and using local workspace."
    return
  fi

  local active_branch="$BRANCH"
  if [[ -z "$active_branch" ]]; then
    active_branch="$(git_cmd rev-parse --abbrev-ref HEAD)"
    if [[ "$active_branch" == "HEAD" ]]; then
      log_err "Repository is in detached HEAD state. Pass --branch <branch> or --skip-pull."
      exit 1
    fi
  fi

  local dirty_content dirty_tracked
  dirty_content="$(git_cmd -c core.fileMode=false status --porcelain --untracked-files=no)"
  if [[ -n "$dirty_content" ]]; then
    if [[ "$STASH_LOCAL" == "true" ]]; then
      if [[ "$DRY_RUN" == "true" ]]; then
        log_info "[dry-run] Would stash dirty tracked files before pulling '$active_branch'."
      else
        git_cmd stash push -m "smoker-update-${ts}" >/dev/null
        log_warn "Stashed local tracked changes as 'smoker-update-${ts}' (inspect with 'git stash list')."
      fi
    else
      log_err "Tracked files have uncommitted local modifications:"
      echo "$dirty_content" >&2
      log_err "Commit/discard changes or re-run with --stash or --skip-pull."
      exit 1
    fi
  else
    dirty_tracked="$(git_cmd status --porcelain --untracked-files=no)"
    if [[ -n "$dirty_tracked" ]]; then
      if [[ "$DRY_RUN" == "true" ]]; then
        log_info "[dry-run] Would normalize filemode-only changes on tracked files before pulling '$active_branch'."
      else
        log_warn "Detected filemode-only changes in tracked files; normalizing permissions before pull..."
        git_cmd checkout -- .
      fi
    fi
  fi

  local old_sha new_sha
  old_sha="$(git_cmd rev-parse --short HEAD)"
  if [[ "$DRY_RUN" == "true" ]]; then
    log_info "[dry-run] Would run: git fetch origin '${active_branch}' && git pull --ff-only origin '${active_branch}'"
    return
  fi

  log_info "Fetching and fast-forwarding '${active_branch}' from origin..."
  git_cmd fetch origin "${active_branch}"
  if ! git_cmd pull --ff-only origin "${active_branch}"; then
    log_err "Fast-forward pull failed (local branch diverged from origin/${active_branch}). Resolve manually or use --skip-pull."
    exit 1
  fi
  new_sha="$(git_cmd rev-parse --short HEAD)"

  if [[ "$old_sha" == "$new_sha" ]]; then
    log_info "Repository already at latest commit (${new_sha})."
  else
    log_info "Updated ${old_sha} -> ${new_sha}:"
    git_cmd --no-pager log --oneline -n 10 "${old_sha}..${new_sha}" || true
  fi

  local sh_file
  for sh_file in "${ROOT_DIR}/scripts/"*.sh; do
    if [[ -f "$sh_file" && ! -x "$sh_file" ]]; then
      chmod +x "$sh_file" 2>/dev/null || true
    fi
  done

  if [[ "$old_sha" != "$new_sha" && "${SMOKER_UPDATE_REEXECED:-0}" != "1" ]]; then
    if [[ -n "$(git_cmd diff --name-only "$old_sha" "$new_sha" -- "scripts/update.sh" 2>/dev/null || true)" ]]; then
      log_info "scripts/update.sh was updated (${old_sha} -> ${new_sha}); re-executing with the new version..."
      exec env SMOKER_UPDATE_REEXECED=1 "${ROOT_DIR}/scripts/update.sh" --skip-pull ${ORIG_ARGS[@]+"${ORIG_ARGS[@]}"}
    fi
  fi
}

backup_central_db() {
  local ts="$1"
  if [[ "$DO_BACKUP" != "true" ]]; then
    log_info "Skipping pre-update database backup (--no-backup enabled)."
    return
  fi
  if ! docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-db'; then
    log_warn "Container 'smoker-db' is not running; skipping pg_dump backup."
    return
  fi

  local pg_db pg_user backup_dir backup_file in_rec
  pg_db="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_DB")"; pg_db="${pg_db:-smoker}"
  pg_user="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_USER")"; pg_user="${pg_user:-smoker}"
  in_rec="$(docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -tAc "SELECT pg_is_in_recovery();" 2>/dev/null | tr -d '[:space:]' || true)"
  if [[ "$in_rec" == "t" ]]; then
    log_info "smoker-db is in HA Standby recovery; skipping pre-update pg_dump (run backups on Primary)."
    return
  fi
  backup_dir="${ROOT_DIR}/backups"
  backup_file="${backup_dir}/smoker-pre-update-${ts}.sql.gz"

  if [[ "$DRY_RUN" == "true" ]]; then
    log_info "[dry-run] Would dump TimescaleDB (${pg_db}) -> ${backup_file} (keep latest ${BACKUP_KEEP})"
    return
  fi

  mkdir -p "${backup_dir}"
  chmod 700 "${backup_dir}"
  local backup_tmp="${backup_file}.tmp"
  log_info "Backing up TimescaleDB (${pg_db}) to ${backup_file}..."
  if ! (umask 077 && docker exec smoker-db pg_dump -U "${pg_user}" -d "${pg_db}" --no-owner --no-acl | gzip -c > "${backup_tmp}"); then
    rm -f "${backup_tmp}"
    log_err "Database backup failed; aborting update before restarting Central."
    exit 1
  fi
  if [[ ! -s "${backup_tmp}" ]] || ! gzip -t "${backup_tmp}" >/dev/null 2>&1; then
    rm -f "${backup_tmp}"
    log_err "Generated backup archive failed integrity verification."
    exit 1
  fi
  chmod 600 "${backup_tmp}"
  mv -f "${backup_tmp}" "${backup_file}"
  log_info "Database backup verified ($(du -h "${backup_file}" | awk '{print $1}'))."

  # Enforce retention count across smoker-pre-update-*.sql.gz
  local old_backups
  old_backups="$(ls -1t "${backup_dir}"/smoker-pre-update-*.sql.gz 2>/dev/null | tail -n +"$((BACKUP_KEEP + 1))" || true)"
  if [[ -n "$old_backups" ]]; then
    while IFS= read -r old_file; do
      [[ -n "$old_file" ]] && rm -f "$old_file"
    done <<< "$old_backups"
    log_info "Pruned older DB backups (retained latest ${BACKUP_KEEP})."
  fi
}

sync_proxy_and_profile() {
  local access_mode domain app_port template_file vhost_out tmp_out
  access_mode="$(read_env_var "${ROOT_DIR}/.env" "EXTERNAL_ACCESS_MODE")"
  domain="$(read_env_var "${ROOT_DIR}/.env" "DOMAIN")"; domain="${domain:-localhost}"
  app_port="$(read_env_var "${ROOT_DIR}/.env" "APP_PORT")"; app_port="${app_port:-8080}"

  if [[ "$access_mode" == "nginx" && -n "$domain" && "$domain" != "localhost" ]]; then
    if [[ "$domain" == *".."* ]] || ! [[ "$domain" =~ ^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$ ]]; then
      log_warn "Skipping Nginx vhost refresh due to invalid DOMAIN '${domain}' in .env."
      return
    fi
    template_file="${ROOT_DIR}/deploy/nginx/external-proxy.conf.template"
    vhost_out="${ROOT_DIR}/deploy/nginx/generated-${domain}.conf"
    if [[ -f "$template_file" ]]; then
      if [[ "$DRY_RUN" == "true" ]]; then
        log_info "[dry-run] Would re-render Nginx vhost template -> ${vhost_out}"
      else
        tmp_out="$(mktemp)"
        sed -e "s|__DOMAIN__|${domain}|g" \
            -e "s|__UPSTREAM_ADDR__|127.0.0.1:${app_port}|g" \
            "$template_file" > "$tmp_out"
        if [[ -f "$vhost_out" ]] && cmp -s "$tmp_out" "$vhost_out"; then
          rm -f "$tmp_out"
        else
          mv "$tmp_out" "$vhost_out"
          chmod 644 "$vhost_out"
          log_warn "Updated ${vhost_out} — re-copy and reload host Nginx if needed:"
          log_warn "  sudo cp \"${vhost_out}\" /etc/nginx/sites-available/smoker.conf && sudo nginx -t && sudo systemctl reload nginx"
        fi
      fi
    fi
  fi
}

wait_central_healthy() {
  local expect_standby="${1:-false}"
  if [[ "$expect_standby" == "true" ]]; then
    log_info "Waiting for Standby Central /healthz (role=standby), Web, and Gateway healthchecks..."
    local healthy="false"
    local hbody=""
    for _ in $(seq 1 45); do
      if hbody="$(docker exec smoker-central wget -qO- http://127.0.0.1:8080/healthz 2>/dev/null)" && [[ -n "$hbody" ]]; then
        healthy="true"
        break
      fi
      sleep 2
    done
    if [[ "$healthy" != "true" ]]; then
      log_err "Standby smoker-central failed /healthz within 90s; check 'docker compose logs central'."
      exit 1
    fi
  else
    log_info "Waiting for Central /readyz, Web, and Gateway healthchecks..."
    local ready="false"
    for _ in $(seq 1 45); do
      if docker exec smoker-central wget -qO- http://127.0.0.1:8080/readyz >/dev/null 2>&1; then
        ready="true"
        break
      fi
      sleep 2
    done
    if [[ "$ready" != "true" ]]; then
      log_err "smoker-central failed /readyz within 90s; check 'docker compose logs central'."
      exit 1
    fi
  fi

  local web_health="unknown"
  for _ in $(seq 1 30); do
    web_health="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' smoker-web 2>/dev/null || echo "missing")"
    if [[ "$web_health" == "healthy" || "$web_health" == "running" ]]; then
      break
    fi
    sleep 2
  done
  if [[ "$web_health" != "healthy" && "$web_health" != "running" ]]; then
    log_err "smoker-web status is '${web_health}'; check 'docker compose logs web'."
    exit 1
  fi

  local central_label="/readyz"
  if [[ "$expect_standby" == "true" ]]; then
    central_label="/healthz (standby)"
  fi

  if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-gateway'; then
    local gw_health="unknown"
    for _ in $(seq 1 20); do
      gw_health="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' smoker-gateway 2>/dev/null || echo "missing")"
      if [[ "$gw_health" == "healthy" || "$gw_health" == "running" ]]; then
        break
      fi
      sleep 2
    done
    if [[ "$gw_health" != "healthy" && "$gw_health" != "running" ]]; then
      log_err "smoker-gateway status is '${gw_health}'; check 'docker compose logs gateway'."
      exit 1
    fi
    log_info "Central (${central_label}), Web (${web_health}), and Gateway (${gw_health}) are healthy."
  else
    log_info "Central (${central_label}) and Web (${web_health}) are healthy."
  fi

  if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-redis'; then
    local redis_health="unknown"
    for _ in $(seq 1 15); do
      redis_health="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' smoker-redis 2>/dev/null || echo "missing")"
      if [[ "$redis_health" == "healthy" || "$redis_health" == "running" ]]; then
        break
      fi
      sleep 2
    done
    if [[ "$redis_health" != "healthy" && "$redis_health" != "running" ]]; then
      log_warn "smoker-redis status is '${redis_health}' (Central will fall back to in-memory cache); check 'docker compose logs redis'."
    else
      log_info "Redis cache profile (${redis_health}) verified."
    fi
  fi
}

update_central() {
  local ts="$1"
  local access_mode public_ports ha_mode ha_role ha_disable_lp standby_probe_tok
  access_mode="$(read_env_var "${ROOT_DIR}/.env" "EXTERNAL_ACCESS_MODE")"
  public_ports="$(read_env_var "${ROOT_DIR}/.env" "GATEWAY_PUBLIC_PORTS_ENABLED")"
  ha_mode="$(read_env_var "${ROOT_DIR}/.env" "HA_MODE")"
  ha_role="$(read_env_var "${ROOT_DIR}/.env" "HA_ROLE")"
  ha_disable_lp="$(read_env_var "${ROOT_DIR}/.env" "HA_DISABLE_LOCAL_PROBE")"
  standby_probe_tok="$(read_env_var "${ROOT_DIR}/.env" "STANDBY_PROBE_TOKEN")"

  local -a compose_files=(-f "${ROOT_DIR}/docker-compose.yml")
  if [[ -f "${ROOT_DIR}/docker-compose.override.yml" ]]; then
    compose_files+=(-f "${ROOT_DIR}/docker-compose.override.yml")
  fi
  local -a profile_args=()
  local had_legacy_caddy="false"
  if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-caddy'; then
    had_legacy_caddy="true"
  fi

  local gateway_has_public_ports="false"
  if docker port smoker-gateway 443/tcp >/dev/null 2>&1 || docker port smoker-gateway 80/tcp >/dev/null 2>&1; then
    gateway_has_public_ports="true"
  elif docker inspect --format '{{json .HostConfig.PortBindings}}' smoker-gateway 2>/dev/null | grep -qE '"(80|443)/tcp"'; then
    gateway_has_public_ports="true"
  fi

  local db_ingress_mode=""
  local db_in_recovery=""
  if docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-db'; then
    local pg_db pg_user
    pg_db="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_DB")"; pg_db="${pg_db:-smoker}"
    pg_user="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_USER")"; pg_user="${pg_user:-smoker}"
    db_ingress_mode="$(docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -tAc "SELECT ingress_mode FROM ingress_settings WHERE id = 1;" 2>/dev/null | tr -d '[:space:]' || true)"
    db_in_recovery="$(docker exec smoker-db psql -U "${pg_user}" -d "${pg_db}" -tAc "SELECT pg_is_in_recovery();" 2>/dev/null | tr -d '[:space:]' || true)"
  fi

  local redis_url
  redis_url="$(read_env_var "${ROOT_DIR}/.env" "REDIS_URL")"

  local using_standby_overlay="false"
  local expect_standby_health="false"
  local has_standby_probe="false"
  if [[ "$ha_mode" == "active_passive" || "$ha_role" == "primary" || "$ha_role" == "standby" || "$db_in_recovery" == "t" ]]; then
    if [[ "$db_in_recovery" == "t" ]] || [[ "$ha_role" == "standby" && "$db_in_recovery" != "f" ]]; then
      expect_standby_health="true"
    fi
    if [[ "$ha_role" == "standby" || "$ha_disable_lp" == "true" || "$db_in_recovery" == "t" ]]; then
      compose_files+=(-f "${ROOT_DIR}/docker-compose.ha-standby.yml")
      using_standby_overlay="true"
      log_info "HA Active-Passive mode detected (using docker-compose.ha-standby.yml, standby=${expect_standby_health})."
      if [[ -n "$standby_probe_tok" ]] || docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-probe-standby'; then
        profile_args+=(--profile standby-probe)
        has_standby_probe="true"
        log_info "Facility-B Standby Probe profile detected (--profile standby-probe)."
      fi
    else
      compose_files+=(-f "${ROOT_DIR}/docker-compose.ha-primary.yml")
      log_info "HA Active-Passive Primary mode detected (using docker-compose.ha-primary.yml)."
    fi
  fi

  if [[ "$access_mode" == "tunnel" || "$db_ingress_mode" == "tunnel" ]] || docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-cloudflared'; then
    if [[ "$expect_standby_health" == "true" ]]; then
      log_info "HA Standby detected: keeping smoker-cloudflared stopped so Cloudflare routes exclusively to Primary."
    else
      profile_args+=(--profile tunnel)
    fi
  fi
  if is_bundled_redis_url "$redis_url" || docker ps --format '{{.Names}}' 2>/dev/null | grep -qx 'smoker-redis'; then
    profile_args+=(--profile redis)
    log_info "Opt-in Redis cache profile detected (--profile redis)."
  fi
  if [[ "$access_mode" == "domain" || "$access_mode" == "embedded_tls" || "$access_mode" == "tls" || "$public_ports" == "true" || "$had_legacy_caddy" == "true" || "$db_ingress_mode" == "embedded_tls" ]] || [[ "$gateway_has_public_ports" == "true" && -z "$db_ingress_mode" ]]; then
    compose_files+=(-f "${ROOT_DIR}/docker-compose.domain.yml")
    log_info "Embedded Domain mode detected (using docker-compose.domain.yml for host ports 80/443)."
  fi

  local -a build_flags=()
  if [[ "$NO_CACHE" == "true" ]]; then
    build_flags=(--no-cache)
  fi

  local -a target_services=()
  if [[ -n "$SERVICES_CSV" ]]; then
    local raw_svc clean_svc
    IFS=',' read -r -a raw_svcs <<< "$SERVICES_CSV"
    for raw_svc in "${raw_svcs[@]}"; do
      clean_svc="$(echo "$raw_svc" | tr -d '[:space:]')"
      [[ -n "$clean_svc" ]] && target_services+=("$clean_svc")
      if [[ "$clean_svc" == "redis" ]] && [[ " ${profile_args[*]:-} " != *" --profile redis "* ]]; then
        profile_args+=(--profile redis)
      elif [[ "$clean_svc" == "cloudflared" ]] && [[ " ${profile_args[*]:-} " != *" --profile tunnel "* ]]; then
        profile_args+=(--profile tunnel)
      elif [[ "$clean_svc" == "probe-standby" ]] && [[ " ${profile_args[*]:-} " != *" --profile standby-probe "* ]]; then
        profile_args+=(--profile standby-probe)
      fi
    done
  fi

  backup_central_db "$ts"
  sync_proxy_and_profile
  pre_build_cleanup

  local -a build_order=()
  if [[ ${#target_services[@]} -gt 0 ]]; then
    local ts_svc
    for ts_svc in "${target_services[@]}"; do
      if is_buildable_central_service "$ts_svc"; then
        build_order+=("$ts_svc")
      else
        log_info "Service '${ts_svc}' uses a pre-built image (skipping docker compose build)."
      fi
    done
  else
    if [[ "$using_standby_overlay" == "true" ]]; then
      build_order=(gateway central web)
      if [[ "$has_standby_probe" == "true" ]]; then
        build_order+=(probe-standby)
      fi
    else
      build_order=(gateway central probe-local web)
    fi
  fi

  if [[ "$DRY_RUN" == "true" ]]; then
    if [[ ${#build_order[@]} -gt 0 ]]; then
      log_info "[dry-run] Would build sequentially (COMPOSE_BAKE=false): ${build_order[*]}"
    else
      log_info "[dry-run] No local build required for selected service(s): ${target_services[*]}"
    fi
    log_info "[dry-run] Would run: docker compose ${compose_files[*]} ${profile_args[*]:-} up -d --no-build ${target_services[*]:-}"
    return
  fi

  if [[ "$had_legacy_caddy" == "true" ]]; then
    log_info "Removing legacy smoker-caddy container (replaced by unified Caddy smoker-gateway)..."
    docker rm -f smoker-caddy >/dev/null 2>&1 || true
  fi

  export COMPOSE_BAKE=false
  local svc
  for svc in ${build_order[@]+"${build_order[@]}"}; do
    log_info "Building service '${svc}' sequentially..."
    docker compose "${compose_files[@]}" ${profile_args[@]+"${profile_args[@]}"} build ${build_flags[@]+"${build_flags[@]}"} "$svc"
    if [[ "$DO_PRUNE" == "true" ]]; then
      docker image prune -f >/dev/null 2>&1 || true
    fi
  done

  log_info "Updating and starting Central containers..."
  docker compose "${compose_files[@]}" ${profile_args[@]+"${profile_args[@]}"} up -d --no-build ${target_services[@]+"${target_services[@]}"}

  wait_central_healthy "$expect_standby_health"
}

update_probe() {
  local -a probe_files=()
  local pfile
  while IFS= read -r pfile; do
    [[ -n "$pfile" ]] && probe_files+=("$pfile")
  done < <(list_probe_env_files)

  if [[ ${#probe_files[@]} -eq 0 ]]; then
    if [[ -n "$INSTANCE_FILTER" ]]; then
      log_err "No env file found for probe instance '${INSTANCE_FILTER}'."
    else
      log_err "Missing .probe.env (or .probe.<instance>.env) for Remote Probe role. Run './scripts/setup.sh --role probe' first."
    fi
    exit 1
  fi

  local -a build_flags=()
  if [[ "$NO_CACHE" == "true" ]]; then
    build_flags=(--no-cache)
  fi

  pre_build_cleanup

  if [[ "$DRY_RUN" == "true" ]]; then
    log_info "[dry-run] Would build shared smoker-probe:latest image and restart ${#probe_files[@]} instance(s): ${probe_files[*]}"
    return
  fi

  export COMPOSE_BAKE=false
  log_info "Building shared Remote Probe image (smoker-probe:latest)..."
  docker compose -f "${ROOT_DIR}/deploy/docker/probe-agent.compose.yml" --env-file "${probe_files[0]}" build ${build_flags[@]+"${build_flags[@]}"}

  local pbase inst_name cname macvlan_net compose_file
  for pfile in "${probe_files[@]}"; do
    pbase="$(basename "$pfile")"
    cname="$(read_env_var "$pfile" "PROBE_CONTAINER_NAME")"
    macvlan_net="$(read_env_var "$pfile" "PROBE_MACVLAN_NET")"

    local -a project_args=()
    if [[ "$pbase" =~ ^\.probe\.(.+)\.env$ ]]; then
      inst_name="${BASH_REMATCH[1]}"
      cname="${cname:-smoker-probe-${inst_name}}"
      project_args=(-p "smoker-probe-${inst_name}")
    else
      cname="${cname:-smoker-probe}"
    fi

    if [[ -n "$macvlan_net" ]]; then
      compose_file="${ROOT_DIR}/deploy/docker/probe-macvlan.compose.yml"
    else
      compose_file="${ROOT_DIR}/deploy/docker/probe-agent.compose.yml"
    fi

    log_info "Restarting '${cname}' (${pbase}, preserving SQLite WAL buffer)..."
    docker compose ${project_args[@]+"${project_args[@]}"} -f "$compose_file" --env-file "$pfile" up -d --no-build
    sleep 2
    docker logs --tail=5 "$cname" || true
  done
}

get_free_mb() {
  local target_dir="/var/lib/docker"
  if [[ ! -d "$target_dir" ]]; then
    target_dir="${ROOT_DIR}"
  fi
  df -Pm "$target_dir" 2>/dev/null | awk 'NR==2 {print $4}' || echo "0"
}

pre_build_cleanup() {
  if [[ "$DRY_RUN" == "true" ]]; then
    log_info "[dry-run] Would check free disk space and prune stale Docker images/cache before building."
    return
  fi

  local free_mb
  free_mb="$(get_free_mb)"
  log_info "Available disk before build: ${free_mb} MB"

  if [[ "$DO_PRUNE" == "true" ]]; then
    log_info "Pruning dangling images & old build cache before building..."
    docker image prune -f >/dev/null 2>&1 || true
    docker builder prune -f --filter "until=1h" >/dev/null 2>&1 || true
    free_mb="$(get_free_mb)"
    if [[ "$free_mb" =~ ^[0-9]+$ ]] && [[ "$free_mb" -lt 2560 ]]; then
      log_warn "Free disk tight (${free_mb} MB < 2560 MB); clearing unused BuildKit cache (docker builder prune -af)..."
      docker builder prune -af >/dev/null 2>&1 || true
      free_mb="$(get_free_mb)"
    fi
    log_info "Available disk after pre-clean: ${free_mb} MB"
  fi

  if [[ "$free_mb" =~ ^[0-9]+$ ]] && [[ "$free_mb" -lt 1024 ]]; then
    log_err "Insufficient disk space (${free_mb} MB free; require >= 1024 MB to build containers)."
    df -h || true
    docker system df || true
    exit 1
  fi
}

prune_images() {
  if [[ "$DO_PRUNE" != "true" ]]; then
    log_info "Skipping dangling image prune (--no-prune enabled)."
    return
  fi
  if [[ "$DRY_RUN" == "true" ]]; then
    log_info "[dry-run] Would run: docker image prune -f && docker builder prune -f --filter until=1h"
    return
  fi
  log_info "Cleaning up dangling Docker images and expired build cache..."
  docker image prune -f >/dev/null 2>&1 || true
  docker builder prune -f --filter "until=1h" >/dev/null 2>&1 || true
}

main() {
  local ts detected_role
  ts="$(date -u +"%Y%m%d-%H%M%S")"

  check_docker

  if [[ "${SMOKER_UPDATE_REEXECED:-0}" != "1" ]]; then
    backup_env_files "$ts"
  fi
  pull_updates "$ts"

  detected_role="$(detect_roles)"
  log_info "Detected deployment role: ${detected_role}"

  case "$detected_role" in
    central)
      update_central "$ts"
      ;;
    probe)
      update_probe
      ;;
    all)
      update_central "$ts"
      update_probe
      ;;
  esac

  prune_images

  echo ""
  echo "==================== SMOKER UPDATE COMPLETE ===================="
  echo "Role      : ${detected_role}"
  echo "Commit    : $(git_cmd rev-parse --short HEAD 2>/dev/null || echo 'non-git')"
  if [[ "$DRY_RUN" != "true" ]]; then
    docker ps --filter "name=smoker" --format "table {{.Names}}\t{{.Status}}"
  else
    echo "Status    : Dry run completed (no changes applied)"
  fi
  echo "================================================================"
}

main
