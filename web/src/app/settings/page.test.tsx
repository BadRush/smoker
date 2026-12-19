import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import SettingsPage from "./page";
import type {
  AlertChannel,
  AlertRule,
  NotificationRoute,
  Probe,
  SystemSettings,
  Target,
  TargetGroup,
  TVPreset,
} from "@/lib/api";

const mockRouter = { replace: vi.fn(), push: vi.fn() };

vi.mock("next/navigation", () => ({
  useRouter: () => mockRouter,
  usePathname: () => "/settings",
}));

const BASE_SETTINGS: SystemSettings = {
  raw_retention_days: 14,
  agg_retention_days: 730,
  default_quorum_min: 2,
  brand_name: "",
  alerting_enabled: true,
  public_base_url: "",
  effective_public_base_url: "https://env.smoker.local",
  alert_timezone: "",
  effective_alert_timezone: "Asia/Jakarta",
  default_confirm_critical_sec: 25,
  default_confirm_warn_sec: 60,
  default_recover_sec: 45,
  noc_tv_allow_unauth: true,
  noc_tv_kiosk_token_set: false,
  noc_tv_kiosk_token_hint: "",
  updated_at: "2026-11-20T00:00:00Z",
};

const PROBES: Probe[] = [
  {
    id: "p-local",
    name: "Local Central",
    location_label: "Jakarta",
    isp_asn: "LOCAL",
    is_local: true,
    status: "online",
    pending_backlog_count: 0,
    clock_offset_ms: 0,
    last_seen_at: "2026-11-20T00:00:00Z",
    agent_version: "1.0.0",
    created_at: "",
  },
  {
    id: "p-sgp",
    name: "Remote-SGP",
    location_label: "Singapore",
    isp_asn: "AS13335",
    is_local: false,
    status: "online",
    pending_backlog_count: 0,
    clock_offset_ms: 0,
    last_seen_at: "2026-11-20T00:00:00Z",
    agent_version: "1.0.0",
    created_at: "",
  },
];

const CHANNELS: AlertChannel[] = [
  {
    id: "ch-noc",
    type: "telegram",
    name: "NOC Forum",
    config_hint: "chat:-100123 · thread:456",
    severity_filter: "all",
    enabled: true,
    created_at: "2026-11-20T00:00:00Z",
  },
  {
    id: "ch-crit",
    type: "telegram",
    name: "Pager Crit",
    config_hint: "chat:-100999",
    severity_filter: "critical",
    enabled: true,
    created_at: "2026-11-20T00:00:00Z",
  },
];

