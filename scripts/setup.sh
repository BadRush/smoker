#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${ROOT_DIR}"

ROLE=""
ACCESS_MODE=""
BIND_ADDR=""
APP_PORT="8080"
LOCAL_GATEWAY_PORT="18080"
DOMAIN=""
ACME_EMAIL=""
TUNNEL_TOKEN=""
CENTRAL_URL=""
PROBE_TOKEN=""
PROBE_INSTANCE=""
SOURCE_IP=""
SOURCE_IP6=""
MACVLAN_NET=""
MACVLAN_IP=""
TLS_SKIP_VERIFY="false"
TV_ALLOW_UNAUTH="true"
ENABLE_REDIS="false"
WEBHOOK_ALLOW_CIDRS=""
LOCAL_PROBE_NAME="Local Central Probe"
LOCAL_PROBE_LOCATION="Central Host"
AUTO_YES="false"
DRY_RUN="false"

usage() {
  cat <<'EOF'
Smoker Multi-Topology Setup Script

Usage:
  ./scripts/setup.sh [options]

Roles:
  --role central|probe          Setup Central Server stack or standalone Remote Probe node

Central Server options:
  --access direct|domain|nginx|tunnel  Access topology:
                                  direct = Direct LAN / VPN / Routed IP (0.0.0.0:port)
                                  domain = Embedded Caddy 2 Auto-TLS on ports 80/443 (Strict Domain-Only)
                                  nginx  = Behind external Nginx / NPM / Traefik proxy
                                  tunnel = Built-in Cloudflare Zero Trust tunnel (--profile tunnel)
  --domain DOMAIN               Public or private domain name (e.g. smoker.example.com)
  --email EMAIL                 ACME notification email (for --access domain Let's Encrypt)
  --port PORT                   Host HTTP gateway port (default: 8080)
  --local-port PORT             Kernel-isolated loopback port for local probe & SSH recovery (default: 18080)
  --bind 127.0.0.1|0.0.0.0      Gateway bind IP (127.0.0.1 strict proxy/tunnel, 0.0.0.0 hybrid LAN/routed)
  --tunnel-token TOKEN          Cloudflare Zero Trust Tunnel token (for --access tunnel)
  --tv-unauth true|false        Allow unauthenticated read-only /tv wallboard (default: true)
  --redis                       Enable bundled ephemeral Redis cache (--profile redis)
  --webhook-allow-cidrs CIDRS   Optional comma-separated private CIDRs allowed for webhooks

Remote Probe Node options:
  --central-url URL             Central WebSocket URL:
                                  Cloudflared/Nginx: wss://smoker.example.com/ws/probe
                                  Routed LAN/VPN IP: ws://10.10.0.5:8080/ws/probe
  --probe-token TOKEN           One-time probe token from /probes UI
  --instance NAME               Optional instance slug for running multiple probes on 1 host
                                (e.g. pub1 -> .probe.pub1.env & container smoker-probe-pub1)
  --source-ip IP                Optional outbound source IPv4/IPv6 bind (e.g. 10.10.0.201 for 1:1 NAT)
  --source-ip6 IP               Optional outbound source IPv6 bind (when dual-stack with --source-ip)
  --macvlan-net NAME            Optional existing Docker macvlan network name (requires --macvlan-ip)
  --macvlan-ip IP               Static IPv4 address for this container inside --macvlan-net
  --tls-skip-verify             Set PROBE_TLS_INSECURE_SKIP_VERIFY=true (self-signed internal Nginx TLS)

General options:
  --dry-run                     Generate config files only without running docker compose up
  -y, --yes                     Non-interactive mode (accept defaults when unspecified)
  -h, --help                    Show this help message
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --role) ROLE="${2:-}"; shift 2 ;;
    --access) ACCESS_MODE="${2:-}"; shift 2 ;;
    --bind) BIND_ADDR="${2:-}"; shift 2 ;;
    --port) APP_PORT="${2:-}"; shift 2 ;;
    --local-port) LOCAL_GATEWAY_PORT="${2:-}"; shift 2 ;;
    --domain) DOMAIN="${2:-}"; shift 2 ;;
    --email) ACME_EMAIL="${2:-}"; shift 2 ;;
    --tunnel-token) TUNNEL_TOKEN="${2:-}"; shift 2 ;;
    --central-url) CENTRAL_URL="${2:-}"; shift 2 ;;
    --probe-token) PROBE_TOKEN="${2:-}"; shift 2 ;;
    --instance) PROBE_INSTANCE="${2:-}"; shift 2 ;;
    --source-ip) SOURCE_IP="${2:-}"; shift 2 ;;
    --source-ip6) SOURCE_IP6="${2:-}"; shift 2 ;;
    --macvlan-net) MACVLAN_NET="${2:-}"; shift 2 ;;
    --macvlan-ip) MACVLAN_IP="${2:-}"; shift 2 ;;
    --tls-skip-verify) TLS_SKIP_VERIFY="true"; shift ;;
    --tv-unauth) TV_ALLOW_UNAUTH="${2:-}"; shift 2 ;;
    --redis) ENABLE_REDIS="true"; shift ;;
    --webhook-allow-cidrs) WEBHOOK_ALLOW_CIDRS="${2:-}"; shift 2 ;;
    --dry-run) DRY_RUN="true"; shift ;;
    -y|--yes) AUTO_YES="true"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "Unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

