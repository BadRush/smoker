# Smoker — Product Requirements Document (PRD)

- **Product:** Smoker — Distributed Multi-Probe SmokePing & Auto-MTR Platform
- **Status:** As-Built Specification (v1.2+) & Roadmap (Waves 2–4)
- **Architecture Style:** Single-Node Stateful Modular Monolith (Go Central + Distributed Outbound Go Probes + TimescaleDB PG16 + Next.js 15 PWA + Embedded Caddy 2 Gateway)
- **Related Docs:** [README](../README.md) · [High Availability Guide](ha-deployment.md) · [Security Policy](../SECURITY.md) · [OpenAPI 3.1 Spec](../api/openapi.yaml) · [Remote Probe Guide](probe-install.md)

---

## 1. Product Vision, Problem Statement & Scope

### 1.1 Vision
Deliver a lightweight, self-hosted, real-time network latency and path observability platform combining **SmokePing-style quantile visualization**, **automated MTR path diagnostics**, **quorum-based incident alerting**, and a **24/7 NOC TV Wallboard** — deployable in minutes via Docker Compose with minimal operational overhead.

### 1.2 Problem Statement
Network Operations Centers (NOCs), ISPs, and infrastructure teams face recurring gaps with existing tools:
- **Classic SmokePing** is difficult to distribute across multiple vantage points/ISPs, lacks quorum alerting and anti-flap hold-down controls, does not capture automated traceroutes during transient incidents, and lacks modern kiosk/mobile/evidence workflows.
- **General-purpose monitoring stacks** (Prometheus + Grafana + Blackbox Exporter + custom scripts) require high operational complexity yet still lack native dual-axis quantile smoke clouds, probe-offline gap awareness, one-click PNG evidence cards, and isolated customer share links.

### 1.3 Goals
1. **Multi-Vantage Observability:** Measure ICMP, TCP, HTTP, and DNS latency/jitter/packet loss over IPv4 and IPv6 simultaneously from local and distributed remote probes.
2. **Zero-Gap Telemetry Recovery:** Retain probe samples locally in a bounded SQLite WAL ring-buffer during uplink outages (`168h` / `1024 MB` default) and backfill seamlessly on reconnect.
3. **High-Signal Incident Triage:** Eliminate alert fatigue via multi-probe quorum rules, anti-blip/anti-flap hold-down timers, automatic `warn` → `critical` escalation, and edge-triggered Auto-MTR capture.
4. **24/7 NOC Wallboard Excellence:** Provide a dedicated, high-density `/tv` display supporting `1024×768` through `4K` and `9:16` portrait screens with `7:3` proportional charts, `Ctrl+Scroll` zoom, server-side presets, and keyboard-first workflows.
5. **Turnkey Production Security:** Ship with embedded Caddy 2 Auto-TLS, Strict Domain-Only enforcement, IP/CIDR ACLs, RBAC, SSRF-hardened webhooks, and encrypted secret storage out of the box.

### 1.4 Non-Goals (Current Generation)
- General host/APM metrics (CPU, memory, distributed application tracing, log aggregation).
- Multi-tenant SaaS billing, per-customer isolation silos, or multi-region active-active Central clustering (see Section 5.3 for horizontal scaling boundaries).
- Active network configuration management or automated BGP rerouting.

---

## 2. Target Users, Personas & RBAC Matrix

| Persona | Authentication | Primary Workflows & Permissions |
| :--- | :--- | :--- |
| **NOC / Infra Admin** (`admin`) | JWT `HttpOnly` cookie (`session_version` validated) | Full administrative control: Probe enrollment & token rotation, Alert Channels, Target Groups, TV Presets, Embedded Domain/TLS, Network IP ACL, Secondary User RBAC, System Settings, Anomaly Simulation |
| **NOC Operator** (`operator`) | Optional secondary account (`/settings?tab=acl`) | Day-to-day operations: CRUD Targets & Alert Rules, Target/Group Maintenance Mute, Incident `Ack`/`Close`, On-Demand Manual MTR (`/` & `/tv`), Create Isolated Share Links |
| **Read-Only Viewer** (`readonly`) | Optional secondary account (`/settings?tab=acl`) | View-only access to `/`, `/targets`, `/probes`, `/alerts`, and `/tv`; all mutations and Manual MTR blocked (`403 Forbidden`) |
| **NOC TV Kiosk** (`/tv`) | `NOC_TV_ALLOW_UNAUTH=true` or one-time `/tv?key=<token>` (`smoker_tv_kiosk` 365-day `HttpOnly` cookie) | Read-only wallboard (`/api/tv/*` & `/ws/live?scope=tv`), server presets, Copy PNG, read-only Auto-MTR history |
| **External Stakeholder** (`/share/[token]`) | Stateless domain-separated HMAC token (1 target + TTL) | Isolated single-target live/historical graph, Copy PNG, read-only Auto-MTR history; zero internal navigation or cross-target access |

