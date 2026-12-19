import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import AlertsPage from "./page";
import type {
  AlertChannel,
  AlertRule,
  Incident,
  Target,
  TargetGroup,
} from "@/lib/api";

const mockRouter = { replace: vi.fn(), push: vi.fn() };

vi.mock("next/navigation", () => ({
  useRouter: () => mockRouter,
  usePathname: () => "/alerts",
}));

const GROUPS: TargetGroup[] = [
  {
    id: "g-core",
    name: "Core Links",
    parent_id: null,
    description: "",
    sort_order: 1,
    default_channel_ids: [],
    created_at: "",
  },
];

const TARGETS: Target[] = [
  {
    id: "t-single",
    group_id: "g-core",
    name: "Single-Probe Target",
    host: "10.10.10.1",
    probe_type: "icmp",
    port_or_path: "",
    interval_sec: 5,
    timeout_ms: 1000,
    enabled: true,
    alerts_enabled: true,
    auto_mtr_on_loss: true,
    mtr_loss_threshold: 3,
    pinned_on_tv: false,
    latency_warn_ms: 0,
    probe_latency_overrides: {},
    assign_all_probes: false,
    probe_ids: ["p-sgp"],
    created_at: "",
    updated_at: "",
  },
];

const RULES: AlertRule[] = [
  {
    id: "r-1",
    name: "Core Loss Check",
    target_id: "t-single",
    group_id: null,
    metric: "loss_pct",
    threshold_value: 20,
    duration_sec: 30,
    quorum_min_probes: 1,
    cooldown_sec: 0,
    confirm_sec: 0,
    recover_sec: 45,
    channel_ids: [],
    enabled: true,
    created_at: "",
  },
];

const CHANNELS: AlertChannel[] = [
  {
    id: "ch-existing",
    type: "telegram",
    name: "NOC Forum",
    config_hint: "chat:-100123 · thread:456",
    severity_filter: "all",
    enabled: true,
    created_at: "2026-11-16T00:00:00Z",
  },
];