log_info() { printf '\033[1;32m[smoker]\033[0m %s\n' "$*"; }
log_warn() { printf '\033[1;33m[warn]\033[0m %s\n' "$*"; }
log_err()  { printf '\033[1;31m[error]\033[0m %s\n' "$*" >&2; }

gen_secret() {
  local bytes="${1:-24}"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$bytes"
  else
    head -c "$bytes" /dev/urandom | od -An -tx1 | tr -d ' \n'
  fi
}

check_docker() {
  if ! command -v docker >/dev/null 2>&1; then
    log_err "Docker is not installed. Install Docker Engine + Compose plugin first."
    exit 1
  fi
  if ! docker compose version >/dev/null 2>&1; then
    log_err "Docker Compose v2 ('docker compose') is required."
    exit 1
  fi
}

detect_routed_ip() {
  local ip=""
  if command -v hostname >/dev/null 2>&1; then
    ip="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"
  fi
  if [[ -z "$ip" ]] && command -v ip >/dev/null 2>&1; then
    ip="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if ($i=="src") {print $(i+1); exit}}' || true)"
  fi
  echo "${ip:-YOUR_CENTRAL_IP}"
}

prompt_choice() {
  local prompt="$1"
  local default="$2"
  local val=""
  if [[ "$AUTO_YES" == "true" ]]; then
    echo "$default"
    return
  fi
  read -r -p "$prompt [$default]: " val
  echo "${val:-$default}"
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

validate_port() {
  local name="$1"
  local val="$2"
  if ! [[ "$val" =~ ^[0-9]+$ ]] || [[ "$val" -lt 1 || "$val" -gt 65535 ]]; then
    log_err "Invalid ${name} '${val}' (must be an integer 1..65535)"
    exit 1
  fi
}

validate_bool() {
  local name="$1"
  local val="$2"
  if [[ "$val" != "true" && "$val" != "false" ]]; then
    log_err "Invalid ${name} '${val}' (expected true|false)"
    exit 1
  fi
}

validate_domain() {
  local d="$1"
  if [[ -z "$d" ]]; then
    return
  fi
  if [[ "$d" == *".."* ]] || ! [[ "$d" =~ ^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$ ]]; then
    log_err "Invalid --domain '${d}' (use a valid hostname such as smoker.example.com)"
    exit 1
  fi
}

is_bundled_redis_url() {
  local u="$1"
  [[ -n "$u" && "$u" =~ ^rediss?://([^@]+@)?(redis|smoker-redis)(:|/|$) ]]
}

write_secret_file() {
  local dest="$1"
  local tmp
  tmp="$(umask 077 && mktemp "${dest}.tmp.XXXXXX")"
  cat > "$tmp"
  chmod 600 "$tmp"
  mv -f "$tmp" "$dest"
}

backup_secret_file() {
  local src="$1"
  local dest="$2"
  if [[ -f "$src" ]]; then
    (umask 077 && cp "$src" "$dest")
    chmod 600 "$dest"
  fi
}

render_nginx_vhost() {
  local domain="$1"
  local upstream="$2"
  validate_domain "$domain"
  local out_file="${ROOT_DIR}/deploy/nginx/generated-${domain}.conf"
  sed -e "s|__DOMAIN__|${domain}|g" \
      -e "s|__UPSTREAM_ADDR__|${upstream}|g" \
      "${ROOT_DIR}/deploy/nginx/external-proxy.conf.template" > "${out_file}"
  chmod 644 "${out_file}"
  echo "${out_file}"
}

setup_central() {
  validate_port "--port" "$APP_PORT"
  validate_port "--local-port" "$LOCAL_GATEWAY_PORT"
  validate_bool "--tv-unauth" "$TV_ALLOW_UNAUTH"

  if [[ -z "$ACCESS_MODE" ]]; then
    if [[ "$AUTO_YES" == "true" ]]; then
      ACCESS_MODE="direct"
    else
      echo ""
      echo "Select Central Server access scheme:"
      echo "  1) Direct / Routed LAN / VPN  (expose 0.0.0.0:${APP_PORT}, probes connect ws://<IP>:${APP_PORT}/ws/probe)"
      echo "  2) Embedded Domain + Auto-TLS (built-in Caddy 2 on ports 80/443, Strict Domain-Only)"
      echo "  3) External Reverse Proxy     (SSL domain -> external Nginx/NPM/Traefik -> Smoker gateway)"
      echo "  4) Cloudflared Tunnel         (Zero Trust outbound tunnel container --profile tunnel)"
      local pick
      pick="$(prompt_choice 'Enter choice (1/2/3/4)' '1')"
      case "$pick" in
        2|domain|embedded|embedded_tls|tls|caddy) ACCESS_MODE="domain" ;;
        3|nginx|external_proxy|proxy) ACCESS_MODE="nginx" ;;
        4|tunnel|cloudflared) ACCESS_MODE="tunnel" ;;
        *) ACCESS_MODE="direct" ;;
      esac
    fi
  fi

  case "$ACCESS_MODE" in
    domain|embedded|embedded_tls|tls|caddy) ACCESS_MODE="domain" ;;
    nginx|external_proxy|proxy) ACCESS_MODE="nginx" ;;
    direct|tunnel) ;;
    *) log_err "Invalid --access value: $ACCESS_MODE (expected direct|domain|nginx|tunnel)"; exit 1 ;;
  esac

  local public_ports_enabled="false"
  if [[ "$ACCESS_MODE" == "direct" ]]; then
    DOMAIN="${DOMAIN:-}"
    BIND_ADDR="${BIND_ADDR:-0.0.0.0}"
  else
    if [[ -z "$DOMAIN" ]]; then
      DOMAIN="$(prompt_choice 'Enter domain (e.g. smoker.example.com)' 'smoker.example.com')"
    fi
    validate_domain "$DOMAIN"
    if [[ "$ACCESS_MODE" == "domain" ]]; then
      public_ports_enabled="true"
      if [[ -z "$ACME_EMAIL" ]]; then
        ACME_EMAIL="$(read_env_var "${ROOT_DIR}/.env" "ACME_EMAIL")"
      fi
      if [[ -z "$ACME_EMAIL" && "$AUTO_YES" != "true" ]]; then
        ACME_EMAIL="$(prompt_choice 'ACME email for Let'\''s Encrypt alerts (optional)' '')"
      fi
    fi
    if [[ -z "$BIND_ADDR" ]]; then
      if [[ "$AUTO_YES" == "true" || "$ACCESS_MODE" == "domain" ]]; then
        BIND_ADDR="127.0.0.1"
      else
        echo ""
        echo "Select host port bind for ${APP_PORT}:"
        echo "  1) Strict (127.0.0.1:${APP_PORT}) - UI & Probes connect only via ${ACCESS_MODE}"
        echo "  2) Hybrid (0.0.0.0:${APP_PORT})   - Public via ${ACCESS_MODE}, PLUS internal LAN/VPN/Routed Probes & TV direct"
        local bpick
        bpick="$(prompt_choice 'Enter bind mode (1/2)' '2')"
        if [[ "$bpick" == "1" ]]; then
          BIND_ADDR="127.0.0.1"
        else
          BIND_ADDR="0.0.0.0"
        fi
      fi
    fi
  fi

  if [[ -z "$TUNNEL_TOKEN" ]]; then
    TUNNEL_TOKEN="$(read_env_var "${ROOT_DIR}/.env" "CLOUDFLARE_TUNNEL_TOKEN")"
  fi
  if [[ "$ACCESS_MODE" == "tunnel" && -z "$TUNNEL_TOKEN" ]]; then
    if [[ "$AUTO_YES" != "true" ]]; then
      read -r -s -p "Enter Cloudflare Zero Trust TUNNEL_TOKEN: " TUNNEL_TOKEN
      echo ""
    fi
    if [[ -z "$TUNNEL_TOKEN" && "$DRY_RUN" != "true" ]]; then
      log_err "CLOUDFLARE_TUNNEL_TOKEN is required for --access tunnel"
      exit 1
    fi
  fi

  # Preserve existing secrets & optional settings if .env already exists, otherwise generate fresh secure secrets
  local pg_db pg_user pg_pass admin_user admin_pass jwt_sec enc_key local_tok cookie_mode tv_kiosk_token public_base_url redis_url webhook_allow_cidrs
  pg_db="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_DB")"; pg_db="${pg_db:-smoker}"
  pg_user="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_USER")"; pg_user="${pg_user:-smoker}"
  pg_pass="$(read_env_var "${ROOT_DIR}/.env" "POSTGRES_PASSWORD")"
  admin_user="$(read_env_var "${ROOT_DIR}/.env" "ADMIN_USERNAME")"; admin_user="${admin_user:-admin}"
  admin_pass="$(read_env_var "${ROOT_DIR}/.env" "ADMIN_PASSWORD")"
  jwt_sec="$(read_env_var "${ROOT_DIR}/.env" "JWT_SECRET")"
  enc_key="$(read_env_var "${ROOT_DIR}/.env" "APP_ENCRYPTION_KEY")"
  local_tok="$(read_env_var "${ROOT_DIR}/.env" "LOCAL_PROBE_TOKEN")"
  cookie_mode="$(read_env_var "${ROOT_DIR}/.env" "COOKIE_SECURE")"; cookie_mode="${cookie_mode:-auto}"
  tv_kiosk_token="$(read_env_var "${ROOT_DIR}/.env" "NOC_TV_KIOSK_TOKEN")"
  public_base_url="$(read_env_var "${ROOT_DIR}/.env" "PUBLIC_BASE_URL")"
  redis_url="$(read_env_var "${ROOT_DIR}/.env" "REDIS_URL")"
  if [[ "$ENABLE_REDIS" == "true" && -z "$redis_url" ]]; then
    redis_url="redis://redis:6379/0"
  fi
  webhook_allow_cidrs="$WEBHOOK_ALLOW_CIDRS"
  if [[ -z "$webhook_allow_cidrs" ]]; then
    webhook_allow_cidrs="$(read_env_var "${ROOT_DIR}/.env" "WEBHOOK_ALLOW_PRIVATE_CIDRS")"
  fi

  local generated_creds="false"
  if [[ -z "$pg_pass" ]]; then pg_pass="smk_pg_$(gen_secret 16)"; fi
  if [[ -z "$admin_pass" ]]; then admin_pass="smk_adm_$(gen_secret 10)"; generated_creds="true"; fi
  if [[ -z "$jwt_sec" ]]; then jwt_sec="$(gen_secret 32)"; fi
  if [[ -z "$enc_key" ]]; then enc_key="$(gen_secret 32)"; fi
  if [[ -z "$local_tok" ]]; then local_tok="smk_local_$(gen_secret 24)"; fi

  if [[ -f "${ROOT_DIR}/.env" ]]; then
    backup_secret_file "${ROOT_DIR}/.env" "${ROOT_DIR}/.env.bak"
    log_info "Backed up existing .env -> .env.bak"
  fi

  write_secret_file "${ROOT_DIR}/.env" <<EOF