---

## 3. Functional Requirements (8 Core Product Domains)

### 3.1 Distributed Multi-Probe Telemetry (`cmd/probe`, `internal/probe/`)
- **Supported Protocols:** Dual-stack IPv4/IPv6 (`icmp`, `icmp6`, `tcp`, `tcp6`, `http`, `http6`, `dns`, `dns6`), configurable interval `1s`–`300s` (default `5s`), timeout `100ms`–`10000ms`.
- **Outbound-Only Architecture:** Remote probes connect outbound via WebSocket (`/ws/probe`) using `Authorization: Bearer <PROBE_TOKEN>` (stored as SHA-256 hash). Probe containers never publish inbound ports, ensuring compatibility behind NAT/CGNAT/Cloudflare Tunnel.
- **Multi-Instance & Multi-Homed Sampling:** Supports multiple probe containers on one host (`--instance`, `--source-ip`, `--source-ip6`, or Docker `macvlan`) with unique `ICMP ID` allocation, graceful wildcard socket fallback when source-IP bind fails, and public DNS fallback (`1.1.1.1:53` / `8.8.8.8:53`).
- **Offline Store-and-Forward:** SQLite WAL buffer (`MAX_BUFFER_MB=1024`, `MAX_BUFFER_HOURS=168`) with `PRAGMA auto_vacuum=INCREMENTAL`, active-page + WAL retention accounting, clock-offset tracking (`30s` sync), and staggered per-target scheduling.

### 3.2 Dual-Axis SmokePing Visualization & PNG Evidence (`web/`)
- **Chart Rendering (`SmokeChartPanel` / uPlot):**
  - Layered quantile smoke clouds (`min`–`p95`/`max` outer band, `p25`–`p75` inner band), segmented median (`p50`) line dynamically colored by health (Green normal, Amber threshold/intermittent loss, Red `>=50%` loss or outage), and a right-hand Packet Loss (`0%–100%`) bar axis.
  - Clean dashed horizontal yellow **Threshold** reference line (no floating text inside canvas) resolved in order: *Probe Override* → *Target Warn Threshold* → *Adaptive Best-Path Baseline* (`max(P25 * 2, P25 + 15)` ms) → *Timeout Fallback*.
  - Clean visual breaks across telemetry outages (`NO DATA` hover readout) and zero floating overlays inside the plot canvas.
- **Interaction & Mobile PWA:**
  - Desktop horizontal drag-to-zoom, mobile 1-finger scrub & 2-finger pinch-to-zoom, unified preset picker (`15m`–`30d`, plus `5m`/`1y` on target detail), and 24-hour custom date/time windows (`?from=&to=`).
- **One-Click PNG Evidence (`exportChartPng`):**
  - `@2x` high-DPI evidence card copied directly to clipboard (`ClipboardItem` `image/png`) with automatic `.png` download fallback, zoom-aware slicing, 6-column KPI summary (`MIN`, `NORMAL`, threshold-aware `PEAK`, `JITTER`, `AVG LOSS`, `PEAK LOSS`), and configurable bottom-left brand watermark (default: **`Smoker by anamBadrus`**).

### 3.3 NOC TV Wallboard (`/tv`, alias `/display`)
- **Responsive Layout & Proportional Zoom:**
  - Auto Best-Fit (`7:3` graph aspect ratio) across `1024×768`, `1080p`, `4K`, Portrait `9:16`, and mobile screens.
  - **`Ctrl+Scroll` / Trackpad Pinch Zoom** inside the graph stage (preventing browser zoom) stepping proportionally from `1×1` fullscreen up to viewport readability limits (`<=64` cards) while preserving active slide / Spotlight context.
  - Supports **Slides** (auto-rotating carousel), **Scroll** flow, **Spotlight** (`off`/`vip`/`all`), `per-probe` vs. `per-target` card grouping, and server-side **TV Presets** persisted in PostgreSQL.
- **Operator UX & Keyboard Ergonomics:**
  - Categorized 4-tab Display Settings Drawer (`Presets`, `Layout`, `Filters`, `Alerts & Kiosk`) with `Reset All`, Quick Preset Switcher (`P`), drawer toggle (`S` / `,`), chime mute (`M`), fullscreen icon toggle (`F`), search (`Ctrl+F` / `/`), impaired filter (`A`), time range keys (`1`–`9`), and cheatsheet (`?`).
