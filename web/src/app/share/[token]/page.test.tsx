import React from "react";
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import SharedTargetGraphPage from "./page";
import type { MTRSnapshot, ShareSeriesResponse } from "@/lib/api";

let mockTokenParam = "valid-share-token-abc";

vi.mock("next/navigation", () => ({
  useParams: () => ({ token: mockTokenParam }),
}));

vi.mock("uplot", () => {
  class MockUPlot {
    ctx = {};
    bbox = { left: 0, top: 0, width: 500, height: 180 };
    cursor = { idx: null };
    scales = { x: { min: 1700000000, max: 1700003600 } };
    static sync() {
      return { sub() {}, unsub() {} };
    }
    constructor() {}
    setSize() {}
    setData() {}
    setScale() {}
    destroy() {}
  }
  return {
    default: MockUPlot,
  };
});

const exportPngMock = vi.fn(async () => "copied" as const);
vi.mock("@/lib/export-chart-png", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/export-chart-png")>();
  return {
    ...actual,
    exportSmokeChartPng: (...args: unknown[]) =>
      (exportPngMock as (...a: unknown[]) => Promise<"copied">)(...args),
  };
});

vi.mock("@/lib/useLiveSocket", () => ({
  useLiveSocket: vi.fn(() => "connected"),
}));

const BASE_SHARE_RESPONSE: ShareSeriesResponse = {
  target: {
    id: "t-core-1",
    name: "Core Upstream IX-JKT",
    host: "103.28.148.1",
    probe_type: "icmp",
    port_or_path: "",
    interval_sec: 5,
    latency_warn_ms: 80,
    probe_latency_overrides: {},
  },
  range: "1h",
  bucket_sec: 5,
  series: [
    {
      probe_id: "p-jkt",
      probe_name: "POP-JKT-01",
      location_label: "Jakarta IDC",
      timestamps: [1700000000, 1700000005, 1700000010],
      min_ms: [11, 12, 13],
      p25_ms: [12, 13, 14],
      p50_ms: [14, 15, 16],
      p75_ms: [17, 18, 20],
      p95_ms: [20, 22, 24],
      max_ms: [25, 28, 30],
      loss_pct: [0, 0, 10],
      jitter_ms: [1.2, 1.5, 2.0],
    },
  ],
  expires_at: new Date(Date.now() + 3 * 24 * 3600 * 1000).toISOString(),
  brand_name: "NOC Corp",
  is_admin: false,
};

const BASE_MTR_SNAPS: MTRSnapshot[] = [
  {
    id: "mtr-1",
    probe_id: "p-jkt",
    probe_name: "POP-JKT-01",
    target_id: "t-core-1",
    captured_at: "2026-12-06T12:00:00Z",
    trigger_reason: "auto_loss",
    hops: [
      {
        hop: 1,
        ip: "10.0.0.1",
        host: "gw-core.local",
        loss_pct: 0,
        sent: 10,
        recv: 10,
        avg_us: 1200,
        best_us: 900,
        worst_us: 2100,
        stdev_us: 300,
      },
    ],
  },
];

describe("SharedTargetGraphPage (/share/[token])", () => {
  beforeEach(() => {
    mockTokenParam = "valid-share-token-abc";
    exportPngMock.mockClear();
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("renders isolated read-only single-target view for guest: supports Copy PNG & read-only Auto-MTR history, hides Run MTR & navigation", async () => {
    const user = userEvent.setup();
    const seenHeaders: Record<string, string | null>[] = [];

    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const hdrs = new Headers(init?.headers);
        seenHeaders.push({ url, token: hdrs.get("X-Share-Token") });
        if (url.startsWith("/api/share/series")) {
          return new Response(JSON.stringify(BASE_SHARE_RESPONSE), { status: 200 });
        }
        if (url.startsWith("/api/share/mtr")) {
          return new Response(JSON.stringify(BASE_MTR_SNAPS), { status: 200 });
        }
        return new Response("{}", { status: 404 });
      })
    );

    render(<SharedTargetGraphPage />);

    expect(await screen.findByText("Core Upstream IX-JKT")).toBeInTheDocument();
    expect(screen.getByTestId("share-readonly-badge")).toHaveTextContent("READ-ONLY");
    expect(screen.getByText("103.28.148.1")).toBeInTheDocument();

    // Token sent via X-Share-Token header
    expect(seenHeaders.every((h) => h.token === "valid-share-token-abc")).toBe(true);

    // Strictly isolated: no global navigation bar, no Run MTR button, no Open in Dashboard link for guest
    expect(screen.queryByRole("navigation", { name: "Main navigation" })).not.toBeInTheDocument();
    expect(screen.queryByTestId("mtr-run-now-btn")).not.toBeInTheDocument();
    expect(screen.queryByTestId("tv-zoom-run-mtr-btn")).not.toBeInTheDocument();
    expect(screen.queryByTestId("share-open-dashboard-link")).not.toBeInTheDocument();

    // Historical Auto-MTR snapshot is shown read-only
    expect(screen.getByTestId("mtr-snapshots-panel")).toBeInTheDocument();
    expect(screen.getByText("Read-Only History")).toBeInTheDocument();
    expect(screen.getByText("AUTO LOSS")).toBeInTheDocument();

    // Copy PNG works for unauthenticated guest
    const copyPngBtn = screen.getByTestId("copy-chart-png-btn");
    await user.click(copyPngBtn);
    await waitFor(() => {
      expect(exportPngMock).toHaveBeenCalledTimes(1);
    });
  });

  it("shows RESOLVED incident window banner, switches to Live 1h on click, and shows Open in Dashboard only for logged-in admin", async () => {
    const user = userEvent.setup();
    const fetchedUrls: string[] = [];

    const resolvedResp: ShareSeriesResponse = {
      ...BASE_SHARE_RESPONSE,
      range: "custom",
      default_window: {
        from_sec: 1765024500,
        to_sec: 1765027920,
      },
      is_admin: true,
    };

    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        fetchedUrls.push(url);
        if (url.startsWith("/api/share/series")) {
          return new Response(
            JSON.stringify(
              url.includes("range=1h")
                ? { ...resolvedResp, range: "1h" }
                : resolvedResp
            ),
            { status: 200 }
          );
        }
        if (url.startsWith("/api/share/mtr")) {
          return new Response(JSON.stringify([]), { status: 200 });
        }
        return new Response("{}", { status: 404 });
      })
    );

    render(<SharedTargetGraphPage />);

    expect(
      await screen.findByTestId("share-incident-window-banner")
    ).toBeInTheDocument();
    expect(screen.getByTestId("share-open-dashboard-link")).toHaveAttribute(
      "href",
      "/targets/t-core-1"
    );

    await user.click(screen.getByRole("button", { name: "Switch to Live 1h" }));
    await waitFor(() => {
      expect(fetchedUrls).toContain("/api/share/series?range=1h");
    });
    expect(
      screen.queryByTestId("share-incident-window-banner")
    ).not.toBeInTheDocument();
  });

  it("renders locked screen without leaking target data when token is expired or invalid", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        return new Response(
          JSON.stringify({
            type: "urn:smoker:error:share_token_expired",
            detail: "This shared graph link has expired",
          }),
          { status: 401 }
        );
      })
    );

    render(<SharedTargetGraphPage />);

    const locked = await screen.findByTestId("share-locked-state");
    expect(locked).toBeInTheDocument();
    expect(locked).toHaveTextContent("Shared Graph Link Expired");
    expect(screen.queryByText("Core Upstream IX-JKT")).not.toBeInTheDocument();
    expect(screen.queryByRole("navigation")).not.toBeInTheDocument();
  });
});