# Generated by scripts/setup.sh ($(date -u +"%Y-%m-%dT%H:%M:%SZ"))
EXTERNAL_ACCESS_MODE=${ACCESS_MODE}
GATEWAY_BIND_ADDR=${BIND_ADDR}
APP_PORT=${APP_PORT}
LOCAL_GATEWAY_PORT=${LOCAL_GATEWAY_PORT}
DOMAIN=${DOMAIN}
ACME_EMAIL=${ACME_EMAIL}
GATEWAY_PUBLIC_PORTS_ENABLED=${public_ports_enabled}
PUBLIC_BIND_ADDR=0.0.0.0
HTTP_PORT=80
HTTPS_PORT=443

CLOUDFLARE_TUNNEL_TOKEN=${TUNNEL_TOKEN}

POSTGRES_DB=${pg_db}
POSTGRES_USER=${pg_user}
POSTGRES_PASSWORD=${pg_pass}

ADMIN_USERNAME=${admin_user}
ADMIN_PASSWORD=${admin_pass}

JWT_SECRET=${jwt_sec}
APP_ENCRYPTION_KEY=${enc_key}

LOCAL_PROBE_AUTO_ENROLL=true
LOCAL_PROBE_NAME=${LOCAL_PROBE_NAME}
LOCAL_PROBE_LOCATION=${LOCAL_PROBE_LOCATION}
LOCAL_PROBE_TOKEN=${local_tok}