- **Dashboard (`/`) & TV (`/tv`) Feature Parity:** Shared telemetry modals, charts, MTR snapshots, keyboard search, and brand watermark behave consistently across authenticated `dashboard` and public/kiosk `tv` scopes.

### 3.4 Automatic & On-Demand MTR Diagnostics
- **Auto-MTR:** Triggers automatically on both **Packet Loss (`auto_loss`)** and **High Latency (`auto_latency`)** with edge-triggered anti-spam protection (fires once upon confirmation, throttles sustained repeats to `15m`, and resets after `5` consecutive healthy ticks + `2m` cooldown).
- **Manual MTR:** Triggered on demand per target/probe from `/targets/[id]` and Target Zoom Modals on both `/` and `/tv` exclusively by authenticated `admin` or `operator` sessions (`401`/`403` for guests and `readonly`).

### 3.5 Quorum Alerting & Incident Lifecycle (`internal/central/alerts/`)
- **Quorum Rules:** Global, group, or target-scoped rules over `loss_pct`, `latency_p95`, `jitter`, `baseline_spike_pct`, and `probe_offline`.
- **Anti-Blip / Anti-Flap:** Configurable `confirm_sec` (Smart Auto defaults: `25s` critical / `60s` warn), `recover_sec` (`45s` default), `warn` → `critical` escalation hold-down, and accurate SLA duration tracking.
- **Routing & Noise Control:** 3-tier routing (*Rule Channels* → *Group Defaults* → *All Enabled*), per-channel severity filter (`all`/`critical`), Master Alerting pause, per-target opt-in, Target/Group maintenance mute, and incident lifecycle (`Ack`, `Close`, `Clear`).
- **Channels:** Telegram (Supergroup `thread_id`, probe breakdown, Share/Live Graph deep links) and Discord-compatible JSON Webhooks with dial-time SSRF protection (`WEBHOOK_ALLOW_PRIVATE_CIDRS` opt-in) and AES-256-GCM encrypted credentials.

### 3.6 Isolated Read-Only Share Links (`/share/[token]`)
- Stateless HMAC-signed tokens scoped to a single target and bounded by configurable TTL (`share_link_ttl_hours`), creatable manually by `admin`/`operator` or embedded automatically into Telegram `FIRING` (live `1h`) and `RESOLVED` (frozen `±15m`) notifications.

### 3.7 Embedded Caddy 2 Ingress, Auto-TLS & Network IP ACL
- Live domain/TLS management at `/settings?tab=domain`: ACME HTTP-01, Cloudflare DNS-01, Custom PEM, Internal CA, Strict Domain-Only blocking (`403` on raw IP/foreign `Host`), `308` alias redirects, HTTP/3, OWASP headers + CSP, and kernel-bound loopback (`127.0.0.1:18080`) for `smoker-probe-local` and emergency SSH recovery.
- Zone-scoped IPv4/IPv6 CIDR allowlists (`/settings?tab=acl`) enforced in Caddy L7 and Central middleware across Web UI/API, TV Display (`follow_web`/`custom`/`open`), Probe WS (`any`/`custom`), and Public Share toggle with self-lockout protection.

### 3.8 Deployment, HA & Upgrade Automation (`scripts/`)
- `scripts/setup.sh`: Interactive and non-interactive wizard for Central (`standalone`, `primary`, or `standby` HA architecture; `direct`, `domain`, `nginx`, or `tunnel` access) and Remote Probes (single/multi-instance, `macvlan`, and optional comma-separated `CENTRAL_URLS` failover).
- `scripts/ha-*.sh`: Active-Passive Warm Standby lifecycle scripts (`ha-init-primary.sh`, `ha-init-standby.sh`, `ha-promote.sh`, `ha-status.sh`) pairing PG16 streaming replication (`max_slot_wal_keep_size=4096MB`) with Central's `pg_is_in_recovery()` + session advisory lock fencing and role-aware `/readyz` (`200` Primary vs. `503` Standby).
- `scripts/update.sh`: Role auto-detection, self re-exec after `git pull`, pre-update `.env` + TimescaleDB `pg_dump` backups (skipped cleanly on Standby), topology/HA overlay preservation (`docker-compose.domain.yml`, `docker-compose.ha-*.yml`, `--profile tunnel`, `--profile standby-probe`), and role-aware `/readyz` vs. `/healthz` verification.

---

## 4. System Architecture, Data Model & Protocol Contracts