describe("AlertsPage operational incidents & target/group maintenance mute", () => {
  beforeEach(() => {
    mockRouter.replace.mockReset();
    mockRouter.push.mockReset();
    window.history.replaceState(null, "", "/alerts");
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("supports Master Alerting toggle, Incident Ack/Close/Clear, Target & Group Maintenance Mute, and Settings shortcuts", async () => {
    const reqLog: Array<{ method: string; url: string; body: unknown }> = [];
    let alertingEnabled = true;
    let incList: Incident[] = [
      {
        id: "inc-open",
        rule_id: "r-1",
        rule_name: "Core Loss Check",
        target_id: "t-single",
        target_name: "Single-Probe Target",
        status: "open",
        severity: "critical",
        affected_probes: ["Local Central"],
        peak_value: 100,
        started_at: "2026-11-19T05:00:00Z",
        resolved_at: null,
        summary: "100% loss",
      },
      {
        id: "inc-resolved",
        rule_id: "r-1",
        rule_name: "Core Loss Check",
        target_id: "t-single",
        target_name: "Single-Probe Target",
        status: "resolved",
        severity: "warn",
        affected_probes: ["Local Central"],
        peak_value: 25,
        started_at: "2026-11-19T04:00:00Z",
        resolved_at: "2026-11-19T04:05:00Z",
        summary: "Recovered",
      },
    ];
    let targetsState = [...TARGETS];

    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const method = init?.method ?? "GET";
        if (method !== "GET") {
          const body = init?.body ? JSON.parse(String(init.body)) : null;
          reqLog.push({ method, url, body });
          if (method === "PUT" && url === "/api/alerts/status") {
            alertingEnabled = Boolean(body?.alerting_enabled);
            return new Response(
              JSON.stringify({
                raw_retention_days: 14,
                agg_retention_days: 730,
                default_quorum_min: 2,
                brand_name: "",
                alerting_enabled: alertingEnabled,
                updated_at: "2026-11-19T05:00:00Z",
              }),
              { status: 200 }
            );
          }
          if (method === "POST" && url === "/api/alerts/incidents/inc-open/ack") {
            incList = incList.map((i) =>
              i.id === "inc-open"
                ? { ...i, acknowledged_at: "2026-11-19T05:02:00Z", acknowledged_by: "admin" }
                : i
            );
            return new Response(JSON.stringify(incList[0]), { status: 200 });
          }
          if (method === "POST" && url === "/api/alerts/incidents/inc-open/close") {
            incList = incList.map((i) =>
              i.id === "inc-open"
                ? { ...i, status: "resolved", resolved_at: "2026-11-19T05:10:00Z" }
                : i
            );
            return new Response(JSON.stringify(incList[0]), { status: 200 });
          }
          if (method === "DELETE" && url.startsWith("/api/alerts/incidents")) {
            const isAll = url.includes("scope=all");
            const before = incList.length;
            incList = isAll ? [] : incList.filter((i) => i.status === "open");
            return new Response(
              JSON.stringify({ deleted: before - incList.length, scope: isAll ? "all" : "resolved" }),
              { status: 200 }
            );
          }
          if (method === "POST" && url === "/api/targets/t-single/mute") {
            targetsState = targetsState.map((t) => ({
              ...t,
              muted_until: body?.duration === "off" ? null : "2099-01-01T00:00:00Z",
            }));
            return new Response(JSON.stringify(targetsState[0]), { status: 200 });
          }
          if (method === "POST" && url === "/api/groups/g-core/mute") {
            targetsState = targetsState.map((t) => ({
              ...t,
              muted_until: body?.duration === "off" ? null : "2099-01-01T00:00:00Z",
            }));
            return new Response(
              JSON.stringify({ group_id: "g-core", updated_count: 1, muted_until: "2099-01-01T00:00:00Z" }),
              { status: 200 }
            );
          }
        }
        if (url === "/api/settings") {
          return new Response(
            JSON.stringify({
              raw_retention_days: 14,
              agg_retention_days: 730,
              default_quorum_min: 2,
              brand_name: "",
              alerting_enabled: alertingEnabled,
              updated_at: "2026-11-19T05:00:00Z",
            }),
            { status: 200 }
          );
        }
        if (url === "/api/alerts/incidents") {
          return new Response(JSON.stringify(incList), { status: 200 });
        }
        if (url === "/api/alerts/rules") {
          return new Response(JSON.stringify(RULES), { status: 200 });
        }
        if (url === "/api/alerts/channels") {
          return new Response(JSON.stringify(CHANNELS), { status: 200 });
        }
        if (url === "/api/targets") {
          return new Response(JSON.stringify(targetsState), { status: 200 });
        }
        if (url === "/api/groups") {
          return new Response(JSON.stringify(GROUPS), { status: 200 });
        }
        return new Response(JSON.stringify({ username: "admin", role: "admin" }), { status: 200 });
      })
    );

    const user = userEvent.setup();
    render(<AlertsPage />);

    await waitFor(() => {
      expect(screen.getByTestId("alerting-master-toggle")).toBeInTheDocument();
    });

    // Shortcuts to unified Settings hub
    expect(screen.getByTestId("alerts-link-rules")).toHaveAttribute("href", "/settings?tab=rules");
    expect(screen.getByTestId("alerts-link-notifications")).toHaveAttribute(
      "href",
      "/settings?tab=notifications"
    );
    expect(screen.getByTestId("alerts-link-groups")).toHaveAttribute("href", "/settings?tab=groups");

    // 1. Toggle master Alerting OFF
    await user.click(screen.getByTestId("alerting-master-toggle"));
    await waitFor(() => {
      expect(screen.getByTestId("alerting-paused-banner")).toBeInTheDocument();
    });
    expect(reqLog[0]).toEqual({
      method: "PUT",
      url: "/api/alerts/status",
      body: { alerting_enabled: false },
    });

    // 2. Acknowledge and Close open incident
    await user.click(screen.getByRole("button", { name: "Acknowledge incident inc-open" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "POST",
        url: "/api/alerts/incidents/inc-open/ack",
        body: null,
      });
    });

    await user.click(screen.getByRole("button", { name: "Close incident inc-open" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "POST",
        url: "/api/alerts/incidents/inc-open/close",
        body: null,
      });
    });

    // 3. Clear resolved incidents
    await user.click(screen.getByRole("button", { name: "Clear resolved incident history" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "DELETE",
        url: "/api/alerts/incidents?scope=resolved",
        body: null,
      });
    });

    // 4. Single target mute
    await user.selectOptions(screen.getByLabelText("Mute target"), "t-single");
    await user.selectOptions(screen.getByLabelText("Mute duration"), "4h");
    await user.click(screen.getByRole("button", { name: "Apply Mute" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "POST",
        url: "/api/targets/t-single/mute",
        body: { duration: "4h" },
      });
    });

    // 5. Group maintenance mute
    await user.selectOptions(screen.getByLabelText("Mute scope"), "group");
    await user.selectOptions(screen.getByLabelText("Mute group"), "g-core");
    await user.selectOptions(screen.getByLabelText("Mute duration"), "24h");
    await user.click(screen.getByRole("button", { name: "Apply Mute" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "POST",
        url: "/api/groups/g-core/mute",
        body: { duration: "24h" },
      });
    });
  });

  it("redirects legacy /alerts?target_id=... query links to /settings?tab=rules&...", async () => {
    window.history.replaceState(null, "", "/alerts?target_id=t-single&metric=latency_p95&threshold=22");
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        if (String(input) === "/api/auth/me") {
          return new Response(JSON.stringify({ username: "admin", role: "admin" }), { status: 200 });
        }
        return new Response(JSON.stringify([]), { status: 200 });
      })
    );

    render(<AlertsPage />);

    await waitFor(() => {
      expect(mockRouter.replace).toHaveBeenCalledWith(
        "/settings?target_id=t-single&metric=latency_p95&threshold=22&tab=rules"
      );
    });
  });
});
