# Smoker

[![License: MIT](https://img.shields.io/badge/License-MIT-emerald.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.24-00ADD8.svg)](go.mod)
[![Next.js](https://img.shields.io/badge/Next.js-15-black.svg)](web/package.json)
[![TimescaleDB](https://img.shields.io/badge/TimescaleDB-PG16-FDB515.svg)](docker-compose.yml)

**Smoker** is a self-hosted, multi-probe network latency and path monitoring platform inspired by SmokePing and MTR. Deploy lightweight probe agents across sites or ISPs to track IPv4/IPv6 latency, packet loss, and traceroutes in real time from a single dashboard or 24/7 NOC TV wallboard.

---

## Features

- **Multi-Probe Telemetry (IPv4 & IPv6):** Monitor targets via ICMP, TCP, HTTP, and DNS from the built-in local probe and remote agents. Probes connect outbound-only over WebSocket (`/ws/probe`, with optional multi-URL `CENTRAL_URLS` failover) with a local SQLite WAL buffer so uplink outages never leave gaps.
- **High Availability Ready (Active-Passive):** Optional warm-standby replication across two Proxmox hosts or facilities (`./scripts/setup.sh --ha primary|standby`) using PG16 streaming replication, PostgreSQL advisory lease fencing, role-aware `/readyz` (`200` Primary / `503` Standby), and single-IP ISP DNS compatibility.
- **SmokePing-Style Charts & PNG Evidence:** Dual-axis uPlot graphs showing quantile smoke clouds, median RTT, threshold lines, right-axis packet loss bars, and outage gaps. Supports drag-to-zoom, mobile pinch/scrub (PWA), custom 24h ranges, and one-click `@2x` PNG clipboard copy with a custom brand watermark.
- **NOC TV Wallboard (`/tv`):** Fullscreen kiosk display with `7:3` auto-fit grids (`1024×768` up to `4K` and `9:16` portrait), `Ctrl+Scroll` proportional zoom, Slides or Scroll flow, server-side presets, Spotlight mode, and optional kiosk token auth.
- **Auto & On-Demand MTR:** Automatically captures traceroutes on packet loss or high latency with anti-spam cooldowns; authenticated admins and operators can also trigger manual MTRs from `/` or `/tv`.
- **Quorum Alerting:** Multi-probe alert rules (`loss_pct`, `latency_p95`, `jitter`, `baseline_spike_pct`, `probe_offline`) with anti-flap hold-down timers, `warn` → `critical` escalation, maintenance mutes, and AES-256-GCM encrypted Telegram (with topic/thread support) and SSRF-protected Webhook channels.
- **Isolated Share Links (`/share/[token]`):** Time-limited, read-only single-target links for customer tickets or Telegram alerts, complete with PNG export and Auto-MTR history.
- **Built-In Ingress & Security:** Embedded Caddy 2 gateway with live Auto-TLS (ACME HTTP-01, Cloudflare DNS-01, Custom PEM, Internal CA), Strict Domain-Only mode, zone-scoped IP/CIDR ACLs, and `admin` / `operator` / `readonly` roles.

---

## Architecture

```text
Browser / NOC TV (/tv) / Share (/share/*)        Local & Remote Probes
                  |                              (ICMP/TCP/HTTP/DNS/MTR
                  | HTTPS / HTTP3 / WSS           + SQLite WAL Buffer)
                  v                                        |
+----------------------------------------------+           | Outbound WSS
|           smoker-gateway (Caddy 2)           | <---------+ (/ws/probe)
|  :8080 (LAN) · :80/:443 (TLS) · :18080 (lo)  |
+--------------+----------------------+--------+
       /api/*  |                      | UI
       /ws/*   v                      v
+-------------------+          +-------------------+
|  smoker-central   |          |    smoker-web     |
| (Go API, WS Hub,  |          | (Next.js 15 PWA,  |
|  Quorum Alerter)  |          |  uPlot, TV Wall)  |
+----+---------+----+          +-------------------+
     |         | (optional)
     v         v
+---------+ +--------------+
|smoker-db| | smoker-redis |
|(PG16+TS)| | (LRU Cache)  |
+---------+ +--------------+
```

---

## Quick Start

Run the interactive wizard to deploy either a **Central Server** or a **Remote Probe**:

```bash
./scripts/setup.sh
```

Or deploy non-interactively:

```bash
# Central with built-in Caddy 2 Auto-TLS (ports 80/443)
./scripts/setup.sh --role central --access domain --domain smoker.example.com --email noc@example.com

# Central on LAN / VPN / Direct IP
./scripts/setup.sh --role central --access direct --port 8080

# Central behind Cloudflare Zero Trust Tunnel (route hostname -> http://gateway:80)
./scripts/setup.sh --role central --access tunnel --domain smoker.example.com --tunnel-token "<TOKEN>" --bind 0.0.0.0

# Central behind external Nginx / Traefik (generates deploy/nginx/generated-<domain>.conf)
./scripts/setup.sh --role central --access nginx --domain smoker.example.com --bind 127.0.0.1

# Remote Probe agent (outbound-only, works behind NAT/CGNAT)
./scripts/setup.sh --role probe --central-url "wss://smoker.example.com/ws/probe" --probe-token "<PROBE_TOKEN>" --yes
```

For multi-instance probes on a single host (`--instance`, `--source-ip`, or Docker `macvlan`), see [`docs/probe-install.md`](docs/probe-install.md). For Active-Passive High Availability (`--ha primary|standby`), see [`docs/ha-deployment.md`](docs/ha-deployment.md).

---

## Updating

Pull the latest version and rebuild cleanly without losing config, tokens, or buffered data:

```bash
./scripts/update.sh
```

The updater auto-detects Central vs. Probe roles, backs up `.env` and TimescaleDB before upgrading, preserves domain/tunnel overlays, and waits for healthchecks.

```bash
./scripts/update.sh --services central,web   # Rebuild API and UI only
./scripts/update.sh --role probe             # Update all local remote-probe instances
./scripts/update.sh --dry-run                # Preview changes without applying
```

---

## Key Configuration

See [`.env.example`](.env.example) for the full list. Review these before going to production:

| Variable | Default | Notes |
| :--- | :--- | :--- |
| `EXTERNAL_ACCESS_MODE` | `direct` | `direct`, `domain`, `nginx`, or `tunnel` |
| `APP_PORT` / `GATEWAY_BIND_ADDR` | `8080` / `0.0.0.0` | Gateway listen port & bind address (`127.0.0.1:18080` stays reserved for local loopback) |
| `ADMIN_USERNAME` / `ADMIN_PASSWORD` | `admin` / *(dev)* | Initial admin credentials — change immediately for production |
| `JWT_SECRET` / `APP_ENCRYPTION_KEY` | *(dev)* | Random `>= 32`-char secrets for session JWTs and AES-256-GCM encryption |
| `NOC_TV_ALLOW_UNAUTH` | `true` | Allow read-only `/tv` without login (also editable live in `/settings?tab=tv`) |
| `NOC_TV_KIOSK_TOKEN` | *(empty)* | Optional kiosk token; visit `/tv?key=<token>` once per screen to set a 365-day `HttpOnly` cookie |
| `PUBLIC_BASE_URL` | *(empty)* | Base URL used for graph & share links in Telegram alerts |
| `REDIS_URL` | *(empty)* | Optional Redis cache (`redis://redis:6379/0` with `docker compose --profile redis up -d`) |
| `WEBHOOK_ALLOW_PRIVATE_CIDRS` | *(empty)* | Optional private CIDRs allowed for outbound webhooks (loopback, metadata, and Docker hosts stay blocked) |
| `HA_MODE` / `HA_ROLE` | `standalone` | `standalone` or `active_passive` (`primary` / `standby`) — see [`docs/ha-deployment.md`](docs/ha-deployment.md) |

---

## Web UI & Keyboard Shortcuts

- **Main routes:** `/` (Dashboard), `/cluster` (Status, Probes & HA Monitor; `/probes` redirects to `/cluster?tab=probes`), `/tv` or `/display` (NOC TV Wallboard), `/share/[token]` (Read-Only Share), `/targets`, `/alerts`, and `/settings` (General, Notifications, Rules, Groups, TV & Security, Domain & Proxy, Access Control).
- Press **`?`** anywhere for the full cheatsheet.

| Scope | Key | Action |
| :--- | :--- | :--- |
| Global | `Ctrl+F` / `/` | Focus search (`/`, `/targets`, `/tv`) |
| Global | `Esc` | Clear search or close active modal / drawer |
| Global | `?` | Toggle shortcuts cheatsheet |
| Management | `n` | Add Target (`/targets`) or Register Probe (`/probes`) |
| TV (`/tv`) | `←` / `→` | Previous / next slide |
| TV (`/tv`) | `Space` | Play / pause slide rotation |
| TV (`/tv`) | `Ctrl+Scroll` / `Ctrl+0` | Zoom graph grid in/out / reset to Auto Best-Fit |
| TV (`/tv`) | `f` | Toggle fullscreen |
| TV (`/tv`) | `p` | Open Quick Preset Switcher (`↑`/`↓` + `Enter`) |
| TV (`/tv`) | `s` / `,` | Toggle Display Settings drawer |
| TV (`/tv`) | `m` | Mute / unmute alert chime |
| TV (`/tv`) | `a` | Toggle Alert / Warn filter |
| TV (`/tv`) | `1` – `9` | Switch time range (`15m` to `30d`) |

---

## Development

All tests, linting, and codegen run in Docker via [`Makefile`](Makefile) — no local Go or Node toolchain required:

```bash
make test-go    # go vet + unit tests with -race
make test-int   # TimescaleDB integration tests
make test-web   # ESLint, TypeScript check, and Vitest
make codegen    # Regenerate TypeScript types from api/openapi.yaml
make verify     # Full Compose, build, Go, and Web verification
```

---

## Documentation & License

- [Product Requirements Document & Roadmap](docs/PRD.md)
- [High Availability (Active-Passive) Deployment Guide](docs/ha-deployment.md)
- [Remote Probe & Multi-Instance Guide](docs/probe-install.md)
- [OpenAPI 3.1 Specification](api/openapi.yaml)
- [Security Policy](SECURITY.md)
- [Contributing Guidelines](CONTRIBUTING.md)

Licensed under the [MIT License](LICENSE).
