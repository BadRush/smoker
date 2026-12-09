import { afterEach, describe, expect, it, vi } from "vitest";
import {
  buildEvidenceFilename,
  computeSeriesSummary,
  DEFAULT_EVIDENCE_BRAND_NAME,
  drawVectorSmokePlot,
  exportSmokeChartPng,
  formatEvidenceSpan,
  formatZoomRangeBadge,
  getEvidenceBrandName,
  saveEvidenceBrandName,
  sliceSeriesToBounds,
} from "./export-chart-png";

describe("export-chart-png helpers", () => {
  it("falls back to 'Smoker by anamBadrus' when brand name is empty and persists custom brand name", () => {
    window.localStorage.clear();
    expect(DEFAULT_EVIDENCE_BRAND_NAME).toBe("Smoker by anamBadrus");
    expect(getEvidenceBrandName()).toBe("Smoker by anamBadrus");

    saveEvidenceBrandName("  Varnion Technology Semesta  ");
    expect(getEvidenceBrandName()).toBe("Varnion Technology Semesta");

    saveEvidenceBrandName("   ");
    expect(getEvidenceBrandName()).toBe("Smoker by anamBadrus");
  });

  it("computes MIN, NORMAL, PEAK, JITTER, AVG LOSS, and PEAK LOSS across full range and zoomed slices", () => {
    const series = {
      probe_id: "p1",
      probe_name: "probe-local",
      location_label: "Local",
      timestamps: [1700000000, 1700000060, 1700000120, 1700000180],
      min_ms: [10, 8, null, 6],
      p25_ms: [12, 10, null, 7],
      p50_ms: [15, 11, null, 8],
      p75_ms: [18, 14, null, 9],
      p95_ms: [24, 30, null, 12],
      max_ms: [28, 35, null, 14],
      jitter_ms: [1.5, 2.5, null, 0.5],
      loss_pct: [0, 10, 50, 0],
    };

    const summary = computeSeriesSummary(series);
    expect(summary.bestMs).toBe(6);
    expect(summary.normalMs).toBeCloseTo((15 + 11 + 8) / 3, 3);
    expect(summary.highMs).toBe(30);
    expect(summary.jitterMs).toBeCloseTo(1.5, 3);
    expect(summary.lossPct).toBeCloseTo(15, 3);
    expect(summary.peakLossPct).toBe(50);
    expect(summary.sampleCount).toBe(4);
    expect(summary.startTs).toBe(1700000000);
    expect(summary.endTs).toBe(1700000180);

    // Zoomed slice [1700000060, 1700000120] isolates only the impaired buckets
    const zoomed = computeSeriesSummary(series, [1700000060, 1700000120]);
    expect(zoomed.sampleCount).toBe(2);
    expect(zoomed.bestMs).toBe(8);
    expect(zoomed.normalMs).toBeCloseTo(11, 3);
    expect(zoomed.highMs).toBe(30);
    expect(zoomed.lossPct).toBeCloseTo(30, 3);
    expect(zoomed.peakLossPct).toBe(50);
    expect(zoomed.startTs).toBe(1700000060);
    expect(zoomed.endTs).toBe(1700000120);

    // Zooming into a gap with zero samples must NOT leak out-of-window metrics
    const emptyGap = computeSeriesSummary(series, [1699990000, 1699993600]);
    expect(emptyGap.sampleCount).toBe(0);
    expect(emptyGap.bestMs).toBeNull();
    expect(emptyGap.normalMs).toBeNull();
    expect(emptyGap.highMs).toBeNull();
    expect(emptyGap.jitterMs).toBeNull();
    expect(emptyGap.startTs).toBe(1699990000);
    expect(emptyGap.endTs).toBe(1699993600);
    expect(sliceSeriesToBounds(series, [1699990000, 1699993600]).timestamps).toEqual([]);

    expect(sliceSeriesToBounds(series, [1700000060, 1700000120]).timestamps).toEqual([
      1700000060,
      1700000120,
    ]);
    expect(formatZoomRangeBadge(1000, 1045)).toBe("45S ZOOM");
    expect(formatZoomRangeBadge(1000, 1000 + 42 * 60)).toBe("42M ZOOM");
    expect(formatZoomRangeBadge(1000, 1000 + 75 * 60)).toBe("1H 15M ZOOM");
    expect(formatZoomRangeBadge(1000, 1000 + 2 * 3600)).toBe("2H ZOOM");
    expect(formatZoomRangeBadge(1000, 1000 + 2 * 86400)).toBe("2D ZOOM");
  });

  it("builds probe-free PNG evidence filenames and 24h dated time spans", () => {
    const name = buildEvidenceFilename(
      "Google Public DNS",
      "3h",
      new Date(2026, 10, 15, 14, 5, 9)
    );
    expect(name).toBe("smoker-google-public-dns-3h-20261115-140509.png");

    const t1 = Math.floor(new Date(2026, 10, 15, 16, 47, 30).getTime() / 1000);
    const t2 = Math.floor(new Date(2026, 10, 15, 19, 23, 44).getTime() / 1000);
    const span = formatEvidenceSpan(t1, t2);
    expect(span).toBe("15 Nov 2026 · 16:47:30 – 19:23:44");
    expect(span).not.toMatch(/am|pm/i);
  });

  it("renders both left latency (ms) and right packet loss (0%..100%) axes on exported PNG plots", () => {
    const texts: Array<{ text: string; x: number; y: number }> = [];
    const ctx = {
      strokeStyle: "#000",
      fillStyle: "#000",
      lineWidth: 1,
      lineCap: "butt",
      lineJoin: "miter",
      font: "",
      textAlign: "left",
      textBaseline: "alphabetic",
      save: vi.fn(),
      restore: vi.fn(),
      beginPath: vi.fn(),
      closePath: vi.fn(),
      rect: vi.fn(),
      clip: vi.fn(),
      moveTo: vi.fn(),
      lineTo: vi.fn(),
      arc: vi.fn(),
      fillRect: vi.fn(),
      fill: vi.fn(),
      stroke: vi.fn(),
      setLineDash: vi.fn(),
      fillText: vi.fn((text: string, x: number, y: number) => {
        texts.push({ text, x, y });
      }),
    } as unknown as CanvasRenderingContext2D;

    const geom = drawVectorSmokePlot(
      ctx,
      {
        probe_id: "p1",
        probe_name: "Local",
        location_label: "DC1",
        timestamps: [1700000000, 1700000060],
        min_ms: [4, 5],
        p25_ms: [5, 6],
        p50_ms: [6, 7],
        p75_ms: [7, 8],
        p95_ms: [8, 9],
        max_ms: [9, 10],
        jitter_ms: [0.5, 0.5],
        loss_pct: [0, 50],
      },
      20,
      66,
      800,
      264,
      20
    );

    const rightLabels = texts.filter((t) => t.x > geom.gRight);
    expect(rightLabels.map((t) => t.text)).toEqual(["0%", "25%", "50%", "75%", "100%"]);
    const leftLabels = texts.filter((t) => t.x < geom.gLeft);
    expect(leftLabels.some((t) => t.text.endsWith("ms"))).toBe(true);
  });
});

