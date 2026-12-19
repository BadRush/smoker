# Smoker High Availability (HA) Deployment Guide

Smoker supports **Active-Passive Warm Standby** High Availability across two separate Proxmox hosts, data centers, or a hybrid on-prem VM + cloud VPS topology — with **no shared storage (Ceph/NFS)** and **no external DNS provider lock-in**.

Your domain can stay on your **ISP's own authoritative DNS pointing to a single public IP**, while PostgreSQL 16 streaming replication keeps a Warm Standby node continuously synced over an encrypted site-to-site WireGuard tunnel.

---

## 1. Architecture Overview

```text
                ISP Authoritative DNS (Single Public IP)
                     smoker.isp.net  A  203.0.113.10
                                    |
                                    v
              +-------------------------------------------+
              |  ISP Edge LB (HAProxy/Nginx) OR BGP /32   |
              |   Health check: GET /readyz               |
              |     200 OK -> Primary   |  503 -> Standby |
              +--------------+----------------------------+
                             |
             +---------------+---------------+
             | (Active)                      | (Standby: 503)
             v                               v
+----------------------------+    +----------------------------+
|  VM A — Proxmox / Site A   |    |  VM B — Proxmox / Site B   |
|  [PRIMARY]                 |    |  [WARM STANDBY]            |
|                            |    |                            |
|  smoker-gateway (Caddy 2)  |    |  smoker-gateway (Caddy 2)  |
|  smoker-web (Next.js)      |    |  smoker-web (Next.js)      |
|  smoker-central (PRIMARY)  |    |  smoker-central (STANDBY)  |
|   /healthz -> 200 (primary)|    |   /healthz -> 200 (standby)|
|   /readyz  -> 200 (primary)|    |   /readyz  -> 503 (standby)|
|   PG Advisory Lock: HELD   |    |   /api/*, /ws/* -> 503     |
|  smoker-probe-local (SiteA)|    |  probe-local: DISABLED     |
|  smoker-db (PG16 Primary)  |    |  probe-standby (Site B)*   |
+-------------+--------------+    +-------------+--------------+
              |                                 ^
              |  PG16 Streaming Replication     |
              |  (scram-sha-256, 4GB WAL cap)   |
              +======== WireGuard wg0 ==========+
                   10.99.0.1  <---->  10.99.0.2

Remote Probes (Sites C, D, ...)
  - Outbound WSS to wss://smoker.isp.net/ws/probe (optional CENTRAL_URLS fallback)
  - Local SQLite WAL ring-buffer (168h / 1024 MB) guarantees zero telemetry gaps during failover
```

*\*Optional `--profile standby-probe`: VM B can actively monitor targets from Site B while VM A is Primary, and automatically switch to local loopback `ws://127.0.0.1:18080/ws/probe` if VM B is promoted.*

### Split-Brain Fencing & Standby Guarantees

When `HA_MODE=active_passive` is enabled on `smoker-central`:

1. **PostgreSQL Recovery Gate (`pg_is_in_recovery()`):** While `smoker-db` is a Hot Standby, Central strictly remains in `standby` role — never running schema migrations, alert evaluation, staleness updates, or accepting writes.
2. **Session-Pinned Advisory Lease (`0x534D4B5248410001`):** Even if two Central processes ever point at the same writable database, only the holder of the PostgreSQL session advisory lock enters `primary` role.
3. **Clean Standby Rejection (`503`):** While in `standby`, `/healthz` returns `200 OK` (so Docker keeps containers healthy and warm), while `/readyz`, `/api/*`, `/ws/probe`, and `/ws/live` return `503 Service Unavailable` with `Retry-After: 5`.
4. **Instant Self-Promotion:** The moment `smoker-db` on VM B is promoted (`pg_promote()`), `smoker-central` detects `pg_is_in_recovery() = false` within ~2 seconds, runs idempotent migrations, warms its rolling cache, reloads runtime ingress/ACL/auth state from the replicated DB, acquires the advisory lock, and flips `/readyz` to `200 OK`.
5. **Bounded Disk Protection:** `docker-compose.ha-primary.yml` enforces `max_slot_wal_keep_size=4096MB` so a prolonged Standby outage can never fill VM A's disk.

---

## 2. Single Public IP Failover & TLS (No Cloudflare Required)

Keep your existing ISP DNS record (`smoker.isp.net -> single public IP`) unchanged and pick one of these traffic-steering patterns:

### Traffic Steering Options