### 4.1 High-Level Component Topology
- **`smoker-gateway` (Caddy 2 + `caddy-dns/cloudflare`):** TLS termination, HTTP/3, Strict Domain-Only host filtering, L7 IP ACL, reverse proxy to `smoker-web` (UI) and `smoker-central` (`/api/*`, `/ws/*`), and loopback listener (`:8081` bound to `127.0.0.1:18080`).
- **`smoker-central` (Go 1.24 / Chi):** REST API, WebSocket hub (`/ws/probe`, `/ws/live`), in-memory 10-minute `RollingCache`, series query cache (bounded in-memory + optional Redis), quorum alert evaluator, and Caddy JSON ingress manager.
- **`smoker-web` (Next.js 15 / React 18 / Tailwind / uPlot):** Authenticated NOC dashboard, `/tv` wallboard, `/share/[token]` isolated views, and 7-tab `/settings` hub.
- **`smoker-db` (TimescaleDB PG16 + `timescaledb_toolkit`):** Metadata tables + `ping_samples` hypertable (1-day chunks, compressed after `1d`, retained `14d`) + hierarchical continuous aggregates (`agg_1m` → `agg_5m` → `agg_1h`, compressed and retained `730d`).
- **`smoker-probe-local` & Remote Probes (Go + SQLite WAL):** Outbound probers with local ring-buffer persistence.
- **`smoker-redis` (Optional `--profile redis`):** Ephemeral LRU series query cache (`128 MB`).

### 4.2 API & Real-Time Contracts
- **REST API:** OpenAPI 3.1 contract in [`api/openapi.yaml`](../api/openapi.yaml), RFC 9457 `application/problem+json` error envelopes, strict `DisallowUnknownFields()` decoding (`1 MB` body limit), and Origin-validated CSRF protection on mutations.
- **WebSockets:**
  - `/ws/probe`: Authenticated via Bearer probe token; carries `welcome`, `config_sync`, `samples_live`, `samples_backfill`, `mtr_result`, `run_mtr`, `ack`, `heartbeat`, `clock_ping`/`clock_pong`.
  - `/ws/live`: Supports `dashboard` (session JWT cookie), `tv` (unauth/kiosk cookie), and `share` (target-locked HMAC token) scopes; streams `sample_tick`, `probe_status`, `incident_update`, `mtr_ready`.

---

## 5. Non-Functional Requirements, Security & Scale Envelope

### 5.1 Reliability & Shutdown SLO Targets
- **Telemetry Ingestion:** Zero data loss during probe uplink interruptions up to `MAX_BUFFER_HOURS` (`168h`) and during planned probe/central restarts via graceful `WaitGroup` draining and non-cancelled shutdown SQLite flushes.
- **24/7 Kiosk Stability:** `/tv` must operate continuously without memory growth, `AudioContext` exhaustion, or unnecessary 1Hz canvas redraw storms.
- **Chart Query Latency:** Sub-second cached series responses (`<200ms` cache HIT, `<1s` uncached 24h multi-target batch via continuous aggregates & compact density).

### 5.2 Security Baseline
- **Fail-Closed RBAC:** Missing or invalid JWT `role` claims and empty request contexts are rejected unconditionally (`401`/`403`); sessions support instant revocation via `session_version`.
- **Outbound SSRF Protection:** Webhook channels block loopback, link-local/cloud metadata (`169.254.169.254`), internal Docker control hosts (`gateway:2019`, `db`, `redis`, `central`), and private CIDRs by default at both save time and dial/redirect time, with explicit LAN opt-in via `WEBHOOK_ALLOW_PRIVATE_CIDRS`. Test delivery errors are sanitized so upstream banners are never reflected.
- **Secret Protection:** AES-256-GCM encryption at rest (`APP_ENCRYPTION_KEY`), bcrypt cost-12 password hashing, SHA-256 probe token hashing, and one-time `?key=` exchange into `HttpOnly` `smoker_tv_kiosk` cookies (never persisted in WebSocket URLs).

### 5.3 Scale Envelope & Architectural Boundaries
Smoker Central is intentionally engineered as a **Single-Node Stateful Modular Monolith** to keep deployment and operations simple (`docker compose up`):
- **Comfort Envelope (Single Node):** Up to ~**30–50 probes** × **250–400 targets** (~2,000–4,000 samples/sec with `5s` default polling) on a 4 vCPU / 8 GB RAM host.
- **Explicit Single-Node State:** `RollingCache`, WebSocket `Hub`, `Evaluator` hold-down state, `ACLEvaluator`, `LoginRateLimiter`, and `sessionState` reside in-process in `smoker-central`.
- **Horizontal Scaling Trigger:** Scaling beyond a single active Central instance requires introducing a message bus (Redis Pub/Sub or NATS) for WS/command fan-out, leader-elected or DB-backed alert evaluation with a transactional outbox, and shared rate-limit/session stores.