SEED_PUBLIC_MONITORS=true
NOC_TV_ALLOW_UNAUTH=${TV_ALLOW_UNAUTH}
NOC_TV_KIOSK_TOKEN=${tv_kiosk_token}
COOKIE_SECURE=${cookie_mode}
PUBLIC_BASE_URL=${public_base_url}
REDIS_URL=${redis_url}
WEBHOOK_ALLOW_PRIVATE_CIDRS=${webhook_allow_cidrs}
EOF
  log_info "Wrote ${ROOT_DIR}/.env (mode=${ACCESS_MODE}, bind=${BIND_ADDR}:${APP_PORT}, loopback=127.0.0.1:${LOCAL_GATEWAY_PORT})"

  local nginx_conf=""
  if [[ "$ACCESS_MODE" == "nginx" ]]; then
    nginx_conf="$(render_nginx_vhost "${DOMAIN}" "127.0.0.1:${APP_PORT}")"
    log_info "Generated Nginx reverse proxy template: ${nginx_conf}"
  fi

  if [[ "$DRY_RUN" == "true" ]]; then
    log_info "Dry run enabled; skipping 'docker compose up'."
  else
    check_docker
    export COMPOSE_BAKE=false
    local -a compose_files=(-f "${ROOT_DIR}/docker-compose.yml")
    if [[ -f "${ROOT_DIR}/docker-compose.override.yml" ]]; then
      compose_files+=(-f "${ROOT_DIR}/docker-compose.override.yml")
    fi
    local -a profile_args=()
    if [[ "$ACCESS_MODE" == "domain" ]]; then
      compose_files+=(-f "${ROOT_DIR}/docker-compose.domain.yml")
    elif [[ "$ACCESS_MODE" == "tunnel" ]]; then
      profile_args+=(--profile tunnel)
    fi
    if is_bundled_redis_url "$redis_url"; then
      profile_args+=(--profile redis)
    fi
    local svc
    for svc in gateway central probe-local web; do
      log_info "Building service '${svc}'..."
      docker compose "${compose_files[@]}" ${profile_args[@]+"${profile_args[@]}"} build "$svc"
      docker image prune -f >/dev/null 2>&1 || true
    done
    docker compose "${compose_files[@]}" ${profile_args[@]+"${profile_args[@]}"} up -d --no-build

    log_info "Waiting for Central readiness check..."
    local ready="false"
    for _ in $(seq 1 30); do
      if docker exec smoker-central wget -qO- http://127.0.0.1:8080/readyz >/dev/null 2>&1; then
        ready="true"
        break
      fi
      sleep 2
    done
    if [[ "$ready" != "true" ]]; then
      log_warn "Central did not become ready within 60s; check 'docker compose logs central'."
    fi
  fi

  local routed_ip
  routed_ip="$(detect_routed_ip)"

  echo ""
  echo "==================== SMOKER CENTRAL READY ===================="
  if [[ "$ACCESS_MODE" == "domain" ]]; then
    echo "Access Mode       : Embedded Domain + Auto-TLS (Built-in Caddy 2)"
    echo "Web & TV URL      : https://${DOMAIN}  (TV: https://${DOMAIN}/tv)"
    echo "Probe WS (Public) : wss://${DOMAIN}/ws/probe"
    echo "SSH Recovery      : ssh -L ${LOCAL_GATEWAY_PORT}:127.0.0.1:${LOCAL_GATEWAY_PORT} <user>@${routed_ip}"
  elif [[ "$ACCESS_MODE" == "tunnel" ]]; then
    echo "Access Mode       : Cloudflared Zero Trust Tunnel"
    echo "Cloudflare Setup  : Zero Trust -> Tunnels -> Public Hostname:"
    echo "                    Domain: ${DOMAIN}  -->  Service: HTTP://gateway:80"
    echo "Web & TV URL      : https://${DOMAIN}  (TV: https://${DOMAIN}/tv)"
    echo "Probe WS (Public) : wss://${DOMAIN}/ws/probe"
  elif [[ "$ACCESS_MODE" == "nginx" ]]; then
    echo "Access Mode       : External Nginx Reverse Proxy"
    echo "Vhost Template    : ${nginx_conf}"
    echo "Install Command   : sudo cp \"${nginx_conf}\" /etc/nginx/sites-available/smoker.conf && sudo ln -sf /etc/nginx/sites-available/smoker.conf /etc/nginx/sites-enabled/smoker.conf && sudo nginx -t && sudo systemctl reload nginx"
    echo "Enable TLS        : sudo certbot --nginx -d ${DOMAIN}"
    echo "Web & TV URL      : https://${DOMAIN}  (TV: https://${DOMAIN}/tv)"
    echo "Probe WS (Public) : wss://${DOMAIN}/ws/probe"
  else
    echo "Access Mode       : Direct / Routed LAN / VPN"
    echo "Web & TV URL      : http://${routed_ip}:${APP_PORT}  (TV: http://${routed_ip}:${APP_PORT}/tv)"
  fi
  if [[ "$BIND_ADDR" == "0.0.0.0" ]]; then
    echo "Probe WS (Routed) : ws://${routed_ip}:${APP_PORT}/ws/probe"
  fi
  echo "Admin Username    : ${admin_user}"
  if [[ "$generated_creds" == "true" ]]; then
    echo "Admin Password    : ${admin_pass}  (saved in .env; change after login in Settings)"
  else
    echo "Admin Password    : (preserved from existing .env)"
  fi
  echo "=============================================================="
}