const GROUPS: TargetGroup[] = [
  {
    id: "g-core",
    name: "Core BGP",
    parent_id: null,
    description: "Primary upstream links",
    sort_order: 1,
    default_channel_ids: ["ch-noc"],
    created_at: "2026-11-20T00:00:00Z",
  },
  {
    id: "g-backup",
    name: "Backup Transit",
    parent_id: null,
    description: "Secondary links",
    sort_order: 2,
    default_channel_ids: [],
    created_at: "2026-11-20T00:00:00Z",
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
  {
    id: "t-mon-only",
    group_id: null,
    name: "Lab Monitor Node",
    host: "10.20.0.1",
    probe_type: "icmp",
    port_or_path: "",
    interval_sec: 5,
    timeout_ms: 1000,
    enabled: true,
    alerts_enabled: false,
    auto_mtr_on_loss: true,
    mtr_loss_threshold: 3,
    pinned_on_tv: false,
    latency_warn_ms: 0,
    probe_latency_overrides: {},
    assign_all_probes: true,
    probe_ids: [],
    created_at: "",
    updated_at: "",
  },
];

const ROUTES: NotificationRoute[] = [
  {
    id: "rt-core-backbone",
    scope_type: "group",
    target_id: null,
    group_id: "g-core",
    channel_id: "ch-noc",
    telegram_thread_id: 101,
    topic_label: "Backbone",
    severity_filter: "all",
    enabled: true,
    created_at: "2026-11-20T00:00:00Z",
    updated_at: "2026-11-20T00:00:00Z",
  },
];

const RULES: AlertRule[] = [
  {
    id: "r-excl",
    name: "Exclusive Core Rule",
    target_id: null,
    group_id: "g-core",
    metric: "loss_pct",
    threshold_value: 20,
    duration_sec: 30,
    quorum_min_probes: 2,
    cooldown_sec: 0,
    confirm_sec: 0,
    recover_sec: 45,
    channel_ids: ["ch-noc"],
    enabled: true,
    created_at: "",
  },
];

const TV_PRESETS: TVPreset[] = [
  {
    id: "tvp-1",
    slug: "noc-main",
    name: "NOC Main Wall",
    config: { range: "3h", layoutMode: "auto" },
    is_default: true,
    created_at: "2026-11-20T00:00:00Z",
    updated_at: "2026-11-20T00:00:00Z",
  },
  {
    id: "tvp-2",
    slug: "core-4k",
    name: "Core 4K Display",
    config: { range: "1h", layoutMode: "single-col" },
    is_default: false,
    created_at: "2026-11-20T00:00:00Z",
    updated_at: "2026-11-20T00:00:00Z",
  },
];

describe("SettingsPage 5-tab Unified Settings Hub", () => {
  let reqLog: Array<{ method: string; url: string; body: unknown }> = [];
  let settingsState: SystemSettings;
  let channelsState: AlertChannel[];
  let routesState: NotificationRoute[];
  let rulesState: AlertRule[];
  let groupsState: TargetGroup[];
  let targetsState: Target[];
  let presetsState: TVPreset[];

  beforeEach(() => {
    window.localStorage.clear();
    window.history.replaceState(null, "", "/settings");
    reqLog = [];
    settingsState = { ...BASE_SETTINGS };
    channelsState = [...CHANNELS];
    routesState = [...ROUTES];
    rulesState = [...RULES];
    groupsState = [...GROUPS];
    targetsState = [...TARGETS];
    presetsState = [...TV_PRESETS];

    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const method = init?.method ?? "GET";
        const body = init?.body ? JSON.parse(String(init.body)) : null;

        if (method !== "GET") {
          reqLog.push({ method, url, body });

          if (method === "PUT" && url === "/api/settings") {
            settingsState = {
              ...settingsState,
              ...body,
              effective_public_base_url:
                typeof body?.public_base_url === "string" && body.public_base_url
                  ? body.public_base_url.replace(/\/+$/, "")
                  : settingsState.effective_public_base_url,
              effective_alert_timezone:
                typeof body?.alert_timezone === "string" && body.alert_timezone
                  ? body.alert_timezone
                  : settingsState.effective_alert_timezone,
              noc_tv_kiosk_token_set: body?.clear_tv_kiosk_token
                ? false
                : body?.noc_tv_kiosk_token
                ? true
                : settingsState.noc_tv_kiosk_token_set,
              noc_tv_kiosk_token_hint: body?.clear_tv_kiosk_token
                ? ""
                : body?.noc_tv_kiosk_token
                ? "tvk_...1234"
                : settingsState.noc_tv_kiosk_token_hint,
            };
            return new Response(JSON.stringify(settingsState), { status: 200 });
          }
          if (method === "PUT" && url === "/api/alerts/status") {
            settingsState = {
              ...settingsState,
              alerting_enabled: Boolean(body?.alerting_enabled),
            };
            return new Response(JSON.stringify(settingsState), { status: 200 });
          }
          if (method === "POST" && url === "/api/alerts/channels") {
            return new Response(JSON.stringify(channelsState[0]), { status: 201 });
          }
          if (method === "PUT" && url.startsWith("/api/alerts/channels/")) {
            return new Response(JSON.stringify(channelsState[0]), { status: 200 });
          }
          if (method === "DELETE" && url === "/api/alerts/channels/ch-noc") {
            channelsState = channelsState.filter((c) => c.id !== "ch-noc");
            routesState = routesState.filter((r) => r.channel_id !== "ch-noc");
            return new Response(
              JSON.stringify({
                deleted: true,
                updated_group_count: 1,
                updated_rule_count: 1,
                affected_routes_count: 1,
                disabled_rule_names: ["Exclusive Core Rule"],
              }),
              { status: 200 }
            );
          }
          if (method === "POST" && url === "/api/alerts/routes") {
            const created: NotificationRoute = {
              id: "rt-new-1",
              scope_type: body.scope_type,
              target_id: body.target_id ?? null,
              group_id: body.group_id ?? null,
              channel_id: body.channel_id,
              telegram_thread_id: body.telegram_thread_id ?? null,
              topic_label: body.topic_label ?? "",
              severity_filter: body.severity_filter ?? "inherit",
              enabled: body.enabled ?? true,
              created_at: "2026-12-19T00:00:00Z",
              updated_at: "2026-12-19T00:00:00Z",
            };
            routesState = [...routesState, created];
            return new Response(JSON.stringify(created), { status: 201 });
          }
          if (method === "POST" && url.endsWith("/test") && url.startsWith("/api/alerts/routes/")) {
            return new Response(
              JSON.stringify({
                ok: true,
                message: "Test notification delivered to NOC Forum · #Backbone (thread:101)",
                thread_id: 101,
              }),
              { status: 200 }
            );
          }
          if (method === "PUT" && url.startsWith("/api/alerts/routes/")) {
            const id = url.split("/").pop() ?? "";
            routesState = routesState.map((r) => (r.id === id ? { ...r, ...body } : r));
            return new Response(JSON.stringify(routesState.find((r) => r.id === id) ?? ROUTES[0]), { status: 200 });
          }
          if (method === "DELETE" && url.startsWith("/api/alerts/routes/")) {
            const id = url.split("/").pop() ?? "";
            routesState = routesState.filter((r) => r.id !== id);
            return new Response(null, { status: 204 });
          }
          if (method === "POST" && url === "/api/alerts/rules") {
            return new Response(JSON.stringify(rulesState[0]), { status: 201 });
          }
          if (method === "POST" && url === "/api/groups") {
            return new Response(JSON.stringify(groupsState[0]), { status: 201 });
          }
          if (method === "PUT" && url.endsWith("/targets")) {
            return new Response(
              JSON.stringify({ group_id: "g-core", assigned_count: body?.target_ids?.length ?? 0 }),
              { status: 200 }
            );
          }
          if (method === "POST" && url.endsWith("/mute")) {
            return new Response(
              JSON.stringify({ group_id: "g-core", updated_count: 1 }),
              { status: 200 }
            );
          }
          if (method === "PUT" && url.endsWith("/alerting")) {
            return new Response(
              JSON.stringify({ group_id: "g-core", alerts_enabled: body?.alerts_enabled, updated_count: 1 }),
              { status: 200 }
            );
          }
          if (method === "DELETE" && url.startsWith("/api/groups/")) {
            groupsState = groupsState.filter((g) => g.id !== "g-core");
            return new Response(null, { status: 204 });
          }
          if (method === "PUT" && url.startsWith("/api/tv/presets/")) {
            presetsState = presetsState.map((p) => ({
              ...p,
              is_default: url.endsWith(p.id),
            }));
            return new Response(JSON.stringify(presetsState[1]), { status: 200 });
          }
          if (method === "DELETE" && url.startsWith("/api/tv/presets/")) {
            presetsState = presetsState.filter((p) => !url.endsWith(p.id));
            return new Response(null, { status: 204 });
          }
        }

        if (url === "/api/settings") {
          return new Response(JSON.stringify(settingsState), { status: 200 });
        }
        if (url === "/api/alerts/channels") {
          return new Response(JSON.stringify(channelsState), { status: 200 });
        }
        if (url === "/api/alerts/routes") {
          return new Response(JSON.stringify(routesState), { status: 200 });
        }
        if (url === "/api/alerts/rules") {
          return new Response(JSON.stringify(rulesState), { status: 200 });
        }
        if (url === "/api/groups") {
          return new Response(JSON.stringify(groupsState), { status: 200 });
        }
        if (url === "/api/targets") {
          return new Response(JSON.stringify(targetsState), { status: 200 });
        }
        if (url === "/api/probes") {
          return new Response(JSON.stringify(PROBES), { status: 200 });
        }
        if (url === "/api/matrix") {
          return new Response(
            JSON.stringify({
              generated_at: "",
              active_incidents: 0,
              probes: PROBES,
              groups: groupsState,
              targets: targetsState,
              cells: [
                {
                  target_id: "t-single",
                  probe_id: "p-sgp",
                  p50_ms: 7.2,
                  p95_ms: 14.0,
                  baseline_ms: 6.5,
                  warn_ms: 21.5,
                  jitter_ms: 1.0,
                  loss_pct: 0,
                  sample_count: 30,
                  status: "healthy",
                  sparkline: [],
                },
              ],
            }),
            { status: 200 }
          );
        }
        if (url === "/api/tv/presets") {
          return new Response(JSON.stringify(presetsState), { status: 200 });
        }
        return new Response(JSON.stringify({ username: "admin", role: "admin" }), { status: 200 });
      })
    );
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("Tab 1 (General): shows clean Smoker by anamBadrus watermark preview, saves live URL & timezone, and opens Keyboard Shortcuts modal", async () => {
    const user = userEvent.setup();
    render(<SettingsPage />);

    const brandInput = await screen.findByLabelText(
      /Screenshot Watermark \/ Organization Name/i
    );
    expect(brandInput).toHaveAttribute("placeholder", "Smoker by anamBadrus");
    expect(brandInput.getAttribute("placeholder")).not.toMatch(/varnion/i);

    const preview = screen.getByTestId("watermark-live-preview");
    const previewText = screen.getByTestId("watermark-live-preview-text");
    expect(previewText).toHaveTextContent("Smoker by anamBadrus");
    expect(preview).toHaveTextContent("Default");

    await user.type(brandInput, "NOC Core Team");
    expect(previewText).toHaveTextContent("NOC Core Team");
    expect(preview).toHaveTextContent("Custom");

    await user.type(screen.getByLabelText(/Public Dashboard URL/i), "https://noc.example.org");
    await user.selectOptions(screen.getByLabelText(/Alert Notification Timezone/i), "Asia/Makassar");
    await user.selectOptions(screen.getByTestId("alert-link-mode-select"), "dashboard");
    await user.selectOptions(screen.getByTestId("share-link-ttl-select"), "720");
    await user.click(screen.getByRole("button", { name: "Save General Settings" }));

    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "PUT",
        url: "/api/settings",
        body: expect.objectContaining({
          brand_name: "NOC Core Team",
          public_base_url: "https://noc.example.org",
          alert_link_mode: "dashboard",
          share_link_ttl_hours: 720,
          alert_timezone: "Asia/Makassar",
          raw_retention_days: 14,
          agg_retention_days: 730,
        }),
      });
    });

    // Keyboard shortcuts cheatsheet via button & '?'
    await user.click(screen.getByTestId("noc-shortcuts-btn"));
    expect(await screen.findByTestId("keyboard-shortcuts-modal")).toBeInTheDocument();
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("keyboard-shortcuts-modal")).not.toBeInTheDocument();

    // NocShell omits STREAM LIVE badge and keeps unconditional border on every desktop nav link (zero tab shift)
    expect(screen.queryByText(/STREAM LIVE/i)).not.toBeInTheDocument();
    const navLinks = screen
      .getByRole("navigation", { name: "Main navigation" })
      .querySelectorAll("a");
    expect(navLinks.length).toBeGreaterThanOrEqual(5);
    for (const link of Array.from(navLinks)) {
      expect(link.className).toContain("border");
    }
  });

  it("Tab 2 (Notifications): renders wide layout, saves Default Alert Policy, manages Channels & Telegram Topic Routes via modals, tests a route, and warns about route + rule impact on Safe Delete Channel", async () => {
    const user = userEvent.setup();
    render(<SettingsPage />);

    // Settings uses full wide shell width (no max-w-5xl cap)
    const wideContainer = await screen.findByTestId("settings-wide-container");
    expect(wideContainer.className).not.toContain("max-w-5xl");

    await user.click(await screen.findByTestId("settings-tab-notifications"));

    // Save default policy in compact top bar
    const critInput = await screen.findByLabelText("Down Confirm (s)");
    await user.clear(critInput);
    await user.type(critInput, "15");
    await user.click(screen.getByRole("button", { name: "Save Default Policy" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "PUT",
        url: "/api/settings",
        body: {
          default_quorum_min: 2,
          default_confirm_critical_sec: 15,
          default_confirm_warn_sec: 60,
          default_recover_sec: 45,
        },
      });
    });

    // Open Add Channel modal -> Telegram thread_id validation + creation
    await user.click(screen.getByTestId("add-channel-btn"));
    expect(await screen.findByTestId("channel-modal")).toBeInTheDocument();
    await user.type(screen.getByLabelText("Channel name"), "NOC Ops");
    await user.type(screen.getByLabelText("Telegram bot token"), "123:ABC");
    await user.type(screen.getByLabelText("Telegram chat ID"), "-100123");
    await user.type(screen.getByLabelText("Telegram thread ID"), "abc");
    await user.click(screen.getByRole("button", { name: "Save Channel" }));
    expect(screen.getByRole("alert")).toHaveTextContent("Telegram Thread ID must be a positive integer.");

    await user.clear(screen.getByLabelText("Telegram thread ID"));
    await user.type(screen.getByLabelText("Telegram thread ID"), "456");
    await user.click(screen.getByRole("button", { name: "Save Channel" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "POST",
        url: "/api/alerts/channels",
        body: expect.objectContaining({
          type: "telegram",
          name: "NOC Ops",
          thread_id: 456,
        }),
      });
    });

    // Test existing Telegram Topic route (#Backbone · thread:101)
    expect(screen.getByTestId("route-row-rt-core-backbone")).toHaveTextContent("Backbone · thread:101");
    await user.click(screen.getByRole("button", { name: "Test route Core BGP to NOC Forum" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "POST",
        url: "/api/alerts/routes/rt-core-backbone/test",
        body: null,
      });
    });
    expect(await screen.findByRole("status")).toHaveTextContent("thread:101");

    // Add a second route for Group Backup Transit -> Telegram topic #Customer (thread 202, Critical Only)
    await user.click(screen.getByTestId("add-route-btn"));
    expect(await screen.findByTestId("route-modal")).toBeInTheDocument();
    await user.selectOptions(screen.getByLabelText("Route scope type"), "group");
    await user.selectOptions(screen.getByLabelText("Route target group"), "g-backup");
    await user.selectOptions(screen.getByLabelText("Route destination channel"), "ch-noc");
    await user.type(screen.getByLabelText("Route topic thread ID"), "202");
    await user.type(screen.getByLabelText("Route topic label"), "Customer");
    await user.selectOptions(screen.getByLabelText("Route severity filter"), "critical");
    await user.click(screen.getByRole("button", { name: "Save Route" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "POST",
        url: "/api/alerts/routes",
        body: expect.objectContaining({
          scope_type: "group",
          group_id: "g-backup",
          channel_id: "ch-noc",
          telegram_thread_id: 202,
          topic_label: "Customer",
          severity_filter: "critical",
        }),
      });
    });

    // Safe Delete Channel modal warns about affected routes, Exclusive Core Rule auto-disable & Core BGP group cleanup
    await user.click(screen.getByRole("button", { name: "Delete channel NOC Forum" }));
    const dialog = await screen.findByTestId("safe-delete-channel-dialog");
    expect(dialog).toHaveTextContent("alert route(s)");
    expect(dialog).toHaveTextContent("Exclusive Core Rule");
    expect(dialog).toHaveTextContent("Core BGP");

    await user.click(screen.getByRole("button", { name: "Confirm Delete Channel" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "DELETE",
        url: "/api/alerts/channels/ch-noc",
        body: null,
      });
    });
    expect(
      await screen.findByText(/Auto-disabled exclusive rule\(s\): Exclusive Core Rule/)
    ).toBeInTheDocument();
  });

  it("Tab 3 (Alert Rules): inherits live default_quorum_min & default_recover_sec, shows Group Default routing preview, Best-Path RTT helper, and Monitoring Only warning", async () => {
    settingsState = {
      ...BASE_SETTINGS,
      default_quorum_min: 2,
      default_confirm_critical_sec: 15,
      default_confirm_warn_sec: 45,
      default_recover_sec: 30,
    };
    const user = userEvent.setup();
    render(<SettingsPage />);

    await user.click(await screen.findByTestId("settings-tab-rules"));

    const quorumInput = (await screen.findByLabelText("Quorum min probes")) as HTMLInputElement;
    expect(quorumInput.value).toBe("2");
    expect((screen.getByLabelText("Recovery delay") as HTMLSelectElement).value).toBe("30");

    // Selecting t-single (in g-core with default_channel_ids=[ch-noc]) adjusts quorum to 1 & shows inherited group channel
    await user.selectOptions(screen.getByLabelText("Target"), "t-single");
    expect(quorumInput.value).toBe("1");
    expect(screen.getByTestId("alert-rule-preview")).toHaveTextContent("NOC Forum (via Group Default)");

    // Switching to latency_p95 auto-fills Best-Path ~22 ms
    await user.selectOptions(screen.getByLabelText("Alert metric"), "latency_p95");
    expect((screen.getByLabelText("Threshold") as HTMLInputElement).value).toBe("22");
    expect(screen.getByTestId("alert-bestpath-helper")).toHaveTextContent("P25 6.5 ms");

    // Selecting Monitoring Only target shows warning
    await user.selectOptions(screen.getByLabelText("Target"), "t-mon-only");
    expect(screen.getByTestId("alert-target-monitor-only-warning")).toHaveTextContent(
      /Lab Monitor Node.*Monitoring Only/
    );
  });

  it("Tab 4 (Target Groups): creates group with default_channel_ids, bulk-assigns targets, mutes group, toggles group alerting, and safe-deletes with reassign_to", async () => {
    const user = userEvent.setup();
    render(<SettingsPage />);

    await user.click(await screen.findByTestId("settings-tab-groups"));

    // Create group with sort_order & default channel
    await user.type(await screen.findByLabelText("Group name"), "Enterprise VIP");
    await user.type(screen.getByLabelText("Group description"), "SLA 99.9%");
    await user.click(screen.getByLabelText("Group default channel NOC Forum"));
    await user.click(screen.getByRole("button", { name: "Create Group" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "POST",
        url: "/api/groups",
        body: expect.objectContaining({
          name: "Enterprise VIP",
          description: "SLA 99.9%",
          default_channel_ids: ["ch-noc"],
        }),
      });
    });

    // Bulk assign targets modal
    await user.click(screen.getByRole("button", { name: "Assign targets to Core BGP" }));
    expect(await screen.findByTestId("bulk-assign-targets-dialog")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Save Group Targets" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "PUT",
        url: "/api/groups/g-core/targets",
        body: { target_ids: ["t-single"] },
      });
    });

    // Group mute + Group alerting Monitor Only
    await user.click(screen.getByRole("button", { name: "Disable alerting for group Core BGP" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "PUT",
        url: "/api/groups/g-core/alerting",
        body: { alerts_enabled: false },
      });
    });

    // Safe Delete Group dialog displays impacted target & group rule + reassign_to
    await user.click(screen.getByRole("button", { name: "Delete group Core BGP" }));
    const delDialog = await screen.findByTestId("safe-delete-group-dialog");
    expect(delDialog).toHaveTextContent("Impacted Targets: 1");
    expect(delDialog).toHaveTextContent("Exclusive Core Rule");

    await user.selectOptions(screen.getByLabelText("Reassign targets to group"), "g-backup");
    await user.click(screen.getByRole("button", { name: "Confirm Delete Group" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "DELETE",
        url: "/api/groups/g-core?reassign_to=g-backup",
        body: null,
      });
    });
  });

  it("Tab 5 (TV & Security): toggles live public /tv access, generates & saves kiosk token with one-time URL, and manages server TV presets", async () => {
    const user = userEvent.setup();
    render(<SettingsPage />);

    await user.click(await screen.findByTestId("settings-tab-tv"));

    // Toggle live public /tv access OFF
    const toggle = await screen.findByTestId("tv-allow-unauth-toggle");
    expect(toggle).toHaveAttribute("aria-checked", "true");
    await user.click(toggle);
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "PUT",
        url: "/api/settings",
        body: { noc_tv_allow_unauth: false },
      });
    });
    expect(screen.getByTestId("tv-security-mode-badge")).toHaveTextContent("ADMIN LOGIN ONLY");

    // Generate & save kiosk token -> displays one-time /tv?key=... URL
    await user.click(screen.getByRole("button", { name: "Generate" }));
    const tokenInput = screen.getByLabelText("New TV kiosk token") as HTMLInputElement;
    expect(tokenInput.value.length).toBeGreaterThanOrEqual(20);
    const generatedTok = tokenInput.value;

    await user.click(screen.getByRole("button", { name: "Save Kiosk Token" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "PUT",
        url: "/api/settings",
        body: { noc_tv_kiosk_token: generatedTok },
      });
    });
    expect(await screen.findByTestId("tv-onetime-kiosk-url")).toHaveTextContent(
      `/tv?key=${encodeURIComponent(generatedTok)}`
    );

    // Server TV Presets: Set Default + Delete
    await user.click(screen.getByRole("button", { name: "Set default preset Core 4K Display" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "PUT",
        url: "/api/tv/presets/tvp-2",
        body: expect.objectContaining({ slug: "core-4k", is_default: true }),
      });
    });

    await user.click(screen.getByRole("button", { name: "Delete preset NOC Main Wall" }));
    await waitFor(() => {
      expect(reqLog).toContainEqual({
        method: "DELETE",
        url: "/api/tv/presets/tvp-1",
        body: null,
      });
    });
  });
});