describe("exportSmokeChartPng cross-browser clipboard copy", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  function stubCanvasWithDeferredBlob() {
    let flushBlob: ((b: Blob | null) => void) | null = null;
    const fakeCtx = {
      scale: vi.fn(),
      fillRect: vi.fn(),
      strokeRect: vi.fn(),
      fillText: vi.fn(),
      measureText: vi.fn(() => ({ width: 48 })),
      save: vi.fn(),
      restore: vi.fn(),
      beginPath: vi.fn(),
      closePath: vi.fn(),
      rect: vi.fn(),
      clip: vi.fn(),
      moveTo: vi.fn(),
      lineTo: vi.fn(),
      arc: vi.fn(),
      fill: vi.fn(),
      stroke: vi.fn(),
      setLineDash: vi.fn(),
      drawImage: vi.fn(),
    } as unknown as CanvasRenderingContext2D;

    const origCreateElement = document.createElement.bind(document);
    vi.spyOn(document, "createElement").mockImplementation(((tag: string) => {
      if (tag === "canvas") {
        return {
          width: 0,
          height: 0,
          getContext: () => fakeCtx,
          toBlob: (cb: (b: Blob | null) => void) => {
            flushBlob = cb;
          },
        } as unknown as HTMLCanvasElement;
      }
      return origCreateElement(tag);
    }) as typeof document.createElement);

    return {
      resolveBlob: (b: Blob) => {
        if (!flushBlob) throw new Error("toBlob was not called yet");
        flushBlob(b);
      },
    };
  }

  const sampleSeries = {
    probe_id: "p1",
    probe_name: "Local",
    location_label: "DC1",
    timestamps: [1700000000, 1700000060],
    min_ms: [4, 5],
    p25_ms: [5, 6],
    p50_ms: [6, 7],
    p75_ms: [7, 8],
    p95_ms: [8, 9],
    max_ms: [9, 10],
    jitter_ms: [0.5, 0.5],
    loss_pct: [0, 0],
  };

  it("calls navigator.clipboard.write synchronously with Promise<Blob> BEFORE toBlob resolves (Safari/Firefox user-activation fix)", async () => {
    const { resolveBlob } = stubCanvasWithDeferredBlob();
    const receivedItems: Array<Record<string, Blob | Promise<Blob>>> = [];

    class FakeClipboardItem {
      data: Record<string, Blob | Promise<Blob>>;
      constructor(data: Record<string, Blob | Promise<Blob>>) {
        this.data = data;
        receivedItems.push(data);
      }
    }

    const writeMock = vi.fn(async (items: FakeClipboardItem[]) => {
      const val = items[0].data["image/png"];
      const resolved = await Promise.resolve(val);
      expect(resolved).toBeInstanceOf(Blob);
    });

    vi.stubGlobal("ClipboardItem", FakeClipboardItem);
    Object.defineProperty(navigator, "clipboard", {
      value: { write: writeMock },
      configurable: true,
    });

    const exportPromise = exportSmokeChartPng({
      series: sampleSeries,
      targetName: "Cloudflare DNS",
      targetHost: "1.1.1.1",
      rangeLabel: "3h",
    });

    // Crucial assertion: clipboard.write MUST already have been invoked synchronously
    // on the click stack BEFORE outCanvas.toBlob finishes!
    expect(writeMock).toHaveBeenCalledTimes(1);
    expect(receivedItems[0]["image/png"]).toBeInstanceOf(Promise);

    resolveBlob(new Blob(["png-bytes"], { type: "image/png" }));
    const outcome = await exportPromise;
    expect(outcome).toBe("copied");
  });

  it("retries with concrete Blob if ClipboardItem rejects Promise<Blob> on older browsers", async () => {
    const { resolveBlob } = stubCanvasWithDeferredBlob();
    const calls: unknown[] = [];

    class LegacyClipboardItem {
      data: Record<string, Blob | Promise<Blob>>;
      constructor(data: Record<string, Blob | Promise<Blob>>) {
        if (data["image/png"] instanceof Promise) {
          throw new TypeError("Promise<Blob> not supported in legacy ClipboardItem");
        }
        this.data = data;
        calls.push(data["image/png"]);
      }
    }

    const writeMock = vi.fn(async () => {});
    vi.stubGlobal("ClipboardItem", LegacyClipboardItem);
    Object.defineProperty(navigator, "clipboard", {
      value: { write: writeMock },
      configurable: true,
    });

    const exportPromise = exportSmokeChartPng({
      series: sampleSeries,
      targetName: "Cloudflare DNS",
      targetHost: "1.1.1.1",
      rangeLabel: "3h",
    });

    resolveBlob(new Blob(["png-bytes"], { type: "image/png" }));
    const outcome = await exportPromise;
    expect(outcome).toBe("copied");
    expect(writeMock).toHaveBeenCalledTimes(1);
    expect(calls[0]).toBeInstanceOf(Blob);
  });

  it("falls back to direct PNG download when navigator.clipboard is unavailable (insecure HTTP origin)", async () => {
    const { resolveBlob } = stubCanvasWithDeferredBlob();
    Object.defineProperty(navigator, "clipboard", {
      value: undefined,
      configurable: true,
    });

    const createObjectURL = vi.fn(() => "blob:mock-png");
    const revokeObjectURL = vi.fn();
    vi.stubGlobal("URL", { ...URL, createObjectURL, revokeObjectURL });
    const clickSpy = vi
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => {});

    const exportPromise = exportSmokeChartPng({
      series: sampleSeries,
      targetName: "Cloudflare DNS",
      targetHost: "1.1.1.1",
      rangeLabel: "3h",
    });

    resolveBlob(new Blob(["png-bytes"], { type: "image/png" }));
    const outcome = await exportPromise;
    expect(outcome).toBe("downloaded");
    expect(createObjectURL).toHaveBeenCalledTimes(1);
    expect(clickSpy).toHaveBeenCalledTimes(1);
  });

  it("renders 6-column range summary without top-right range pill, uses Threshold label, and colors PEAK red vs cyan against threshold", async () => {
    const blobHolder: { cb: ((b: Blob | null) => void) | null } = { cb: null };
    const drawnTexts: string[] = [];
    const drawnEntries: Array<{ text: string; fillStyle: string }> = [];
    const fakeCtx = {
      fillStyle: "#000000",
      strokeStyle: "#000000",
      scale: vi.fn(),
      fillRect: vi.fn(),
      strokeRect: vi.fn(),
      fillText: vi.fn(function (this: { fillStyle: string }, text: string) {
        drawnTexts.push(text);
        drawnEntries.push({ text, fillStyle: String(this.fillStyle) });
      }),
      measureText: vi.fn(() => ({ width: 48 })),
      save: vi.fn(),
      restore: vi.fn(),
      beginPath: vi.fn(),
      closePath: vi.fn(),
      rect: vi.fn(),
      clip: vi.fn(),
      moveTo: vi.fn(),
      lineTo: vi.fn(),
      arc: vi.fn(),
      fill: vi.fn(),
      stroke: vi.fn(),
      setLineDash: vi.fn(),
      drawImage: vi.fn(),
    } as unknown as CanvasRenderingContext2D;

    const origCreateElement = document.createElement.bind(document);
    vi.spyOn(document, "createElement").mockImplementation(((tag: string) => {
      if (tag === "canvas") {
        return {
          width: 0,
          height: 0,
          getContext: () => fakeCtx,
          toBlob: (cb: (b: Blob | null) => void) => {
            blobHolder.cb = cb;
          },
        } as unknown as HTMLCanvasElement;
      }
      return origCreateElement(tag);
    }) as typeof document.createElement);

    class FakeClipboardItem {
      data: Record<string, Blob | Promise<Blob>>;
      constructor(data: Record<string, Blob | Promise<Blob>>) {
        this.data = data;
      }
    }
    vi.stubGlobal("ClipboardItem", FakeClipboardItem);
    Object.defineProperty(navigator, "clipboard", {
      value: {
        write: vi.fn(async (items: FakeClipboardItem[]) => {
          await Promise.resolve(items[0].data["image/png"]);
        }),
      },
      configurable: true,
    });

    const t0 = 1700000000;
    const baseSeries = {
      probe_id: "p1",
      probe_name: "Local",
      location_label: "DC1",
      timestamps: [t0, t0 + 600, t0 + 1200, t0 + 1800],
      min_ms: [5, 8, 9, 5],
      p25_ms: [5, 8, 9, 5],
      p50_ms: [5.5, 10, 12, 5.5],
      p75_ms: [6, 11, 13, 6],
      p95_ms: [6.5, 14, 18, 6.5],
      max_ms: [7, 15, 20, 7],
      jitter_ms: [0.1, 1.0, 2.0, 0.1],
      loss_pct: [0, 20, 50, 0],
    };

    // Case 1: Zoomed slice with PEAK (18.0 ms) > Threshold (10.0 ms) -> PEAK colored red (#fb7185), no 10M ZOOM pill
    const exportOver = exportSmokeChartPng({
      series: baseSeries,
      targetName: "CYBER-LAMPUNG CGS",
      targetHost: "172.24.18.26",
      rangeLabel: "3h",
      warnMs: 10,
      visibleBounds: [t0 + 600, t0 + 1200],
      isZoomed: true,
    });

    blobHolder.cb?.(new Blob(["png-bytes"], { type: "image/png" }));
    expect(await exportOver).toBe("copied");

    expect(drawnTexts).not.toContain("10M ZOOM");
    expect(drawnTexts).not.toContain("3H");
    expect(drawnTexts).toContain("Host: 172.24.18.26 · Threshold 10.0 ms");
    expect(drawnTexts).not.toContain("WARN 10.0 ms");
    expect(drawnTexts).toContain("MIN (Best)");
    expect(drawnTexts).toContain("NORMAL (Avg)");
    expect(drawnTexts).toContain("PEAK (Max)");
    expect(drawnTexts).toContain("JITTER (Avg)");
    expect(drawnTexts).toContain("AVG LOSS");
    expect(drawnTexts).toContain("PEAK LOSS");
    expect(drawnTexts).toContain("8.0 ms");
    expect(drawnTexts).toContain("11.0 ms");
    expect(drawnTexts).toContain("18.0 ms");
    expect(drawnTexts).toContain("35.0%");
    expect(drawnTexts).toContain("50.0%");
    expect(drawnEntries.find((e) => e.text === "18.0 ms")?.fillStyle).toBe("#fb7185");

    // Case 2: Unzoomed with PEAK (18.0 ms) <= Threshold (25.0 ms) -> PEAK colored cyan (#22d3ee), no 3H pill
    drawnTexts.length = 0;
    drawnEntries.length = 0;
    const exportUnder = exportSmokeChartPng({
      series: baseSeries,
      targetName: "CYBER-LAMPUNG CGS",
      targetHost: "172.24.18.26",
      rangeLabel: "3h",
      warnMs: 25,
    });
    blobHolder.cb?.(new Blob(["png-bytes"], { type: "image/png" }));
    expect(await exportUnder).toBe("copied");

    expect(drawnTexts).not.toContain("3H");
    expect(drawnTexts).toContain("Host: 172.24.18.26 · Threshold 25.0 ms");
    expect(drawnEntries.find((e) => e.text === "18.0 ms")?.fillStyle).toBe("#22d3ee");
  });
});
