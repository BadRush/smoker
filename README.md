# Smoker — Distributed Multi-Probe SmokePing & MTR Platform

[![License: MIT](https://img.shields.io/badge/License-MIT-emerald.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.24-00ADD8.svg)](go.mod)
[![Next.js](https://img.shields.io/badge/Next.js-15-black.svg)](web/package.json)
[![TimescaleDB](https://img.shields.io/badge/TimescaleDB-PG16-FDB515.svg)](docker-compose.yml)

**Smoker** is a distributed, real-time network latency and path observability platform inspired by **SmokePing + Auto-MTR**, built with **IPv4/IPv6** telemetry, a **NOC TV Wallboard**, **Isolated Read-Only Share Links**, **Quorum Alerting**, an **Embedded Caddy 2 Auto-TLS Gateway**, and **Network IP/CIDR Access Control**.

---

## Key Features

### Multi-Probe Telemetry (IPv4 & IPv6)
- Monitors targets simultaneously from the built-in *Local Central Probe* and distributed *Remote Probes* across sites/ISPs using **ICMP/ICMPv6, TCP/TCPv6, HTTP/HTTPv6, and DNS/DNSv6** (default `5s` polling interval, configurable per target from `1s` to `300s`).
- Supports per-probe target assignment, per-probe latency overrides, and **Multi-Container Probes on a Single Host** (`--instance`, `--source-ip` / `--source-ip6`, or Docker `macvlan`) with automatic unique `ICMP ID` allocation and graceful wildcard socket fallback when source-IP binding fails.
- **SQLite WAL Store-and-Forward Buffer** (`MAX_BUFFER_MB=1024`, `MAX_BUFFER_HOURS=168`) preserves samples during uplink outages for zero-gap recovery, paired with public DNS resolver fallback (`1.1.1.1` / `8.8.8.8`).

### Dual-Axis SmokePing Charts & Interactive Exploration
- Renders layered quantile smoke clouds (`min`–`p95`/`max` outer band, `p25`–`p75` inner band), a segmented median (`NORMAL` / `p50`) trace, and a **right-hand Packet Loss axis (`0%–100%`)** with linearly scaled vertical loss bars.
- **Dynamic per-segment trace coloring**:
  - **Green (`#10B981`)**: normal latency with zero packet loss.
  - **Amber (`#FBBF24`)**: latency touches/crosses the threshold (`p50 >= Threshold` or `p95 >= Threshold * 1.25`) or intermittent packet loss (`0% < loss < 50%`).
  - **Red (`#F43F5E`)**: heavy packet loss (`>= 50%`) or complete outage (`100%`).
- Clean horizontal dashed yellow **Threshold** reference line (no floating text clutter inside the plot area) resolved in priority order: *Probe Latency Override* → *Target Warn Threshold* → *Adaptive Best-Path Baseline* (`max(P25 * 2, P25 + 15)` ms) → *Timeout Fallback*.
- **Probe-Offline Gap Awareness**: cleanly breaks smoke clouds and median traces across telemetry outages instead of drawing misleading bridges, renders isolated single samples as dots, and shows **`NO DATA` (`—`)** readouts when inspecting inside an outage gap.
- **Structured Live Chart Footer**: clean 2-tier layout below expanded graphs (`TargetZoomModal`, `/targets/[id]`, `/share/[token]`):
  - 6-column KPI summary bar (`MIN`, `NORMAL`, `PEAK`, `JITTER`, `AVG LOSS`, `PEAK LOSS`) that switches to a 5-column point readout (`MIN`, `NORMAL`, `HIGH`, `JITTER`, `LOSS`) on cursor/touch inspection.
  - Dynamic threshold-aware `PEAK` / `HIGH` coloring: **red** when exceeding `Threshold`, **blue/cyan** when within `Threshold`.
  - Clean single-line metadata row (`<Probe Name> · <Location>` on the left, `Base ... · Threshold ...` on the right) with no `RANGE` badge clutter — mode chips appear only when actively hovering (`POINT` / `NO DATA`) or zoomed (`ZOOM`).
- **Horizontal Drag-to-Zoom, Mobile Touch/Pinch & Hybrid Time Range Picker**:
  - Drag horizontally on desktop or use 1-finger scrub / 2-finger pinch-to-zoom on mobile (installable PWA via `/manifest.webmanifest`), with adaptive Y-axis rescaling, zoom preservation across live ticks, cross-probe sync on target detail pages, and instant reset via double-click or **`Reset Zoom`**.
  - Unified preset selector (`15m`, `1h`, `3h`, `6h`, `12h`, `24h`, `3d`, `7d`, `30d`, plus `5m` and `1y` on target detail) and **24-hour Custom Date & Time Range** with `Today` / `Yesterday` quick picks and shareable `?from=&to=` URLs.

### One-Click Copy / Export PNG Evidence
- Copies high-DPI (`@2x`) PNG evidence cards straight to the clipboard (automatically falling back to `.png` file download when clipboard write is unsupported or denied).
- **Zoom-aware slicing**: exports the exact visible time range when zoomed, with a clean header (`Host: <host> · Threshold <ms>` on the left and 24-hour date/time span on the right — no loud top-right range pill), a 6-column summary strip (`MIN (Best)`, `NORMAL (Avg)`, threshold-aware `PEAK (Max)`, `JITTER (Avg)`, `AVG LOSS`, `PEAK LOSS`), and a configurable bottom-left brand watermark from Settings (default fallback: **`Smoker by anamBadrus`**).

### NOC TV Display / Kiosk Wallboard (`/tv`, alias `/display`)
- Compact 3-zone NOC topbar (`SMOKER`, KPI summary + quiet inline alert status, time-range & preset controls).
- Flexible layouts: **Auto Best-Fit (`7:3` aspect ratio)** across `1024×768`, `1080p`, `4K`, `Portrait 9:16`, and mobile viewports; custom column/size overrides; **Static Grid** or rotating **Slides** flow; **Per-Probe** or **Per-Target** grouping; and filters for group/category, protocol (`ICMP`/`TCP`/`HTTP`/`DNS`), IP family (`IPv4`/`IPv6`), and **Alert / Warn** status.
- **Server-Side TV Presets** persisted in PostgreSQL so wallboard layouts stay consistent across NOC screens, plus opt-in **SPOTLIGHT** mode (`off` / `vip` / `all`) for highlighting impaired or VIP targets.
- **Live Kiosk Security (`NOC_TV_ALLOW_UNAUTH` & `NOC_TV_KIOSK_TOKEN`)**: manageable live from `/settings?tab=tv` without container restarts. When a Kiosk Token is configured, open `/tv?key=<token>` once per display to issue a 365-day `HttpOnly` cookie (`smoker_tv_kiosk`) and strip `key` from the URL. Historical ranges (`?from=&to=`) are never saved to kiosk state so wallboards always boot back into **LIVE** mode.

### Isolated Read-Only Share Links (`/share/[token]`)
- Generates stateless, domain-separated HMAC share links for external stakeholders or customer incident tickets, displaying an isolated single-target view with zero administrative navigation, one-click **Copy PNG**, and read-only **Auto-MTR** history.
- Supports manual creation from `/targets/[id]` and Zoom Modals (Admin/Operator) as well as automatic embedding in Telegram alerts (live `1h` window on `FIRING`, frozen `±15m` incident window on `RESOLVED`) with configurable TTL in `/settings?tab=general`.

### Automatic & On-Demand MTR Traceroute
- **Auto-MTR** triggers automatically on both **Packet Loss (`auto_loss`)** and **High Latency / Suboptimal Route (`auto_latency`)**, protected by edge-triggered anti-spam locking (fires once upon incident confirmation, throttles repeat captures to every `15m` during sustained impairment, and re-arms after `5` consecutive healthy ticks with a `2m` cooldown).
- **Manual MTR** can be triggered on demand per target/probe from `/targets/[id]` and Zoom Modals (on both `/` and `/tv`) by authenticated **Admin** or **Operator** sessions (hidden and blocked with `401`/`403` for unauthenticated `/tv` guests and `readonly` users).

### Quorum Alerting, Noise Control & Incident Tracking
- Multi-probe quorum evaluation (`loss_pct`, `latency_p95`, `jitter`, `baseline_spike_pct`, `probe_offline`) for both global and per-target rules, with **3-tier channel routing** (*Rule Override* → *Group Default Channels* → *All Enabled Channels*) and per-channel severity filtering (`all` / `critical`).
- **Anti-Blip / Anti-Flap Hold-Down Timers** (`confirm_sec`, `recover_sec`), automatic `warn` → `critical` escalation, accurate SLA duration tracking, **Master Alerting Pause**, **Per-Target Alert Opt-In**, **Target & Group Maintenance Mute**, and incident lifecycle actions (`Ack`, `Close`, `Clear`).
- **Telegram** (concise readouts per probe, **Supergroup Topic / `thread_id`** support, and **Open Live Graph** / **Share Link** deep links) and **Webhook** channels with all credentials encrypted at rest using **AES-256-GCM**.

### Embedded Caddy 2 Domain Proxy, Network IP ACL & RBAC
- Built-in **Caddy 2 gateway** (`xcaddy` with `caddy-dns/cloudflare`) configured live via `/settings?tab=domain`: supports ACME HTTP-01, Cloudflare DNS-01 (behind NAT), Custom PEM, and Internal CA certificates, **Strict Domain-Only** enforcement (`403` on raw IP or foreign `Host`), `308` alias redirects, HTTP/3, OWASP headers + CSP, and a kernel-isolated loopback listener (`127.0.0.1:18080`) for `smoker-probe-local` and SSH tunnel recovery.
- **Network IP/CIDR Allowlists & Restricted Users (`/settings?tab=acl`)**: zone-scoped IPv4/IPv6 CIDR enforcement across Web UI/API, TV Display (`follow_web` / `custom` / `open`), Probe WebSockets (`any` / `custom`), and Public Share toggle — plus an optional restricted secondary account (`operator` or `readonly`), Origin-based CSRF protection, and instant session revocation via `session_version`.

---

## System Architecture

```text
+----------------------------+     HTTP(S) / HTTP/3 / WS(S)    +----------------------------------------------+
|   Browser / NOC TV (/tv)   | ------------------------------> |        smoker-gateway (Caddy 2)              |
|   Share Links (/share/*)   |                                 |  :8080 (LAN/Direct) · :80/:443 (Domain TLS)  |
+----------------------------+                                 |  127.0.0.1:18080 -> :8081 (Loopback/Recovery)|
                                                               |  [Optional: cloudflared / external proxy]    |
+----------------------------+     Outbound WS (/ws/probe)     +--------------+----------------------+--------+
| smoker-probe-local +       | ------------------------------>        /api/*  |                      | UI
| Remote Probe(s)            |  (Multi-Instance,                      /ws/*   v                      v
| (ICMP/TCP/HTTP/DNS/MTR +   |   SOURCE_IP / macvlan)          +-------------------+  +-------------------+
|  SQLite WAL Buffer)        |                                 |  smoker-central   |  |    smoker-web     |
+----------------------------+                                 | (Go API/WS Hub,   |  | (Next.js 15 PWA,  |
                                                               |  RollingCache,    |  |  uPlot Dual-Axis, |
                                                               |  Quorum Alerter,  |  |  TV Wallboard,    |
                                                               |  Caddy Control)   |  |  Share Views)     |
                                                               +---------+---------+  +-------------------+
                                                                         |
                                                                         v
                                                               +-------------------+
                                                               |     smoker-db     |
                                                               | (TimescaleDB PG16 |
                                                               |  Hypertables +    |
                                                               |  Continuous Aggs) |
                                                               +-------------------+
```

---

## Web UI Routes & Keyboard Shortcuts

### Application Routes

| Route | Purpose |
| :--- | :--- |
| `/` | Primary dashboard: per-probe matrix & charts grid, protocol/group filters, search, and Target Zoom Modal |
| `/tv` *(alias `/display`)* | NOC TV Wallboard & Kiosk display with server-side presets, responsive layouts, and opt-in Spotlight |
| `/share/[token]` | Isolated, read-only single-target graph view (HMAC-signed, Copy PNG, Auto-MTR history, no nav shell) |
| `/targets` & `/targets/[id]` | Target management (groups/categories, sorting, pagination, public monitor presets, mute/alert toggles) & multi-probe detail + MTR history |
| `/probes` | Probe enrollment, one-line setup command generator, token rotation, metadata editing, and live connection status |
| `/alerts` | Operational incident console (`Ack` / `Close` / `Clear`), Master Alerting toggle, and Target/Group maintenance mute |
| `/settings` | Unified 7-tab Settings Hub: **General** (`?tab=general`), **Notifications** (`?tab=notifications`), **Alert Rules** (`?tab=rules`), **Target Groups** (`?tab=groups`), **TV & Security** (`?tab=tv`), **Domain & Proxy** (`?tab=domain`), and **Access Control** (`?tab=acl`) |

### Keyboard Shortcuts

Press **`?`** on any page to open the interactive shortcuts cheatsheet. Shortcuts are automatically suppressed while typing in form fields or modals.

| Scope | Key | Action |
| :--- | :--- | :--- |
| Global & Search | `Ctrl+F` or `/` | Focus search input (`/`, `/targets`, `/tv`) |
| Global & Search | `Esc` | Clear search → blur input, or close active modal / drawer / inline editor |
| Global & Search | `?` | Open / close the Keyboard Shortcuts cheatsheet |
| Management | `n` | Open **New Target** (`/targets`) or **Register Probe** (`/probes`) modal |
| TV Display (`/tv`) | `←` / `→` | Navigate to previous / next carousel slide |
| TV Display (`/tv`) | `Space` | Play / pause auto-rotation in Slides mode |
| TV Display (`/tv`) | `f` | Toggle fullscreen mode |
| TV Display (`/tv`) | `a` | Toggle impaired target filter (*Alert / Warn*) |
| TV Display (`/tv`) | `1` – `9` | Switch chart time range (`15m`, `1h`, `3h`, `6h`, `12h`, `24h`, `3d`, `7d`, `30d`) |

---

## Quick Start & Setup Script

### 1. Interactive or Non-Interactive Setup (`scripts/setup.sh`)

Run the interactive wizard to deploy either a **Central Server** or a standalone **Remote Probe**:

```bash
./scripts/setup.sh
```

Or run non-interactively according to your network topology:

- **Central — Embedded Domain + Auto-TLS (Built-in Caddy 2)**:
  ```bash
  ./scripts/setup.sh --role central --access domain --domain smoker.example.com --email noc@example.com
  ```
  Automatically enables [`docker-compose.domain.yml`](docker-compose.domain.yml) (ports `80`/`443` + HTTP/3), provisions TLS certificates (ACME HTTP-01, Cloudflare DNS-01 behind NAT, Custom PEM, or Internal CA), enforces **Strict Domain-Only** access (`403` on raw IP), and preserves the kernel-isolated `127.0.0.1:18080` loopback for `smoker-probe-local` and SSH tunnel recovery. Manage domain and TLS settings live at `/settings?tab=domain`.

- **Central — Direct LAN / VPN / Routed IP**:
  ```bash
  ./scripts/setup.sh --role central --access direct --port 8080
  ```

- **Central — Cloudflare Zero Trust Tunnel** *(supports hybrid LAN/VPN access via `--bind 0.0.0.0`)*:
  ```bash
  ./scripts/setup.sh --role central --access tunnel --domain smoker.example.com --tunnel-token "<TOKEN>" --bind 0.0.0.0
  ```
  In **Cloudflare Zero Trust → Tunnels → Public Hostname**, route `smoker.example.com` to **`http://gateway:80`**.

- **Central — External Reverse Proxy (Nginx / NPM / Traefik)**:
  ```bash
  ./scripts/setup.sh --role central --access nginx --domain smoker.example.com --bind 127.0.0.1
  ```
  Generates a ready-to-use vhost snippet at `deploy/nginx/generated-<domain>.conf` with WebSocket upgrade headers (`/ws/probe`, `/ws/live`) and proxy forwarding headers (`X-Forwarded-Proto`, `X-Forwarded-For`, `X-Real-IP`).

- **Remote Probe Node (Branch Server / VPS)**:
  ```bash
  ./scripts/setup.sh --role probe --central-url "wss://smoker.example.com/ws/probe" --probe-token "<PROBE_TOKEN>" --yes
  ```
  *(Use `ws://<CENTRAL_ROUTED_IP>:8080/ws/probe` over private LAN/WireGuard/BGP, and add `--tls-skip-verify` for internal/self-signed TLS certificates.)*

- **Multi-Container Probe on a Single Host (Multi-Public-IP / 1:1 NAT Sampling)**:
  ```bash
  ./scripts/setup.sh --role probe \
    --instance pub1 \
    --source-ip 10.10.0.201 \
    --central-url "wss://smoker.example.com/ws/probe" \
    --probe-token "<PROBE_TOKEN>" \
    --yes
  ```
  Also supports `--source-ip6` for dual-stack source binding and Docker `macvlan` (`--macvlan-net`, `--macvlan-ip`).
  > See the full remote probe setup, multi-container, and troubleshooting guide in [`docs/probe-install.md`](docs/probe-install.md).

### 2. Key Environment Variables (`.env`)

A complete annotated template is available in [`.env.example`](.env.example). Review these key settings before production deployment:

| Variable | Default | Description |
| :--- | :--- | :--- |
| `EXTERNAL_ACCESS_MODE` | `direct` | Central access topology: `direct`, `domain` (`embedded_tls`), `nginx` (`external_proxy`), or `tunnel` |
| `APP_PORT` / `GATEWAY_BIND_ADDR` | `8080` / `0.0.0.0` | Host port & bind address for `smoker-gateway` (`LOCAL_GATEWAY_PORT=18080` is reserved for local loopback & recovery) |
| `DOMAIN` / `ACME_EMAIL` | *(empty)* | Initial canonical domain & Let's Encrypt email (editable live in `/settings?tab=domain`) |
| `GATEWAY_PUBLIC_PORTS_ENABLED` | `false` | Set `true` via `docker-compose.domain.yml` when publishing host ports `80`/`443` directly on Caddy |
| `ADMIN_USERNAME` / `ADMIN_PASSWORD` | `admin` / *(dev default)* | Initial admin credentials seeded on first boot (change immediately for production; password also editable in `/settings`) |
| `JWT_SECRET` / `APP_ENCRYPTION_KEY` | *(dev default)* | Secret keys (`>= 32` random chars recommended) for JWT session signing and AES-256-GCM encryption |
| `NOC_TV_ALLOW_UNAUTH` | `true` | Allow read-only unauthenticated `/tv` access on trusted LANs (can be toggled live in `/settings?tab=tv`) |
| `NOC_TV_KIOSK_TOKEN` | *(empty)* | Optional read-only `/tv` kiosk token; open `/tv?key=<token>` once per screen to store a 365-day `HttpOnly` cookie |
| `PUBLIC_BASE_URL` | *(empty)* | Base URL (e.g., `https://smoker.example.com`) used for **Open Live Graph** and **Share Link** URLs in Telegram alerts |
| `COOKIE_SECURE` | `auto` | Set `auto` (follows `X-Forwarded-Proto`), `true` (require HTTPS), or `false` |
| `SEED_PUBLIC_MONITORS` | `true` | Automatically seed starter public targets (DNS, Apps, IPv6) when the database is empty |

### 3. Probe ↔ Central Outbound Communication

- Every probe connects **outbound-only** over a single WebSocket (`/ws/probe`) with `Authorization: Bearer <PROBE_TOKEN>` — no inbound ports are ever published on probe containers, keeping remote probes safe behind **NAT / CGNAT / Cloudflared**.
- `smoker-probe-local` connects directly to the kernel-bound loopback listener `ws://127.0.0.1:18080/ws/probe`, remaining completely unaffected by Strict Domain-Only blocking, TLS renewals, or IP ACL changes.
- Probe agents maintain resilient links via **20-second WebSocket Ping/Pong**, **30-second clock synchronization**, and **SQLite WAL Store-and-Forward** buffering during uplink interruptions.

### 4. Updates & Maintenance (`scripts/update.sh`)

Use [`scripts/update.sh`](scripts/update.sh) to pull updates from Git and rebuild Central or Remote Probe nodes without losing configuration, tokens, or buffered telemetry:

```bash
./scripts/update.sh
```

The script automatically performs:
- **Strict role auto-detection** (`.env` for Central, `.probe.env` / `.probe.*.env` for Remote Probes, or override via `--role central|probe|all`).
- **Auto re-exec after `git pull`**: if `scripts/update.sh` itself is updated, it transparently re-executes the newer version.
- **Pre-update backups**: snapshots `.env` / `.probe*.env` (`*.bak.<timestamp>`) and creates a compressed TimescaleDB dump at `backups/smoker-pre-update-<timestamp>.sql.gz` (retains 5 archives by default; skip with `--no-backup`).
- **Topology preservation**: automatically retains `docker-compose.domain.yml` (`domain`), `--profile tunnel` (`tunnel`), or refreshes Nginx vhost templates (`nginx`).
- **Health verification & cleanup**: waits for Central `/readyz` and `smoker-web` healthchecks, then prunes dangling Docker images (`--no-prune` to skip).

Common examples:
```bash
./scripts/update.sh --services central,web        # Fast rebuild of Go API & Next.js UI only
./scripts/update.sh --role probe                  # Update all Remote Probe instances on host
./scripts/update.sh --role probe --instance pub1  # Update a single named Remote Probe instance
./scripts/update.sh --stash --no-cache            # Stash local edits and perform a clean build
./scripts/update.sh --dry-run                     # Preview update plan without making changes
```

---

## Directory Structure

| Path | Description |
| :--- | :--- |
| [`scripts/setup.sh`](scripts/setup.sh) | Interactive & CLI setup wizard for Central (`direct`, `domain`, `nginx`, `tunnel`) and Remote Probes (single or multi-instance) |
| [`scripts/update.sh`](scripts/update.sh) | Zero-surprise updater with pre-update TimescaleDB backup, auto re-exec, topology preservation, and health verification |
| `cmd/central/` | Entrypoint for `smoker-central` (HTTP API, WebSocket hub, DB migrator, alert evaluator, Caddy ingress reconciler) |
| `cmd/probe/` | Entrypoint for `smoker-probe` (lightweight prober agent with SQLite WAL store-and-forward buffer) |
| `internal/central/` | Core backend packages: `db` (TimescaleDB + `migrations/`), `ingest` (RollingCache & baselines), `httpapi`, `wshub`, `alerts`, `auth` (JWT, RBAC, IP ACL, HMAC share tokens), and `ingress` (Caddy 2 JSON synthesizer & Admin API client) |
| `internal/probe/` | Probing engines (`icmp`, `icmp6`, `tcp`, `tcp6`, `http`, `http6`, `dns`, `dns6`, `mtr`), `clock` sync, SQLite `buffer`, and WebSocket `uplink` |
| [`api/openapi.yaml`](api/openapi.yaml) | OpenAPI 3.1 contract specification for all REST API endpoints |
| `web/` | Next.js 15 frontend (React 18, Tailwind CSS, uPlot dual-axis SmokePing renderer, PWA manifest, Vitest) |
| `deploy/` | Multi-stage Dockerfiles, Caddy bootstrap config (`deploy/caddy/`), [`probe-agent.compose.yml`](deploy/docker/probe-agent.compose.yml), [`probe-macvlan.compose.yml`](deploy/docker/probe-macvlan.compose.yml), Nginx templates, and E2E tests |
| `docs/` | Additional operational guides, including [`docs/probe-install.md`](docs/probe-install.md) |

---

## Development & Testing Commands

All tests, builds, and OpenAPI code generation run inside Docker containers via [`Makefile`](Makefile) (no local Go or Node.js installation is required on the host):

- **Go unit tests (`go vet` + race detector)**:
  ```bash
  make test-go
  ```
- **TimescaleDB integration tests**:
  ```bash
  make test-int
  ```
- **Frontend lint, TypeScript check & Vitest unit tests**:
  ```bash
  make test-web
  ```
- **Regenerate TypeScript API types from OpenAPI 3.1**:
  ```bash
  make codegen
  ```
- **Full verification (Compose config + build + Go tests + Web tests)**:
  ```bash
  make verify
  ```

---

## Related Documentation & License

- [Remote Probe Installation & Multi-Instance Guide](docs/probe-install.md)
- [OpenAPI 3.1 Specification](api/openapi.yaml)
- [Contributing Guidelines](CONTRIBUTING.md)
- [Security Policy](SECURITY.md)

Distributed under the [MIT License](LICENSE).
