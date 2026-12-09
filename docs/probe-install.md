# Remote Probe Installation & Multi-Instance Guide

This guide covers prerequisites, enrollment workflow, single- and multi-container **Remote Probe (`smoker-probe`)** deployments on Linux hosts, day-2 upgrades, and troubleshooting.

> **Note:** When deploying **Smoker Central**, the built-in *Local Central Probe* (`smoker-probe-local`) is automatically provisioned and started by `./scripts/setup.sh --role central`. Use this guide to add additional **Remote Probes** at branch offices, external VPS nodes, or multi-homed ISP vantage points.

---

## 1. Prerequisites

### Central Server Side
- **Smoker Central** is running and its `/ws/probe` WebSocket endpoint is reachable **outbound** from the probe host:
  - **Public Domain (Embedded Caddy Auto-TLS / Cloudflare Tunnel / External Nginx):** `wss://<central-domain>/ws/probe`
  - **Private LAN / WireGuard / VPN / Routed IP:** `ws://<central-ip>:8080/ws/probe`
- A **One-Time Probe Token** generated in the Central UI under **Probes (`/probes`)**.
- If **Probe IP ACL** (`probe_acl_mode = custom`) is enabled in `/settings?tab=acl`, ensure the probe host's egress IP/CIDR is included in `probe_allow_cidrs`.

### Remote Probe Host (Linux)
- **OS:** Linux (probe containers run with `network_mode: host` and `cap_add: [NET_RAW]` for raw ICMP & Auto-MTR sockets).
- **Network Connectivity:** Requires **outbound-only** TCP access to Central (`443/tcp` for `wss://` or `8080/tcp` for `ws://`). Probe containers **never publish inbound ports**, making them safe behind NAT, CGNAT, and strict firewalls.
- **Required Software (Docker — Recommended):**
  - `git`
  - **Docker Engine** & **Docker Compose v2** (`docker compose version`)
- **Disk Space:** At least ~1–2 GB free for the container image and SQLite WAL store-and-forward buffer (`/data`, default `MAX_BUFFER_MB=1024`, retention `MAX_BUFFER_HOURS=168` hours).
- **IPv6 (Optional):** Required on the host only if monitoring `icmp6`, `tcp6`, `http6`, or `dns6` targets.

---

## 2. Deployment Flow

```text
[1. Central UI: /probes -> Add Probe]
               |
               v  (Copy PROBE_TOKEN & Central WebSocket URL)
[2. Probe Host: git clone Smoker repository]
               |
               v
[3. Run ./scripts/setup.sh --role probe]
               |  +- Generates .probe.env + builds & starts smoker-probe
               v
[4. Probe connects outbound to /ws/probe]
               |  +- Receives target config_sync & streams samples
               v
[5. Verify "Online" status in Central UI (/probes)]
```

---

## 3. Step-by-Step Installation

### Step 1 — Enroll the Probe & Copy Token in Central UI
1. Log in to **Smoker Central** as an **Admin** and navigate to **Probes** (`/probes`).
2. Click **Add Probe**.
3. Enter **Name**, **Location Label**, and **ISP / ASN**, then save.
4. In the **Probe Enrolled** dialog, select the **Uplink Path**:
   - **Domain / Cloudflared / Nginx (WSS)** for HTTPS/WSS domains.
   - **Routed / LAN / VPN IP (Direct WS)** for direct internal IP connections.
5. Copy the generated **One-Line Setup Command** (or save `PROBE_TOKEN`). Plaintext tokens are shown **only once** upon creation.

### Step 2 — Clone the Repository on the Probe Host
SSH into the Linux probe server, verify Docker and Git are installed, and clone Smoker:

```bash
git clone https://github.com/BadRush/smoker.git
cd smoker
```

### Step 3 — Run the Probe Setup Script

#### Option A: Non-Interactive (One-Liner from Central UI)
Substitute the URL and token copied in Step 1:

- **Via Public Domain (Embedded Caddy / Cloudflared / Nginx SSL):**
  ```bash
  ./scripts/setup.sh \
    --role probe \
    --central-url "wss://smoker.example.com/ws/probe" \
    --probe-token "<PROBE_TOKEN>" \
    --yes
  ```

- **Via Private LAN / VPN / Routed IP:**
  ```bash
  ./scripts/setup.sh \
    --role probe \
    --central-url "ws://10.10.0.5:8080/ws/probe" \
    --probe-token "<PROBE_TOKEN>" \
    --yes
  ```

> Add `--tls-skip-verify` if Central uses an internal CA or self-signed TLS certificate.

#### Option B: Interactive Wizard
```bash
./scripts/setup.sh
```
Choose **`2) Remote Probe`**, select the uplink transport (`wss://` or `ws://`), and paste your `PROBE_TOKEN`.

The script automatically writes `.probe.env` (`chmod 600`), builds the probe image from [`deploy/docker/probe.Dockerfile`](../deploy/docker/probe.Dockerfile), and starts `smoker-probe` using [`deploy/docker/probe-agent.compose.yml`](../deploy/docker/probe-agent.compose.yml).

### Step 4 — Verify Connectivity
Follow the container logs on the probe host:

```bash
docker logs -f smoker-probe
```

Confirm there are no handshake or authentication errors and that targets are synced. Return to `/probes` in the Central UI — the probe status will transition to **Online**.

---

## 4. Day-2 Operations (Updates, Token Rotation & Troubleshooting)

### Updating the Probe Agent
Run from the `smoker` directory on the probe host:

```bash
./scripts/update.sh --role probe
```

Both `.probe.env` and the SQLite WAL buffer volume (`probe_remote_data`) are preserved across upgrades.