| Method | Best For | Cutover Time | Notes |
| :--- | :--- | :--- | :--- |
| **HAProxy / Nginx Edge LB** | Most ISPs & data centers | ~3–6 seconds | Health-check `GET /readyz` (`expect status 200`); automatically routes all HTTP/HTTPS & WebSocket traffic to whichever VM is Primary. |
| **BGP / OSPF `/32` Loopback** | Multi-site ISP core routing | ~3–10 seconds | Advertise the single `/32` VIP from Site A (higher local-pref / lower MED) and Site B (backup), or gate announcement via ExaBGP/FRR checking `/readyz`. |
| **Probe `CENTRAL_URLS` Fallback** | Extra resilience for probes | ~1–2 seconds | Set `CENTRAL_URLS=wss://smoker.isp.net/ws/probe,ws://10.99.0.2:8080/ws/probe` on probes so they rotate straight to VM B over VPN even if edge routing lags. |

#### Example HAProxy Backend Snippet (Health-Checking `/readyz`)

```haproxy
backend smoker_backends
    mode http
    option httpchk GET /readyz
    http-check expect status 200
    timeout tunnel 1h
    server smoker-a 10.99.0.1:8080 check inter 3s fall 2 rise 2
    server smoker-b 10.99.0.2:8080 check inter 3s fall 2 rise 2 backup
```

### TLS Certificate Options

1. **Recommended — Custom PEM / Wildcard Certificate (`/settings?tab=domain`):**
   Upload your PEM cert + key in Smoker's Settings UI. Smoker encrypts and stores it in PostgreSQL (`ingress_settings`), so **streaming replication automatically replicates the certificate to VM B** (requires identical `APP_ENCRYPTION_KEY` in `.env` on both VMs).
2. **Upstream LB TLS Termination (`--access nginx`):**
   Terminate TLS at your ISP HAProxy/Nginx edge and forward HTTP + WebSocket upgrades (`Upgrade`/`Connection`) to VM A / VM B `:8080`.
3. **Embedded Caddy ACME HTTP-01 (`--access domain`):**
   Either periodically `rsync` the `caddy_data` volume from VM A → VM B over WireGuard, or let Caddy on VM B automatically request a fresh Let's Encrypt certificate ~5 seconds after the single public IP moves to VM B.

### Running HA Behind Cloudflared Zero Trust Tunnel (`--access tunnel`)

Never run `smoker-cloudflared` simultaneously on **both** VM A (Primary) and VM B (Standby) with the **same** `CLOUDFLARE_TUNNEL_TOKEN` — Cloudflare Edge round-robins across tunnel connectors without checking `/readyz`, which would send ~50% of requests to Standby (`503`).

Smoker's HA scripts handle this safely out of the box:
- **Pattern 1 — Shared Tunnel Token (Free, Automatic via Scripts):** `setup.sh`, `ha-init-standby.sh`, and `update.sh` automatically keep `smoker-cloudflared` **stopped** on Warm Standby nodes. When VM A fails and you run `./scripts/ha-promote.sh` on VM B, `ha-promote.sh` waits for `/readyz = 200 OK` and then automatically starts `smoker-cloudflared`, switching Cloudflare Edge traffic to VM B within ~2–5 seconds with zero DNS edits.
- **Pattern 2 — Separate Per-Node Tunnels + Cloudflare Load Balancer:** If each VM has its own distinct Tunnel behind a Cloudflare Load Balancer health-checking `GET /readyz`, pass `--no-tunnel-start` to `ha-promote.sh`.
- PostgreSQL streaming replication (`5432`) still runs over internal routing or WireGuard — never through HTTP tunnel ingress.

---

## 3. Probe Design in HA (`probe-local`, `probe-standby`, & Remote Probes)

### Why `probe-local` Is Disabled on VM B
`probe-local` on VM A records telemetry from **Facility A's network vantage point**. Because VM B replicates VM A's database, enabling `probe-local` on VM B would cause Facility B to report under Facility A's probe ID and corrupt historical latency baselines.

`docker-compose.ha-standby.yml` permanently disables `probe-local` on VM B (`LOCAL_PROBE_AUTO_ENROLL=false`, `HA_DISABLE_LOCAL_PROBE=true`), **even after VM B is promoted to Primary**.

### Using the Standby VM as a Facility-B Probe (`--profile standby-probe`)
To avoid letting VM B sit idle while VM A is Primary, register a dedicated probe in `/probes` (e.g., `Facility-B Probe`) and enable the built-in `probe-standby` profile on VM B:

```env
STANDBY_PROBE_TOKEN=<token_from_primary_probes_ui>
STANDBY_PROBE_CENTRAL_URLS=wss://smoker.isp.net/ws/probe,ws://127.0.0.1:18080/ws/probe
```

- **Normal operation (VM A = Primary):** `probe-standby` pushes Facility B telemetry to VM A via `wss://smoker.isp.net/ws/probe`.
- **Failover (VM B promoted to Primary):** `probe-standby` automatically switches to local loopback `ws://127.0.0.1:18080/ws/probe` with zero data loss.

### Why Regular Remote Probes Do Not Act as Central Backups
Remote probes are intentionally ultra-lightweight (~30–60 MB RAM, outbound-only, zero inbound ports, no DB credentials or `APP_ENCRYPTION_KEY`). They buffer up to `168 hours` (`1024 MB`) of samples in a local SQLite WAL file and flush automatically when either Primary or promoted Standby accepts `/ws/probe`. Replicating TimescaleDB should only happen between trusted Core NOC Central VMs.

---

## 4. Phase 1 Step-by-Step Deployment

### Prerequisites
1. **Encrypted Private Link:** Configure a site-to-site WireGuard tunnel between VM A (`10.99.0.1/24`) and VM B (`10.99.0.2/24`).
2. **Firewall Hardening:** Never bind PostgreSQL (`5432`) to `0.0.0.0`. Allow TCP `5432` strictly on `wg0` between `10.99.0.1` and `10.99.0.2`.
3. **Consistent Repo Version:** Clone the same Smoker version/branch on both VMs.

### Step 1 — Configure VM A as HA Primary

`./scripts/setup.sh` lets you choose **Standalone**, **HA Primary**, or **HA Warm Standby** both during a fresh installation and when re-running on an existing Standalone installation (all existing secrets and data are preserved).

**Interactive (fresh or converting an existing Standalone node):**
```bash
./scripts/setup.sh
# Choose: 1) Central Server -> 2) HA Primary
```

**Non-interactive (or run directly on an already-installed VM A):**
```bash
# Option A: via setup.sh
./scripts/setup.sh --role central --ha primary \
  --ha-bind-ip 10.99.0.1 \
  --ha-peer-cidr 10.99.0.2/32 \
  --access nginx --domain smoker.isp.net --bind 0.0.0.0 --yes

# Option B: convert an existing running Standalone VM A directly
./scripts/ha-init-primary.sh --bind-ip 10.99.0.1 --peer-cidr 10.99.0.2/32
```

Verify VM A is Primary:
```bash
./scripts/ha-status.sh
# Central     : /healthz={"role":"primary","status":"ok"} | /readyz={"role":"primary","status":"ok"}
# TimescaleDB : PRIMARY (writable)
```

### Step 2 — Configure VM B as HA Warm Standby

1. Run setup on VM B to build images and generate `.env` (choosing **HA Warm Standby**):
   ```bash
   ./scripts/setup.sh --role central --ha standby \
     --ha-bind-ip 10.99.0.2 \
     --access nginx --domain smoker.isp.net --bind 0.0.0.0
   ```
   *(Optionally provide `STANDBY_PROBE_TOKEN` during setup to activate `--profile standby-probe`.)*

2. **Copy shared cryptographic & DB secrets from VM A `.env` to VM B `.env`** (over SSH/SCP — never over plaintext):
   - `POSTGRES_DB`, `POSTGRES_USER`, `POSTGRES_PASSWORD`
   - `JWT_SECRET` *(keeps logged-in browser sessions valid across failover)*
   - `APP_ENCRYPTION_KEY` *(required to decrypt Telegram tokens, webhooks, and custom PEM certs on VM B)*
   - `REPLICATOR_USER`, `REPLICATOR_PASSWORD`
   - `NOC_TV_KIOSK_TOKEN` *(if set, keeps `/tv` kiosk cookies valid across failover)*

3. Stream the initial basebackup and start the Warm Standby stack:
   ```bash
   ./scripts/ha-init-standby.sh --primary-host 10.99.0.1 --bind-ip 10.99.0.2
   ```

### Step 3 — Verify Replication Health

