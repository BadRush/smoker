import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import ClusterPage from "./page";
import type { ClusterStatus, Probe } from "@/lib/api";

const mockRouter = { replace: vi.fn(), push: vi.fn() };

vi.mock("next/navigation", () => ({
  useRouter: () => mockRouter,
  usePathname: () => "/cluster",
}));

function makeProbe(overrides: Partial<Probe>): Probe {
  return {
    id: "00000000-0000-7000-8000-000000000001",
    name: "CYBER-JK1",
    location_label: "DC Cyber 1",
    isp_asn: "",
    is_local: true,
    status: "online",
    pending_backlog_count: 0,
    clock_offset_ms: 0.2,
    last_seen_at: "2026-12-19T12:00:00Z",
    agent_version: "v1.4.1",
    ip_address: "103.28.14.10",
    peer_ip: "",
    assigned_target_count: 3,
    monitored_target_count: 15,
    created_at: "2026-12-19T00:00:00Z",
    ...overrides,
  };
}

function makeStatus(overrides?: Partial<ClusterStatus>): ClusterStatus {
  return {
    collected_at: "2026-12-19T12:30:00Z",
    ha: {
      mode: "standalone",
      role: "primary",
      in_recovery: false,
      advisory_lock_held: false,
      advisory_lock_key: "0x534D4B5248410001",
      db_bind_addr: "127.0.0.1",
      db_port: 5432,
      peer_cidr: "",
      max_slot_wal_keep_mb: 0,
      replicas: [],
      slots: [],
    },
    central: {
      version: "v1.4.1",
      uptime_sec: 3900,
      go_version: "go1.24.2",
      goroutines: 42,
      mem_alloc_bytes: 28 * 1024 * 1024,
      cache_backend: "memory",
      ws_connected_probes: 2,
      ws_connected_clients: 3,
      ingress_mode: "direct",
      domain: "",
      tls_mode: "",
      app_port: 8080,
    },
    database: {
      pg_version: "16.15 (Ubuntu 16.15)",
      db_size_bytes: 150 * 1024 * 1024,
      samples_table_bytes: 54 * 1024 * 1024,
      pool_acquired: 1,
      pool_idle: 3,
      pool_total: 4,
      pool_max: 20,
      raw_retention_days: 14,
      agg_retention_days: 730,
    },
    probes: {
      total: 3,
      online: 2,
      offline: 1,
      backlog_rows: 12,
      worst_clock_skew_ms: 1.3,
    },
    targets: {
      total: 18,
      enabled: 18,
      open_incidents: 0,
    },
    ...overrides,
  };
}

