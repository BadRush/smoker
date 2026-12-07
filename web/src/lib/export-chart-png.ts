import {
  formatAxisTicks24,
  formatDateSpan24,
  formatDateTime24,
} from "./date-format";
import { drawSmokeScene } from "./smoke-canvas";
import {
  computeChartYUpper,
  computeSeriesSummary,
  formatLoss,
  formatMs,
  formatZoomRangeBadge,
  getLossAxisSplits,
  resolveGapThresholdSec,
  sliceSeriesToBounds,
  type ProbeSeriesInput,
  type SeriesEvidenceStats,
} from "./smoke-math";

export {
  computeSeriesSummary,
  formatZoomRangeBadge,
  sliceSeriesToBounds,
  type SeriesEvidenceStats,
};

function slugPart(raw: string): string {
  return (
    raw
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, "-")
      .replace(/^-+|-+$/g, "")
      .slice(0, 32) || "node"
  );
}

export function buildEvidenceFilename(
  targetName: string,
  rangeLabel: string,
  now = new Date()
): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(
    now.getHours()
  )}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
  return `smoker-${slugPart(targetName)}-${slugPart(rangeLabel || "live")}-${stamp}.png`;
}

export function formatEvidenceSpan(
  startSec: number | null,
  endSec: number | null
): string {
  return formatDateSpan24(startSec, endSec);
}

function computeNiceYScale(rawMax: number): { yMax: number; ticks: number[] } {
  const safeMax = Math.max(5, rawMax);
  const rawStep = safeMax / 3;
  const pow = Math.pow(10, Math.floor(Math.log10(rawStep)));
  const norm = rawStep / pow;
  const candidates = [1, 1.5, 2, 2.5, 5, 10];
  const niceMult = candidates.find((c) => c >= norm) ?? 10;
  const step = niceMult * pow;
  const yMax = step * 3;
  return {
    yMax,
    ticks: [0, step, step * 2, yMax],
  };
}

function computeNiceXTicks(startTs: number, endTs: number): number[] {
  const span = Math.max(1, endTs - startTs);
  const steps = [
    15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 14400, 21600, 43200, 86400,
  ];
  const incr = steps.find((s) => span / s <= 6) ?? Math.ceil(span / 5);
  const tzOffsetSec = new Date(startTs * 1000).getTimezoneOffset() * 60;
  const first =
    Math.ceil((startTs - tzOffsetSec) / incr) * incr + tzOffsetSec;
  const ticks: number[] = [];
  for (let t = first; t <= endTs; t += incr) {
    ticks.push(t);
  }
  if (ticks.length === 0) {
    ticks.push(startTs, endTs);
  }
  return ticks;
}

export interface SmokePlotBoxGeometry {
  gLeft: number;
  gTop: number;
  gW: number;
  gH: number;
  gRight: number;
  gBottom: number;
}

