import { afterEach, describe, expect, it, vi } from "vitest";
import {
  buildEvidenceFilename,
  computeSeriesSummary,
  DEFAULT_EVIDENCE_BRAND_NAME,
  drawVectorSmokePlot,
  exportSmokeChartPng,
  formatEvidenceSpan,
  getEvidenceBrandName,
  saveEvidenceBrandName,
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

  it("computes BEST, NORMAL, HIGH, JITTER, and AVG LOSS summary across buckets", () => {
    const summary = computeSeriesSummary({
      probe_id: "p1",
      probe_name: "probe-local",
      location_label: "Local",
      timestamps: [1700000000, 1700000060, 1700000120],
      min_ms: [10, 8, null],
      p25_ms: [12, 10, null],
      p50_ms: [15, 11, null],
      p75_ms: [18, 14, null],
      p95_ms: [24, 30, null],
      max_ms: [28, 35, null],
      jitter_ms: [1.5, 2.5, null],
      loss_pct: [0, 10, 20],
    });

    expect(summary.bestMs).toBe(8);
    expect(summary.normalMs).toBeCloseTo(13, 3);
    expect(summary.highMs).toBe(30);
    expect(summary.jitterMs).toBeCloseTo(2, 3);
    expect(summary.lossPct).toBeCloseTo(10, 3);
    expect(summary.startTs).toBe(1700000000);
    expect(summary.endTs).toBe(1700000120);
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
});