---

## 6. Prioritized Engineering & Product Roadmap

### Wave 1 — P0 Security, Crash & Kiosk Hotfixes *(Completed / Active Baseline)*
- Webhook dial-time SSRF defense + `WEBHOOK_ALLOW_PRIVATE_CIDRS` + sanitized `/test` errors.
- `Evaluator` hold-down state synchronization eliminating concurrent nil-pointer race.
- Probe SQLite `auto_vacuum=INCREMENTAL` + pre-check WAL checkpoint & active-page retention accounting.
- Strict fail-closed RBAC in Go `auth` and frontend `useSession`.
- Graceful shutdown `WaitGroup` draining & `Hub.Close()` across Central and Probe.
- `/tv` fixes: `per-target` probe-chip DB series fetch, `>24` target chunking + `AbortController`, isolated 1Hz clock/countdown + `React.memo` chart cards, singleton `AudioContext`, Firefox `DOM_DELTA_LINE` & Spotlight-preserving `Ctrl+Scroll` zoom, kiosk key cleanup & Auth Gate lock, and `docs/PRD.md` + `README.md` sync.

### Wave 2 — Reliability, Durability & Contract Hygiene
- **Transactional Alert Outbox (`alert_outbox`):** Persist `FIRING`, `ESCALATED`, and `RESOLVED` deliveries in the same DB transaction as incident transitions, processed with bounded exponential backoff + jitter, dead-lettering, and optional `X-Smoker-Signature-256` webhook signing.
- **Active WebSocket Revocation:** Disconnect connected probes immediately on delete/token-rotate (`Hub.DisconnectProbe`) and re-validate active `/ws/live` sessions/share expirations periodically.
- **Backfill Continuous Aggregate Refresh & Timestamp Clamping:** Clamp incoming sample timestamps to prevent chunk-explosion DoS and schedule debounced `refresh_continuous_aggregate` jobs for backfills older than `2h`.
- **`/ws/probe` & Redis Client Hardening:** Send `MsgMTRResult` ACK strictly *after* DB insert succeeds, decouple bulk backfill writes from latency-sensitive control frames (`clock_ping`/`heartbeat`), add circuit breaker + connection cap + lazy reconnect to Redis cache, and reset probe reconnect backoff with jitter.
- **Schema & OpenAPI Hygiene:** Move ad-hoc `EnsureBootstrap` DDL into versioned SQL migrations (`016+`), add missing `/api/tv/targets/{id}/mtr*` routes & RFC 9457 error schemas to `api/openapi.yaml`, fix `ContentLength > 0` chunked-encoding guards, and add cursor pagination for incidents.

### Wave 3 — Modularization, Observability & CI/CD
- **Codebase Decomposition:** Split monolithic files into domain-focused modules with characterization tests (`web/src/app/tv/page.tsx`, `web/src/lib/tv-config.ts`, `internal/central/httpapi/handlers.go`, `internal/central/db/store.go`).
- **Internal Observability:** Expose Prometheus `/metrics` (pgxpool stats, sample ingest rate, WS connections/drops, Redis hit/error rate, alert delivery latency/failures, probe backlog depth) and add `statement_timeout` + composite `(target_id, time DESC)` indexes.
- **Automated CI Pipeline:** Add GitHub Actions workflows running `make test-go` (`-race`), `make test-web`, `make codegen` drift check, and Playwright + Axe accessibility E2E (`deploy/tests/verify-e2e.mjs`).
- **Data Lifecycle:** Add retention policies for `mtr_snapshots` and resolved `incidents`, plus `RollingCache` sharding and evicted-key pruning.

### Wave 4 — Product Expansion (v2.0)
- **Multi-User RBAC & Audit Log:** Unlimited user accounts across roles with an immutable administrative audit trail (settings, ACL, target, probe, and alert changes).
- **Automated SLA & Uptime Reporting:** Scheduled and on-demand monthly/weekly availability & latency percentile exports (PDF/CSV) per target or group.
- **Public Status Pages & Recurring Maintenance Windows:** Customer-facing grouped status dashboards and calendar-based recurring maintenance suppression.
- **ISP Path Intelligence:** ASN / PeeringDB / GeoIP enrichment on MTR hops and route-change diff alerts between consecutive snapshots.