Run on **both** VM A and VM B:
```bash
./scripts/ha-status.sh
```
- **VM A:** Shows active replica in `pg_stat_replication` with `state = streaming` and near-zero `replay_lag_bytes`.
- **VM B:** Shows `TimescaleDB : STANDBY`, `/healthz = {"role":"standby","status":"ok"}`, `/readyz = HTTP_503_OR_ERR`, and `pg_stat_wal_receiver` `status = streaming`.

### Step 4 — Configure Remote Probes (Optional Multi-URL Failover)

If all probes use your single public IP / domain behind HAProxy or BGP, their existing `CENTRAL_URL=wss://smoker.isp.net/ws/probe` already works seamlessly. To add a direct VPN/standby fallback URL as well:

```bash
./scripts/setup.sh --role probe \
  --central-urls "wss://smoker.isp.net/ws/probe,ws://10.99.0.2:8080/ws/probe" \
  --probe-token "<PROBE_TOKEN>" --yes
```

---

## 5. Operations Runbook

### Failover (Promote VM B When VM A Is Down)

> **Split-Brain Rule:** Always verify VM A is powered off, stopped, or network-fenced before promoting VM B.

```bash
# On VM B (Warm Standby):
./scripts/ha-promote.sh --check-primary-url http://10.99.0.1:8080/readyz
```

What happens automatically:
1. Confirms VM A is unreachable and executes `SELECT pg_promote(wait => true, wait_seconds => 30);`.
2. Updates `HA_ROLE=primary` in VM B's `.env` (preserving `HA_DISABLE_LOCAL_PROBE=true`).
3. Within ~2 seconds, `smoker-central` detects writable DB, runs migrations, warms `RollingCache`, reloads ingress/ACL/auth state, acquires the HA advisory lock, and flips `/readyz` from `503` → `200 OK`.
4. Your edge LB / BGP route shifts the single public IP to VM B; Remote Probes reconnect and flush their SQLite WAL buffers with zero chart gaps.

### Rejoining Recovered VM A as Standby (and Optional Failback)

Once VM A is repaired, **do not start its old Primary database directly** — re-attach it as a Standby of VM B:

```bash
# 1. On VM B (current Primary): open replication access for VM A
./scripts/ha-init-primary.sh --bind-ip 10.99.0.2 --peer-cidr 10.99.0.1/32

# 2. On VM A (recovered host): wipe stale PGDATA and stream fresh replica from VM B
./scripts/ha-init-standby.sh --primary-host 10.99.0.2 --bind-ip 10.99.0.1
```

If you later want to fail back to VM A during a maintenance window:
1. Stop Smoker cleanly on VM B (`docker compose -f docker-compose.yml -f docker-compose.ha-standby.yml stop central db`).
2. Promote VM A (`./scripts/ha-promote.sh --force`).
3. Re-enable replication on VM A (`./scripts/ha-init-primary.sh --bind-ip 10.99.0.1 --peer-cidr 10.99.0.2/32`) and re-attach VM B (`./scripts/ha-init-standby.sh --primary-host 10.99.0.1 --bind-ip 10.99.0.2`).

### Upgrading HA Nodes

Always upgrade **Standby first**, then **Primary**:

```bash
# 1. On Standby (VM B) — auto-detects HA overlay, skips pg_dump, verifies /healthz
./scripts/update.sh

# 2. On Primary (VM A) — takes pg_dump backup, auto-detects HA overlay, verifies /readyz
./scripts/update.sh
```

---

## 6. Phase 2 Blueprint: Zero-Touch Auto-Failover (~15–30s RTO)

In a **2-node** setup across separate facilities, automatic failover without a tie-breaker is unsafe: if the WireGuard link drops while both sites are alive, both nodes would think the peer is dead and cause split-brain.

Because Smoker Central already reacts natively to `pg_is_in_recovery()` + PostgreSQL advisory locks + role-aware `/readyz`, upgrading later to **automatic ~15–30 second failover** requires **zero Smoker application code changes**:

1. Provision a lightweight **3rd-node Witness** (e.g., 1 vCPU / 512 MB RAM VM or LXC in a third zone/VPS) running **etcd** (Raft quorum = 2 of 3).
2. Manage TimescaleDB on VM A and VM B with **Patroni** backed by the 3-node etcd cluster (replacing manual `ha-promote.sh`).
3. Keep your existing **single public IP HAProxy/Nginx LB or ExaBGP** polling `GET /readyz`.
4. When VM A fails, Patroni elects and promotes VM B automatically within ~15s → `smoker-central` flips `/readyz` to `200 OK` within ~2s → LB shifts traffic and probes drain their SQLite buffers automatically.