export function drawVectorSmokePlot(
  ctx: CanvasRenderingContext2D,
  series: ProbeSeriesInput,
  boxX: number,
  boxY: number,
  boxW: number,
  boxH: number,
  warnMs?: number | null,
  gapThresholdSec?: number | null
): SmokePlotBoxGeometry {
  const mLeft = 62;
  const mRight = 48;
  const mTop = 14;
  const mBottom = 38;
  const gLeft = boxX + mLeft;
  const gTop = boxY + mTop;
  const gW = boxW - mLeft - mRight;
  const gH = boxH - mTop - mBottom;
  const gRight = gLeft + gW;
  const gBottom = gTop + gH;

  const ts = series.timestamps;
  const startTs = ts[0] ?? 0;
  const endTs = Math.max(startTs + 1, ts[ts.length - 1] ?? startTs + 1);
  const effectiveWarn = warnMs ?? series.warn_ms ?? null;

  let dataMax = 5;
  for (let i = 0; i < ts.length; i++) {
    const candidate = series.p95_ms[i] ?? series.max_ms[i] ?? series.p50_ms[i] ?? 0;
    if (candidate > dataMax) dataMax = candidate;
  }
  const upperBound = computeChartYUpper(dataMax, effectiveWarn);
  const { yMax, ticks: yTicks } = computeNiceYScale(upperBound * 1.15);

  const toX = (t: number) => gLeft + ((t - startTs) / (endTs - startTs)) * gW;
  const toY = (v: number) =>
    gBottom - (Math.max(0, Math.min(yMax, v)) / yMax) * gH;

  // Horizontal Y grid & right-aligned latency axis labels (left side, ms)
  ctx.font = "11px 'JetBrains Mono', ui-monospace, monospace";
  ctx.textBaseline = "middle";
  for (const val of yTicks) {
    const y = Math.round(toY(val)) + 0.5;
    ctx.strokeStyle = "rgba(39, 39, 42, 0.85)";
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(gLeft, y);
    ctx.lineTo(gRight, y);
    ctx.stroke();

    ctx.fillStyle = "#a1a1aa";
    ctx.textAlign = "right";
    const lbl = `${val.toFixed(val > 0 && val < 10 ? 1 : 0)}ms`;
    ctx.fillText(lbl, gLeft - 8, y);
  }

  // Right-hand packet loss Y-axis ticks & labels (0%..100%)
  ctx.textAlign = "left";
  ctx.textBaseline = "middle";
  for (const pct of getLossAxisSplits(false)) {
    const y = Math.round(gBottom - (pct / 100) * gH) + 0.5;
    ctx.strokeStyle = "#27272a";
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(gRight, y);
    ctx.lineTo(gRight + 4, y);
    ctx.stroke();

    ctx.fillStyle = "#a1a1aa";
    ctx.fillText(`${pct}%`, gRight + 8, y);
  }

  // Vertical X grid & strict 24h + date ticks (never clipped at the bottom)
  const xTicks = computeNiceXTicks(startTs, endTs);
  const xLabels = formatAxisTicks24(xTicks);
  ctx.textAlign = "center";
  ctx.textBaseline = "top";
  for (let i = 0; i < xTicks.length; i++) {
    const x = Math.round(toX(xTicks[i])) + 0.5;
    ctx.strokeStyle = "rgba(39, 39, 42, 0.7)";
    ctx.lineWidth = 1;
    ctx.beginPath();
    ctx.moveTo(x, gTop);
    ctx.lineTo(x, gBottom);
    ctx.stroke();

    const raw = xLabels[i];
    if (!raw || x < gLeft + 16 || x > gRight - 16) continue;
    const lines = raw.split("\n");
    ctx.fillStyle = "#a1a1aa";
    ctx.fillText(lines[0], x, gBottom + 6);
    if (lines[1]) {
      ctx.fillStyle = "#71717a";
      ctx.fillText(lines[1], x, gBottom + 20);
    }
  }
  ctx.textAlign = "left";
  ctx.textBaseline = "alphabetic";

  drawSmokeScene({
    ctx,
    series,
    box: { left: gLeft, top: gTop, width: gW, height: gH },
    toX,
    toY,
    yMax,
    warnMs: effectiveWarn,
    gapThresholdSec,
  });

  return { gLeft, gTop, gW, gH, gRight, gBottom };
}

export const DEFAULT_EVIDENCE_BRAND_NAME = "Smoker by anamBadrus";
export const EVIDENCE_BRAND_STORAGE_KEY = "smoker.branding.name.v1";

export function getEvidenceBrandName(): string {
  if (typeof window === "undefined") return DEFAULT_EVIDENCE_BRAND_NAME;
  try {
    const raw = window.localStorage.getItem(EVIDENCE_BRAND_STORAGE_KEY);
    const clean = raw?.trim() ?? "";
    return clean || DEFAULT_EVIDENCE_BRAND_NAME;
  } catch {
    return DEFAULT_EVIDENCE_BRAND_NAME;
  }
}

export function saveEvidenceBrandName(name: string | null | undefined): void {
  if (typeof window === "undefined") return;
  try {
    const clean = (name ?? "").trim();
    if (clean) {
      window.localStorage.setItem(EVIDENCE_BRAND_STORAGE_KEY, clean);
    } else {
      window.localStorage.removeItem(EVIDENCE_BRAND_STORAGE_KEY);
    }
  } catch {
    // ignore storage errors
  }
}

export interface ExportChartOptions {
  chartContainer?: HTMLElement | null;
  series: ProbeSeriesInput;
  targetName?: string;
  targetHost?: string;
  rangeLabel?: string;
  warnMs?: number | null;
  bucketSec?: number | null;
  intervalSec?: number | null;
  brandName?: string | null;
  /** Active visible time bounds [minTs, maxTs] (drag-zoom or custom window) to slice plot & summary. */
  visibleBounds?: readonly [number, number] | null;
  /** True when user has actively drag-zoomed into a sub-window of the chart. */
  isZoomed?: boolean;
}

export type ExportPngResult = "copied" | "downloaded";

