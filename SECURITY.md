# Security Policy

## Built-In Security Controls

- **Encryption at Rest (`AES-256-GCM`)**: Sensitive configuration secrets — Telegram bot tokens, Webhook secrets, TV Kiosk tokens, Cloudflare DNS-01 API tokens, and Custom TLS private keys — are encrypted using `APP_ENCRYPTION_KEY` before being persisted to PostgreSQL.
- **Embedded Caddy 2 Gateway, Strict Domain-Only Mode & Anti-Spoofing**:
  - When a canonical domain is enabled in `/settings?tab=domain`, `smoker-gateway` (Caddy 2) enforces TLS 1.2+/1.3 (`strict_sni_host`), OWASP security headers + CSP, and rejects direct IP or foreign `Host` requests with `403 Forbidden` (preserving only the kernel-bound loopback listener `127.0.0.1:18080 -> :8081` for `smoker-probe-local` and SSH tunnel recovery).
  - Forwarded headers (`X-Forwarded-For`, `X-Real-IP`, `CF-Connecting-IP`, `X-Forwarded-Proto`) are trusted exclusively from configured `trusted_proxy_cidrs` using right-to-left `XFF` parsing (`TrustedProxyMatcher`) to prevent IP spoofing against login rate limiters and ACLs.
  - WebSocket upgrades on `/ws/live` enforce strict `Origin` matching against the canonical domain / request host.
- **Network IP/CIDR Access Control (`/settings?tab=acl`)**:
  - Supports IPv4 and IPv6 CIDR allowlists enforced at both Caddy (L7) and Central API middleware across independent zones: Web UI/API (`web_allow_cidrs`), NOC TV Display (`follow_web` / `custom` / `open`), Probe WebSocket (`any` / `custom`), and Public Share toggle (`allow_public_share`).
  - Includes self-lockout protection against accidentally blocking the administrator's current client IP, while keeping `127.0.0.1:18080` exempt for local probe continuity and emergency SSH recovery.
- **Authentication, RBAC & Session Hardening**:
  - Supports three roles: **`admin`** (full system, probe, channel, domain, and security administration), optional **`operator`** (day-to-day target, alert rule, maintenance mute, incident ack/close, manual MTR, and share-link operations), and optional **`readonly`** (authenticated view-only dashboard access).
  - Passwords are stored using **Argon2id** / **bcrypt**, and sessions use signed `HttpOnly` JWT cookies (`JWT_SECRET`).
  - **Immediate Session Revocation**: every JWT carries a `session_version` verified on HTTP requests and WebSocket connections — changing a password, username, or role, or disabling the secondary user, immediately invalidates all active sessions for that account.
  - **CSRF & Brute-Force Protection**: all state-changing API requests (`POST`, `PUT`, `PATCH`, `DELETE`) enforce Origin validation, and login / DNS preflight endpoints are protected by per-IP rate limiting.
- **Probe Authentication (`SHA-256` Token Hashing)**: Remote probes connect outbound-only to `/ws/probe` using a bearer token that is displayed once at enrollment and stored exclusively as a SHA-256 hash.
- **TV Display Endpoint Isolation (`/api/tv/*` & `NOC_TV_KIOSK_TOKEN`)**:
  - When `NOC_TV_ALLOW_UNAUTH=true`, unauthenticated access is strictly **read-only** and limited to wallboard endpoints (`GET /api/tv/matrix`, `GET /api/tv/series`, `GET /api/tv/presets`, `GET /api/tv/targets/{id}/mtr`, and `GET /ws/live?scope=tv`).
  - When `NOC_TV_KIOSK_TOKEN` is configured (in `.env` or live via `/settings?tab=tv`), `/api/tv/*` and `/ws/live?scope=tv` require a one-time `/tv?key=<token>` activation that sets a 365-day `HttpOnly` cookie (`smoker_tv_kiosk`) without granting access to any dashboard or administrative APIs.
  - Triggering manual MTR (`POST /api/tv/targets/{id}/mtr/run`) **always requires an authenticated `admin` or `operator` session** (`401` for unauthenticated guests, `403` for `readonly`). All management routes and preset writes require `admin` (or `operator` where permitted by RBAC).
- **Isolated Read-Only Share Links (`/share/[token]`)**:
  - Protected by domain-separated, stateless HMAC-signed tokens scoped to a single target and bounded by a configurable expiration TTL.
  - Guests on `/share/[token]` can view live/historical graphs, copy PNG evidence, and inspect read-only Auto-MTR history via target-locked endpoints (`/api/share/series`, `/api/share/mtr`, `/ws/live?scope=share`) with zero access to other targets, manual MTR, or navigation controls.

## Production Deployment Recommendations

1. **Replace all default secrets** in `.env` (`POSTGRES_PASSWORD`, `ADMIN_PASSWORD`, `JWT_SECRET`, `APP_ENCRYPTION_KEY`, `LOCAL_PROBE_TOKEN`) with strong random values (`>= 32` characters for `JWT_SECRET` and `APP_ENCRYPTION_KEY`) before exposing Smoker.
2. **Enable HTTPS/TLS** via embedded Caddy 2 (`./scripts/setup.sh --role central --access domain`), Cloudflare Tunnel, or a TLS-terminating reverse proxy, and keep `COOKIE_SECURE=auto` (or `true`).
3. **Restrict public `/tv` exposure**: if `/tv` is reachable outside a trusted LAN, configure a strong `NOC_TV_KIOSK_TOKEN` in `/settings?tab=tv`, disable unauthenticated access (`NOC_TV_ALLOW_UNAUTH=false`), or restrict `/tv` via IP/CIDR ACL in `/settings?tab=acl`.
4. **Use least-privilege accounts**: configure the optional `operator` or `readonly` user in `/settings?tab=acl` for day-to-day NOC staff instead of sharing the primary `admin` password.
5. **Keep PostgreSQL internal**: never publish port `5432` to the host network; restrict database access strictly to the internal Docker network.

## Reporting a Vulnerability

If you discover a security vulnerability in Smoker, please **do not** open a public GitHub issue. Report it privately through **GitHub Security Advisories** at [BadRush/smoker](https://github.com/BadRush/smoker/security) so it can be investigated and patched before public disclosure.