describe("ClusterPage (/cluster 3-tab hub)", () => {
  let probeState: Probe[];
  let statusState: ClusterStatus;
  let deletedIds: string[];

  beforeEach(() => {
    window.history.replaceState(null, "", "/cluster");
    deletedIds = [];
    probeState = [
      makeProbe({}),
      makeProbe({
        id: "00000000-0000-7000-8000-000000000002",
        name: "DC-NAKULA",
        location_label: "Bali",
        is_local: false,
        status: "online",
        agent_version: "v1.4.0",
        ip_address: "10.20.1.8",
        peer_ip: "203.0.113.45",
        assigned_target_count: 2,
        monitored_target_count: 14,
      }),
      makeProbe({
        id: "00000000-0000-7000-8000-000000000003",
        name: "EDGE-SUB1",
        location_label: "Surabaya",
        is_local: false,
        status: "offline",
        agent_version: "v1.4.1",
        ip_address: "45.118.132.20",
        peer_ip: "45.118.132.20",
        pending_backlog_count: 12,
        assigned_target_count: 0,
        monitored_target_count: 12,
      }),
    ];
    statusState = makeStatus();

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = typeof input === "string" ? input : input.toString();
      const method = init?.method ?? "GET";

      if (url === "/api/auth/me") {
        return new Response(
          JSON.stringify({ username: "admin", role: "admin", default_route: "/" }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }

      if (url === "/api/cluster/status" && method === "GET") {
        return new Response(JSON.stringify(statusState), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      if (url === "/api/probes" && method === "GET") {
        return new Response(JSON.stringify(probeState), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      if (url === "/api/settings/domain" && method === "GET") {
        return new Response(
          JSON.stringify({
            ingress_mode: "embedded_tls",
            domain: "smoker.isp.net",
            effective_probe_ws_url: "wss://smoker.isp.net/ws/probe",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }

      if (url === "/api/probes" && method === "POST") {
        const body = JSON.parse(String(init?.body ?? "{}")) as {
          name: string;
          location_label: string;
        };
        const created = makeProbe({
          id: "00000000-0000-7000-8000-000000000009",
          name: body.name,
          location_label: body.location_label,
          is_local: false,
          status: "offline",
          assigned_target_count: 0,
          monitored_target_count: 12,
        });
        probeState.push(created);
        return new Response(
          JSON.stringify({ probe: created, token: "smk_live_cluster_tok" }),
          { status: 201, headers: { "Content-Type": "application/json" } }
        );
      }

      if (url.startsWith("/api/probes/") && method === "PUT") {
        const id = url.split("/").pop() ?? "";
        const body = JSON.parse(String(init?.body ?? "{}")) as {
          name: string;
          location_label: string;
        };
        const idx = probeState.findIndex((p) => p.id === id);
        if (idx >= 0) {
          probeState[idx] = {
            ...probeState[idx],
            name: body.name,
            location_label: body.location_label,
          };
          return new Response(JSON.stringify(probeState[idx]), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          });
        }
      }

      if (url.startsWith("/api/probes/") && method === "DELETE") {
        const id = url.split("/").pop() ?? "";
        deletedIds.push(id);
        probeState = probeState.filter((p) => p.id !== id);
        return new Response(null, { status: 204 });
      }

      return new Response("not found", { status: 404 });
    });
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("renders clean Standalone Status tab by default and clean Standalone HA tab without Fleet/Streaming jargon", async () => {
    const user = userEvent.setup();
    render(<ClusterPage />);

    expect(
      await screen.findByText(/Standalone Primary · All Core Services Operational/i)
    ).toBeInTheDocument();
    expect(screen.getByTestId("central-version-badge")).toHaveTextContent("v1.4.1");
    expect(screen.getByText("STANDALONE")).toBeInTheDocument();
    expect(screen.queryByText(/Probes Fleet/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/telemetry/i)).not.toBeInTheDocument();

    // Switch to HA & Replication tab and verify dynamic Primary/Standby IP snippet editing (no hardcoded 10.99.0.1)
    await user.click(screen.getByTestId("cluster-tab-ha"));
    expect(await screen.findByTestId("cluster-ha-standalone")).toBeInTheDocument();
    expect(screen.getByText(/Single-Node Primary Active & Healthy/i)).toBeInTheDocument();
    expect(screen.getByText(/Enable Active-Passive High Availability/i)).toBeInTheDocument();
    expect(screen.queryByText(/10\.99\.0\.1/)).not.toBeInTheDocument();

    await user.type(screen.getByLabelText(/Primary Private IP/i), "172.16.10.5");
    await user.type(screen.getByLabelText(/Standby Private IP/i), "172.16.20.5");
    expect(screen.getByText(/--ha-bind-ip 172\.16\.10\.5 --ha-peer-cidr 172\.16\.20\.5\/32/)).toBeInTheDocument();
    expect(screen.getByText(/--primary-host 172\.16\.10\.5 --bind-ip 172\.16\.20\.5/)).toBeInTheDocument();
  });

  it("renders HA Active-Passive synced replica, auto-fills live Primary/Standby IPs in runbook & probe CENTRAL_URLS", async () => {
    statusState = makeStatus({
      ha: {
        mode: "active_passive",
        role: "primary",
        in_recovery: false,
        advisory_lock_held: true,
        advisory_lock_key: "0x534D4B5248410001",
        db_bind_addr: "10.50.0.10",
        db_port: 5432,
        peer_cidr: "10.50.0.11/32",
        max_slot_wal_keep_mb: 4096,
        replicas: [
          {
            application_name: "walreceiver",
            client_addr: "10.50.0.11",
            state: "streaming",
            sync_state: "async",
            replay_lag_bytes: 0,
            replay_lag_ms: 4,
            write_lag_ms: 2,
          },
        ],
        slots: [
          {
            slot_name: "smoker_standby_1",
            active: true,
            restart_lsn: "0/1400A280",
            wal_retained_bytes: 16 * 1024 * 1024,
            safe_wal_size_bytes: 4080 * 1024 * 1024,
          },
        ],
      },
    });

    const user = userEvent.setup();
    render(<ClusterPage />);

    expect(await screen.findByText("HA PRIMARY · SYNCED")).toBeInTheDocument();
    expect(screen.queryByText(/HA PRIMARY · STREAMING/i)).not.toBeInTheDocument();

    await user.click(screen.getByTestId("cluster-tab-ha"));
    expect(await screen.findByTestId("cluster-ha-active-passive")).toBeInTheDocument();
    expect(screen.getByText("10.50.0.11")).toBeInTheDocument();
    expect(screen.getByText("smoker_standby_1")).toBeInTheDocument();
    expect(screen.getByText("1 Connected")).toBeInTheDocument();
    expect(screen.getByText(/http:\/\/10\.50\.0\.10:8080\/readyz/)).toBeInTheDocument();
    expect(screen.getByText(/--primary-host 10\.50\.0\.10 --bind-ip 10\.50\.0\.11/)).toBeInTheDocument();

    // Probe provisioning auto-prefills HA backup URL from live Standby replica IP
    await user.click(screen.getByTestId("cluster-tab-probes"));
    await user.click(screen.getByRole("button", { name: "Add Probe" }));
    await user.type(screen.getByLabelText("Probe Name *"), "EDGE-AUTO-HA");
    await user.click(screen.getByRole("button", { name: "Create Probe" }));
    expect(await screen.findByText(/Probe Enrolled: EDGE-AUTO-HA/)).toBeInTheDocument();
    expect(
      screen.getAllByText(
        /--central-urls "wss:\/\/smoker\.isp\.net\/ws\/probe,ws:\/\/10\.50\.0\.11:8080\/ws\/probe"/
      ).length
    ).toBeGreaterThan(0);
  });

  it("supports Probe editing without ISP/ASN, disables Remove when targets are assigned, requires typing probe name to remove unassigned probe, and generates CENTRAL_URLS snippet", async () => {
    const user = userEvent.setup();
    render(<ClusterPage />);

    await screen.findByTestId("cluster-status-banner");
    await user.click(screen.getByTestId("cluster-tab-probes"));

    expect(await screen.findByText("DC-NAKULA")).toBeInTheDocument();
    expect(screen.getByText("EDGE-SUB1")).toBeInTheDocument();

    // Probe cards show real versioning + Outdated indicator only on lagging probe, IP address + NAT Peer deduplication, and Synced/queued buffer
    const localCard = screen.getByTestId("probe-card-00000000-0000-7000-8000-000000000001");
    expect(localCard).toHaveTextContent("LOCAL");
    expect(localCard).toHaveTextContent("103.28.14.10");
    expect(localCard).toHaveTextContent("v1.4.1");
    expect(localCard).toHaveTextContent("Synced");
    expect(screen.queryByTestId("probe-outdated-00000000-0000-7000-8000-000000000001")).not.toBeInTheDocument();

    const natCard = screen.getByTestId("probe-card-00000000-0000-7000-8000-000000000002");
    expect(natCard).toHaveTextContent("REMOTE");
    expect(natCard).toHaveTextContent("10.20.1.8");
    expect(natCard).toHaveTextContent("Peer 203.0.113.45");
    expect(natCard).toHaveTextContent("v1.4.0");
    expect(screen.getByTestId("probe-outdated-00000000-0000-7000-8000-000000000002")).toHaveTextContent("Outdated");

    const directRemoteCard = screen.getByTestId("probe-card-00000000-0000-7000-8000-000000000003");
    expect(directRemoteCard).toHaveTextContent("45.118.132.20");
    expect(directRemoteCard).not.toHaveTextContent("Peer 45.118.132.20");
    expect(directRemoteCard).toHaveTextContent("12 queued");

    // Search filters by IP address as well as name/location
    const filterInput = screen.getByLabelText("Filter probes");
    await user.type(filterInput, "203.0.113.45");
    expect(screen.getByText("DC-NAKULA")).toBeInTheDocument();
    expect(screen.queryByText("CYBER-JK1")).not.toBeInTheDocument();
    await user.clear(filterInput);

    // Edit modal has only 2 fields (Probe Name * and Location Label) — no ISP / ASN field
    await user.click(screen.getByRole("button", { name: "Edit probe CYBER-JK1" }));
    expect(screen.getByLabelText("Probe Name *")).toBeInTheDocument();
    expect(screen.getByLabelText("Location Label")).toBeInTheDocument();
    expect(screen.queryByLabelText(/ISP \/ ASN/i)).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Cancel" }));

    // Probe with assigned_target_count > 0 has Remove button disabled
    const blockedRemoveBtn = screen.getByRole("button", {
      name: "Remove probe DC-NAKULA",
    });
    expect(blockedRemoveBtn).toBeDisabled();

    // Probe with assigned_target_count == 0 has Remove button enabled & opens type-to-confirm modal
    const allowedRemoveBtn = screen.getByRole("button", {
      name: "Remove probe EDGE-SUB1",
    });
    expect(allowedRemoveBtn).not.toBeDisabled();
    await user.click(allowedRemoveBtn);

    const confirmBtn = screen.getByRole("button", { name: "Remove Probe" });
    expect(confirmBtn).toBeDisabled();
    await user.type(screen.getByLabelText(/Type EDGE-SUB1 to confirm/i), "EDGE-SUB1");
    expect(confirmBtn).not.toBeDisabled();
    await user.click(confirmBtn);

    await waitFor(() => {
      expect(deletedIds).toEqual(["00000000-0000-7000-8000-000000000003"]);
    });

    // Register a new probe and test HA backup CENTRAL_URLS generation
    await user.click(screen.getByRole("button", { name: "Add Probe" }));
    await user.type(screen.getByLabelText("Probe Name *"), "FACILITY-B");
    await user.type(screen.getByLabelText("Location Label"), "VPS Singapore");
    await user.click(screen.getByRole("button", { name: "Create Probe" }));

    expect(await screen.findByText(/Probe Enrolled: FACILITY-B/)).toBeInTheDocument();
    await user.type(
      screen.getByLabelText(/HA Backup Central URL/i),
      "ws://10.99.0.2:8080/ws/probe"
    );
    expect(
      screen.getAllByText(
        /--central-urls "wss:\/\/smoker\.isp\.net\/ws\/probe,ws:\/\/10\.99\.0\.2:8080\/ws\/probe"/
      ).length
    ).toBeGreaterThan(0);
  });
});