export async function exportSmokeChartPng({
  chartContainer,
  series,
  targetName,
  targetHost,
  rangeLabel,
  warnMs,
  bucketSec,
  intervalSec,
  brandName,
  visibleBounds,
  isZoomed = false,
}: ExportChartOptions): Promise<ExportPngResult> {
  const effectiveSeries = visibleBounds
    ? sliceSeriesToBounds(series, visibleBounds)
    : series;
  const srcCanvas = chartContainer?.querySelector("canvas") ?? null;
  if (series.timestamps.length === 0 && !srcCanvas) {
    throw new Error("Chart canvas is not ready yet");
  }

  const dpr = 2;
  const padX = 20;
  const headerH = 66;
  const plotH = 264;
  const statsH = 50;
  const footerH = 28;
  const contentW = 840;
  const plotW = contentW - padX * 2;
  const totalH = headerH + plotH + statsH + footerH;

  const outCanvas = document.createElement("canvas");
  outCanvas.width = contentW * dpr;
  outCanvas.height = totalH * dpr;
  const ctx = outCanvas.getContext("2d");
  if (!ctx) {
    throw new Error("Canvas 2D context unavailable");
  }
  ctx.scale(dpr, dpr);

  // Outer card background & border
  ctx.fillStyle = "#0b0f17";
  ctx.fillRect(0, 0, contentW, totalH);
  ctx.strokeStyle = "#27272a";
  ctx.lineWidth = 1;
  ctx.strokeRect(0.5, 0.5, contentW - 1, totalH - 1);

  // Header: Target Title & Host (Probe info intentionally omitted for external evidence)
  const titleText = targetName || targetHost || "Monitored Target";
  ctx.fillStyle = "#f4f4f5";
  ctx.font = "700 15px Inter, system-ui, -apple-system, sans-serif";
  ctx.fillText(titleText, padX, 26);

  const effectiveWarn = warnMs ?? effectiveSeries.warn_ms ?? null;
  const warnSuffix =
    effectiveWarn !== null && effectiveWarn > 0
      ? ` · Warn ${formatMs(effectiveWarn)}`
      : "";
  const hostSubtitle = targetHost
    ? `Host: ${targetHost}${warnSuffix}`
    : `SmokePing Latency & Packet Loss${warnSuffix}`;
  ctx.fillStyle = "#a1a1aa";
  ctx.font = "12px 'JetBrains Mono', ui-monospace, monospace";
  ctx.fillText(hostSubtitle, padX, 46);

  // Top-right Range pill & 24h timestamp span with date (follows active zoom slice when zoomed)
  const stats = computeSeriesSummary(series, visibleBounds);
  const rangeText =
    isZoomed && stats.startTs !== null && stats.endTs !== null
      ? formatZoomRangeBadge(stats.startTs, stats.endTs)
      : (rangeLabel || "Live").toUpperCase();
  const spanText = formatEvidenceSpan(stats.startTs, stats.endTs);

  ctx.font = "700 11px 'JetBrains Mono', ui-monospace, monospace";
  const pillW = Math.max(44, ctx.measureText(rangeText).width + 18);
  const pillX = contentW - padX - pillW;
  ctx.fillStyle = isZoomed
    ? "rgba(245, 158, 11, 0.16)"
    : "rgba(16, 185, 129, 0.16)";
  ctx.fillRect(pillX, 12, pillW, 20);
  ctx.strokeStyle = isZoomed
    ? "rgba(245, 158, 11, 0.5)"
    : "rgba(16, 185, 129, 0.45)";
  ctx.strokeRect(pillX + 0.5, 12.5, pillW - 1, 19);
  ctx.fillStyle = isZoomed ? "#fbbf24" : "#34d399";
  ctx.fillText(rangeText, pillX + 9, 26);

  ctx.fillStyle = "#d4d4d8";
  ctx.font = "11px 'JetBrains Mono', ui-monospace, monospace";
  const spanW = ctx.measureText(spanText).width;
  ctx.fillText(spanText, contentW - padX - spanW, 47);

  // Plot Canvas Frame
  ctx.fillStyle = "#090d14";
  ctx.fillRect(padX, headerH, plotW, plotH);
  if (effectiveSeries.timestamps.length > 0) {
    const gapThresholdSec = resolveGapThresholdSec({
      timestamps: effectiveSeries.timestamps,
      bucketSec,
      intervalSec,
      rangeLabel,
    });
    drawVectorSmokePlot(
      ctx,
      effectiveSeries,
      padX,
      headerH,
      plotW,
      plotH,
      effectiveWarn,
      gapThresholdSec
    );
  } else if (srcCanvas) {
    ctx.drawImage(srcCanvas, padX, headerH, plotW, plotH);
  }
  ctx.strokeStyle = "#1f2937";
  ctx.strokeRect(padX + 0.5, headerH + 0.5, plotW - 1, plotH - 1);

  // Metrics Summary Bar (6 clean range-based columns: MIN, NORMAL, PEAK, JITTER, AVG LOSS, PEAK LOSS)
  const statsY = headerH + plotH;
  ctx.fillStyle = "#111827";
  ctx.fillRect(padX, statsY + 6, plotW, 38);
  ctx.strokeStyle = "#27272a";
  ctx.strokeRect(padX + 0.5, statsY + 6.5, plotW - 1, 37);

  const lossColor = (pct: number) =>
    pct >= 50 ? "#fb7185" : pct > 0 ? "#fbbf24" : "#34d399";

  const items = [
    { label: "MIN (Best)", value: formatMs(stats.bestMs), color: "#e4e4e7" },
    { label: "NORMAL (Avg)", value: formatMs(stats.normalMs), color: "#34d399" },
    { label: "PEAK (Max)", value: formatMs(stats.highMs), color: "#22d3ee" },
    { label: "JITTER (Avg)", value: formatMs(stats.jitterMs), color: "#d4d4d8" },
    {
      label: "AVG LOSS",
      value: stats.sampleCount > 0 ? formatLoss(stats.lossPct) : "—",
      color: stats.sampleCount > 0 ? lossColor(stats.lossPct) : "#9ca3af",
    },
    {
      label: "PEAK LOSS",
      value: stats.sampleCount > 0 ? formatLoss(stats.peakLossPct) : "—",
      color: stats.sampleCount > 0 ? lossColor(stats.peakLossPct) : "#9ca3af",
    },
  ];
  const colW = plotW / items.length;
  items.forEach((item, idx) => {
    const x = padX + idx * colW + 12;
    ctx.fillStyle = "#9ca3af";
    ctx.font = "10px 'JetBrains Mono', ui-monospace, monospace";
    ctx.fillText(item.label, x, statsY + 20);
    ctx.fillStyle = item.color;
    ctx.font = "700 12px 'JetBrains Mono', ui-monospace, monospace";
    ctx.fillText(item.value, x, statsY + 36);
  });

  // Watermark Footer (24h + Date Detail)
  const footerY = totalH - 9;
  const watermarkText =
    (brandName ?? getEvidenceBrandName()).trim() || DEFAULT_EVIDENCE_BRAND_NAME;
  ctx.fillStyle = "#71717a";
  ctx.font = "10px 'JetBrains Mono', ui-monospace, monospace";
  ctx.fillText(watermarkText, padX, footerY);
  const capturedLabel = `Captured ${formatDateTime24(new Date())}`;
  const capW = ctx.measureText(capturedLabel).width;
  ctx.fillText(capturedLabel, contentW - padX - capW, footerY);

  // Wrap canvas.toBlob in a Promise WITHOUT awaiting first so that
  // navigator.clipboard.write() runs synchronously inside the user's click
  // gesture. Awaiting before write() expires transient user activation in
  // Safari and Firefox and causes NotAllowedError -> unwanted file download.
  const blobPromise = new Promise<Blob>((resolve, reject) => {
    outCanvas.toBlob((b) => {
      if (b) resolve(b);
      else reject(new Error("PNG encoding failed"));
    }, "image/png");
  });

  if (
    typeof navigator !== "undefined" &&
    navigator.clipboard &&
    typeof navigator.clipboard.write === "function" &&
    typeof ClipboardItem !== "undefined"
  ) {
    try {
      await navigator.clipboard.write([
        new ClipboardItem({ "image/png": blobPromise }),
      ]);
      return "copied";
    } catch {
      // Fallback retry for older Chromium/WebKit versions that require a
      // concrete Blob rather than a Promise<Blob> in ClipboardItem.
      try {
        const resolvedBlob = await blobPromise;
        await navigator.clipboard.write([
          new ClipboardItem({ "image/png": resolvedBlob }),
        ]);
        return "copied";
      } catch {
        // Fallback to direct file download on insecure HTTP non-localhost
        // origins (window.isSecureContext === false) or permission denial.
      }
    }
  }

  const blob = await blobPromise;
  const url = URL.createObjectURL(blob);
  try {
    const link = document.createElement("a");
    link.href = url;
    link.download = buildEvidenceFilename(
      targetName || targetHost || "target",
      isZoomed ? rangeText : rangeLabel || "live"
    );
    document.body.appendChild(link);
    link.click();
    link.remove();
  } finally {
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
  return "downloaded";
}