setup_probe() {
  if [[ -z "$CENTRAL_URL" ]]; then
    if [[ "$AUTO_YES" == "true" ]]; then
      log_err "--central-url is required in non-interactive --role probe mode"
      exit 1
    fi
    echo ""
    echo "Select how this Remote Probe connects to Smoker Central:"
    echo "  1) Via Public Domain (Cloudflared Tunnel / Nginx SSL -> wss://<domain>/ws/probe)"
    echo "  2) Via Routed LAN / VPN / Direct IP               -> ws://<ip>:8080/ws/probe"
    local tpick
    tpick="$(prompt_choice 'Enter choice (1/2)' '1')"
    if [[ "$tpick" == "2" ]]; then
      local rhost
      rhost="$(prompt_choice 'Central Routed IP:Port' '10.10.0.5:8080')"
      CENTRAL_URL="ws://${rhost}/ws/probe"
    else
      local pdom
      pdom="$(prompt_choice 'Central Public Domain' 'smoker.example.com')"
      CENTRAL_URL="wss://${pdom}/ws/probe"
    fi
  fi

  # Normalize trailing slash or bare host/URL cleanly
  if [[ "$CENTRAL_URL" =~ ^https:// ]]; then
    CENTRAL_URL="wss://${CENTRAL_URL#https://}"
  elif [[ "$CENTRAL_URL" =~ ^http:// ]]; then
    CENTRAL_URL="ws://${CENTRAL_URL#http://}"
  elif [[ ! "$CENTRAL_URL" =~ ^wss?:// ]]; then
    CENTRAL_URL="wss://${CENTRAL_URL}"
  fi
  CENTRAL_URL="${CENTRAL_URL%/}"
  if [[ "$CENTRAL_URL" != */ws/probe ]]; then
    CENTRAL_URL="${CENTRAL_URL}/ws/probe"
  fi

  if [[ -z "$PROBE_INSTANCE" && "$AUTO_YES" != "true" ]]; then
    PROBE_INSTANCE="$(prompt_choice 'Probe instance name (blank for single default, e.g. pub1)' '')"
  fi
  PROBE_INSTANCE="$(echo "$PROBE_INSTANCE" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')"
  if [[ "$PROBE_INSTANCE" == "default" ]]; then
    PROBE_INSTANCE=""
  fi
  if [[ "$PROBE_INSTANCE" == "local" ]]; then
    log_err "Instance name 'local' is reserved for the built-in Central probe (smoker-probe-local)"
    exit 1
  fi
  if [[ -n "$PROBE_INSTANCE" ]] && ! [[ "$PROBE_INSTANCE" =~ ^[a-z0-9][a-z0-9-]*$ ]]; then
    log_err "Invalid --instance '$PROBE_INSTANCE' (use lowercase letters, digits, hyphens; e.g. pub1)"
    exit 1
  fi

  if [[ ( -n "$MACVLAN_NET" && -z "$MACVLAN_IP" ) || ( -z "$MACVLAN_NET" && -n "$MACVLAN_IP" ) ]]; then
    log_err "--macvlan-net and --macvlan-ip must be specified together"
    exit 1
  fi

  if [[ -z "$SOURCE_IP" && -z "$MACVLAN_NET" && "$AUTO_YES" != "true" ]]; then
    SOURCE_IP="$(prompt_choice 'Outbound source IP bind (optional, e.g. 10.10.0.201 for 1:1 NAT)' '')"
  fi

  if [[ -z "$PROBE_TOKEN" ]]; then
    if [[ "$AUTO_YES" == "true" ]]; then
      log_err "--probe-token is required in non-interactive --role probe mode"
      exit 1
    fi
    read -r -s -p "Enter PROBE_TOKEN (from Central /probes -> Add Probe): " PROBE_TOKEN
    echo ""
    if [[ -z "$PROBE_TOKEN" ]]; then
      log_err "PROBE_TOKEN cannot be empty"
      exit 1
    fi
  fi

  local env_file container_name compose_project compose_file
  local -a compose_args=()
  if [[ -z "$PROBE_INSTANCE" ]]; then
    env_file="${ROOT_DIR}/.probe.env"
    container_name="smoker-probe"
    compose_project=""
  else
    env_file="${ROOT_DIR}/.probe.${PROBE_INSTANCE}.env"
    container_name="smoker-probe-${PROBE_INSTANCE}"
    compose_project="smoker-probe-${PROBE_INSTANCE}"
    compose_args=(-p "$compose_project")
  fi

  if [[ -n "$MACVLAN_NET" ]]; then
    compose_file="${ROOT_DIR}/deploy/docker/probe-macvlan.compose.yml"
  else
    compose_file="${ROOT_DIR}/deploy/docker/probe-agent.compose.yml"
  fi

  if [[ -f "$env_file" ]]; then
    backup_secret_file "$env_file" "${env_file}.bak"
    log_info "Backed up existing $(basename "$env_file") -> $(basename "$env_file").bak"
  fi

  write_secret_file "$env_file" <<EOF
# Generated by scripts/setup.sh ($(date -u +"%Y-%m-%dT%H:%M:%SZ"))
PROBE_CONTAINER_NAME=${container_name}
CENTRAL_URL=${CENTRAL_URL}
PROBE_TOKEN=${PROBE_TOKEN}
PROBE_TLS_INSECURE_SKIP_VERIFY=${TLS_SKIP_VERIFY}
SOURCE_IP=${SOURCE_IP}
SOURCE_IP6=${SOURCE_IP6}
PROBE_MACVLAN_NET=${MACVLAN_NET}
PROBE_MACVLAN_IP=${MACVLAN_IP}
MAX_BUFFER_MB=1024
MAX_BUFFER_HOURS=168
AGENT_VERSION=1.0.0
EOF
  log_info "Wrote ${env_file}"

  if [[ "$DRY_RUN" == "true" ]]; then
    log_info "Dry run enabled; skipping 'docker compose up'."
  else
    check_docker
    if [[ -n "$MACVLAN_NET" ]] && ! docker network inspect "$MACVLAN_NET" >/dev/null 2>&1; then
      log_err "Docker macvlan network '${MACVLAN_NET}' does not exist. Create it first (see docs/probe-install.md)."
      exit 1
    fi
    export COMPOSE_BAKE=false
    docker compose ${compose_args[@]+"${compose_args[@]}"} -f "$compose_file" --env-file "$env_file" up -d --build
    sleep 3
    docker logs --tail=15 "$container_name" || true
  fi

  echo ""
  echo "==================== SMOKER REMOTE PROBE ===================="
  echo "Container         : ${container_name}"
  echo "Env File          : ${env_file}"
  echo "Central Uplink WS : ${CENTRAL_URL}"
  if [[ -n "$MACVLAN_NET" ]]; then
    echo "Network Mode      : macvlan (${MACVLAN_NET} -> ${MACVLAN_IP})"
  elif [[ -n "$SOURCE_IP" || -n "$SOURCE_IP6" ]]; then
    echo "Source IP Bind    : v4=${SOURCE_IP:-auto} v6=${SOURCE_IP6:-auto}"
  fi
  echo "SQLite WAL Buffer : volume '${compose_project:+${compose_project}_}probe_remote_data' (/data, max 1024 MB / 168h)"
  echo "Status Check      : docker logs -f ${container_name}"
  echo "============================================================="
}

if [[ -z "$ROLE" ]]; then
  if [[ "$AUTO_YES" == "true" ]]; then
    ROLE="central"
  else
    echo ""
    echo "Smoker Setup Wizard"
    echo "  1) Central Server  (DB + Central API + Web UI + Local Probe + optional Cloudflared/Nginx)"
    echo "  2) Remote Probe    (Lightweight agent pushing over WSS/WS with SQLite WAL store-and-forward)"
    rpick="$(prompt_choice 'Select deployment role (1/2)' '1')"
    if [[ "$rpick" == "2" ]]; then
      ROLE="probe"
    else
      ROLE="central"
    fi
  fi
fi

case "$ROLE" in
  central) setup_central ;;
  probe) setup_probe ;;
  *) log_err "Invalid --role '$ROLE' (expected central|probe)"; exit 1 ;;
esac