### Rotating a Lost or Compromised Probe Token
1. Open `/probes` in the Central UI and click **Rotate Token** on the target probe.
2. Update `PROBE_TOKEN` in `.probe.env` (or `.probe.<instance>.env`) on the probe host.
3. Recreate the container:
   ```bash
   docker compose -f deploy/docker/probe-agent.compose.yml --env-file .probe.env up -d --force-recreate
   ```

### Quick Troubleshooting

| Symptom | Common Cause & Resolution |
| :--- | :--- |
| `uplink ws handshake rejected` (`401`) | Invalid, expired, or rotated `PROBE_TOKEN`. Rotate the token in `/probes`, update `.probe.env`, and recreate the container. |
| `uplink ws handshake rejected` (`403`) | Central's **Probe IP ACL** (`probe_acl_mode = custom`) or **Strict Domain-Only** policy rejected the request. Allow the probe's egress IP/CIDR in `/settings?tab=acl` and connect via the canonical domain (`wss://`). |
| TLS handshake failure on `wss://` | Self-signed/internal certificate or DNS not yet propagated. For internal TLS, set `PROBE_TLS_INSECURE_SKIP_VERIFY=true` in `.probe.env` and recreate the container. |
| `init icmp prober failed` / permission denied | Ensure the probe is launched with [`deploy/docker/probe-agent.compose.yml`](../deploy/docker/probe-agent.compose.yml), which grants `cap_add: [NET_RAW]` and `network_mode: host`. |
| Probing continues while uplink is down | Expected behavior — samples buffer locally in SQLite WAL (`/data/buffer.db`) up to `MAX_BUFFER_MB` / `MAX_BUFFER_HOURS` and drain automatically once connectivity recovers. |

---

## 5. Multi-Container Probes on a Single Host (Multi-Public-IP via 1:1 NAT)

To monitor the same destinations (for example, `app.example.com`) from **multiple public IPs or ISP prefixes** using a **single Linux host** and **one upstream router/gateway** — without running containers or polling scripts on the router itself — run multiple lightweight `smoker-probe` instances on the Linux host and map each instance's source IP via `1:1 src-nat`.

> **Operational Note:** If co-locating probes on a multipurpose host (such as a `backup-node`), apply traffic shaping or bandwidth caps to background jobs so heavy disk/network I/O does not skew RTT measurements.

### Prepare Probes in Smoker Central UI
Create a separate probe entry under **`/probes` → Add Probe** for each public egress IP:
- `Probe-PubIP-1` (`TOKEN_1`)
- `Probe-PubIP-2` (`TOKEN_2`)
- `Probe-PubIP-3` (`TOKEN_3`)

### Option A — `network_mode: host` + Secondary IPs & `--source-ip` (Recommended)
Assign secondary private IPs (e.g., `10.10.0.201`, `10.10.0.202`, `10.10.0.203`) on the Linux host interface facing your gateway, then provision each instance with `--instance` and `--source-ip`:

```bash
./scripts/setup.sh --role probe \
  --instance pub1 \
  --source-ip 10.10.0.201 \
  --central-url "wss://smoker.example.com/ws/probe" \
  --probe-token "<TOKEN_1>" \
  --yes

./scripts/setup.sh --role probe \
  --instance pub2 \
  --source-ip 10.10.0.202 \
  --central-url "wss://smoker.example.com/ws/probe" \
  --probe-token "<TOKEN_2>" \
  --yes
```

- Each instance gets an isolated env file (`.probe.pub1.env`, `.probe.pub2.env`), container name (`smoker-probe-pub1`, `smoker-probe-pub2`), SQLite buffer volume, unique `ICMP ID`, and source-bound probing across `ICMP`, `MTR`, `TCP`, `HTTP`, and `DNS` (while the WebSocket uplink to Central continues using the OS default route).
- Pass `--source-ip6` as well when binding distinct IPv6 source addresses.

### Option B — Docker `macvlan` (`probe-macvlan.compose.yml`)
If you prefer not to add secondary IPs directly on the host OS, create a Docker `macvlan` network attached to the host NIC (e.g., `eth0`) and deploy with `--macvlan-net` and `--macvlan-ip`:

```bash
docker network create -d macvlan \
  --subnet=10.10.0.0/24 --gateway=10.10.0.1 \
  -o parent=eth0 smoker_macvlan

./scripts/setup.sh --role probe \
  --instance pub1 \
  --macvlan-net smoker_macvlan \
  --macvlan-ip 10.10.0.201 \
  --central-url "wss://smoker.example.com/ws/probe" \
  --probe-token "<TOKEN_1>" \
  --yes
```

### Example 1:1 `src-nat` Configuration (MikroTik RouterOS)
On the upstream router (single gateway `10.10.0.1`), map each probe source IP to its assigned public IP **above** any generic `masquerade` rule:

```routeros
/ip firewall nat
add chain=srcnat src-address=10.10.0.201 action=src-nat to-addresses=<PUBLIC_IP_PREFIX_A> comment="Smoker Probe Pub1"
add chain=srcnat src-address=10.10.0.202 action=src-nat to-addresses=<PUBLIC_IP_PREFIX_B> comment="Smoker Probe Pub2"
add chain=srcnat src-address=10.10.0.203 action=src-nat to-addresses=<PUBLIC_IP_PREFIX_C> comment="Smoker Probe Pub3"
```

### Bulk-Updating All Probe Instances
To upgrade every probe instance on a multi-container host at once, run:

```bash
./scripts/update.sh --role probe
```

The updater builds `smoker-probe:latest` **once** and restarts every discovered instance (`.probe.env` and `.probe.*.env`) sequentially while preserving each instance's SQLite buffer. Pass `--instance pub1` to update a single instance only.
