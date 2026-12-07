import type { MatrixCell, Probe, ProbeSeries, SparkPoint, Target } from "./api";

export type CellStatus = "healthy" | "degraded" | "loss" | "down" | "unknown";

export interface ProbeSeriesInput {
  probe_id: string;
  probe_name: string;
  location_label: string;
  baseline_ms?: number | null;
  warn_ms?: number | null;
  timestamps: number[];
  min_ms: Array<number | null>;
  p25_ms: Array<number | null>;
  p50_ms: Array<number | null>;
  p75_ms: Array<number | null>;
  p95_ms: Array<number | null>;
  max_ms: Array<number | null>;
  jitter_ms: Array<number | null>;
  loss_pct: number[];
}

export type TraceSeverity = "normal" | "warn" | "critical";

export const TRACE_COLORS = {
  normal: {
    stroke: "#10B981",
    outerCloud: "rgba(16, 185, 129, 0.12)",
    innerCloud: "rgba(16, 185, 129, 0.28)",
  },
  warn: {
    stroke: "#FBBF24",
    outerCloud: "rgba(245, 158, 11, 0.16)",
    innerCloud: "rgba(245, 158, 11, 0.32)",
  },
  critical: {
    stroke: "#F43F5E",
    outerCloud: "rgba(244, 63, 94, 0.18)",
    innerCloud: "rgba(244, 63, 94, 0.34)",
  },
} as const;

function severityRank(sev: TraceSeverity): number {
  switch (sev) {
    case "critical":
      return 2;
    case "warn":
      return 1;
    default:
      return 0;
  }
}

export function worseSeverity(a: TraceSeverity, b: TraceSeverity): TraceSeverity {
  return severityRank(b) > severityRank(a) ? b : a;
}

/**
 * Classifies a single time-series sample bucket into normal (green), warn (yellow),
 * or critical (red) matching backend RollingCache.BuildMatrixCells rules:
 * - critical: loss_pct >= 50%
 * - warn: 0 < loss_pct < 50%, OR p50 >= warnMs, OR p95 >= warnMs * 1.25
 * - normal: otherwise
 */
export function classifySampleSeverity(input: {
  p50: number | null | undefined;
  p95?: number | null | undefined;
  lossPct?: number | null | undefined;
  warnMs?: number | null | undefined;
}): TraceSeverity {
  const loss = input.lossPct ?? 0;
  if (loss >= 50) return "critical";
  if (loss > 0) return "warn";
  const warn = input.warnMs ?? null;
  if (warn !== null && warn > 0) {
    if (input.p50 !== null && input.p50 !== undefined && input.p50 >= warn) {
      return "warn";
    }
    if (
      input.p95 !== null &&
      input.p95 !== undefined &&
      input.p95 >= warn * 1.25
    ) {
      return "warn";
    }
  }
  return "normal";
}

export interface TargetThresholdConfigLike {
  latency_warn_ms?: number | null;
  probe_latency_overrides?: Record<string, number> | null;
  timeout_ms?: number | null;
}

/**
 * Resolves the effective latency warning threshold (in ms) for a (Target, Probe) pair,
 * preferring authoritative backend cell/series values and falling back to the exact
 * backend priority chain: probe override -> target latency_warn_ms -> adaptive P25 -> timeout * 0.5.
 */
export function resolveEffectiveWarnMs(input: {
  cellWarnMs?: number | null;
  seriesWarnMs?: number | null;
  target?: TargetThresholdConfigLike | null;
  probeId?: string | null;
  series?: Pick<ProbeSeriesInput, "p25_ms" | "p50_ms"> | null;
}): number | null {
  if (input.cellWarnMs !== null && input.cellWarnMs !== undefined && input.cellWarnMs > 0) {
    return input.cellWarnMs;
  }
  if (input.seriesWarnMs !== null && input.seriesWarnMs !== undefined && input.seriesWarnMs > 0) {
    return input.seriesWarnMs;
  }
  const tgt = input.target;
  if (tgt && input.probeId && tgt.probe_latency_overrides) {
    const ov = tgt.probe_latency_overrides[input.probeId];
    if (typeof ov === "number" && ov > 0) {
      return ov;
    }
  }
  if (tgt && typeof tgt.latency_warn_ms === "number" && tgt.latency_warn_ms > 0) {
    return tgt.latency_warn_ms;
  }
  if (input.series) {
    const samples: number[] = [];
    const src = input.series.p25_ms.length > 0 ? input.series.p25_ms : input.series.p50_ms;
    for (const v of src) {
      if (v !== null && v !== undefined && Number.isFinite(v) && v > 0) {
        samples.push(v);
      }
    }
    if (samples.length > 0) {
      samples.sort((a, b) => a - b);
      const idx = Math.min(samples.length - 1, Math.max(0, Math.floor(samples.length * 0.25)));
      const base = samples[idx];
      return Math.round(Math.max(base * 2, base + 15) * 100) / 100;
    }
  }
  if (tgt && typeof tgt.timeout_ms === "number" && tgt.timeout_ms > 0) {
    return Math.round(tgt.timeout_ms * 0.5 * 100) / 100;
  }
  return null;
}

/**
 * Computes the chart Y-axis upper bound (before 1.15x headroom padding), gently
 * including warnMs only when warnMs is reasonably close to observed data (<= 1.35x)
 * so fallback 500ms thresholds never flatten low-latency (~8ms) graphs.
 */
export function computeChartYUpper(
  dataTop: number,
  warnMs?: number | null
): number {
  const safeTop = Math.max(5, dataTop || 5);
  if (warnMs && warnMs > 0 && warnMs <= safeTop * 1.35) {
    return Math.max(safeTop, warnMs * 1.08);
  }
  return safeTop;
}

export function formatMs(val: number | null | undefined): string {
  if (val === null || val === undefined || Number.isNaN(val)) {
    return "—";
  }
  if (val < 1) {
    return `${val.toFixed(2)} ms`;
  }
  if (val < 100) {
    return `${val.toFixed(1)} ms`;
  }
  return `${Math.round(val)} ms`;
}

export function formatLoss(pct: number | null | undefined): string {
  if (pct === null || pct === undefined || Number.isNaN(pct)) {
    return "0.0%";
  }
  return `${pct.toFixed(1)}%`;
}

export function statusVisuals(status: CellStatus): {
  label: string;
  badgeClass: string;
  cellClass: string;
  dotClass: string;
} {
  switch (status) {
    case "healthy":
      return {
        label: "OK",
        badgeClass: "bg-emerald-950/85 text-emerald-300 border-emerald-500/35",
        cellClass: "bg-emerald-500/10 hover:bg-emerald-500/20 border-emerald-500/25",
        dotClass: "bg-emerald-400",
      };
    case "degraded":
      return {
        label: "HIGH RTT",
        badgeClass: "bg-amber-950/85 text-amber-300 border-amber-500/40",
        cellClass: "bg-amber-500/10 hover:bg-amber-500/20 border-amber-500/35",
        dotClass: "bg-amber-400",
      };
    case "loss":
      return {
        label: "LOSS",
        badgeClass: "bg-orange-950/85 text-orange-200 border-orange-500/40",
        cellClass: "bg-orange-500/10 hover:bg-orange-500/20 border-orange-500/35",
        dotClass: "bg-orange-400",
      };
    case "down":
      return {
        label: "DOWN",
        badgeClass: "bg-rose-950/85 text-rose-200 border-rose-500/45",
        cellClass: "bg-rose-500/15 hover:bg-rose-500/25 border-rose-500/45",
        dotClass: "bg-rose-500",
      };
    default:
      return {
        label: "NO DATA",
        badgeClass: "bg-zinc-800 text-zinc-400 border-zinc-700",
        cellClass: "bg-zinc-900/60 hover:bg-zinc-800/60 border-zinc-800",
        dotClass: "bg-zinc-500",
      };
  }
}

export function appendLiveTick(
  series: ProbeSeriesInput,
  tsSec: number,
  rttMs: number | null,
  jitterMs: number | null,
  isLoss: boolean,
  maxWindowSec = 300
): ProbeSeriesInput {
  const len = series.timestamps.length;
  if (len > 0 && series.timestamps[len - 1] === tsSec) {
    return series;
  }

  const nextTimestamps = [...series.timestamps, tsSec];
  const nextMin = [...series.min_ms, rttMs];
  const nextP25 = [...series.p25_ms, rttMs];
  const nextP50 = [...series.p50_ms, rttMs];
  const nextP75 = [...series.p75_ms, rttMs];
  const nextP95 = [...series.p95_ms, rttMs];
  const nextMax = [...series.max_ms, rttMs];
  const nextJitter = [...series.jitter_ms, jitterMs];
  const nextLoss = [...series.loss_pct, isLoss ? 100 : 0];

  const cutoff = tsSec - maxWindowSec;
  let trim = 0;
  while (trim < nextTimestamps.length && nextTimestamps[trim] < cutoff) {
    trim++;
  }

  return {
    ...series,
    timestamps: nextTimestamps.slice(trim),
    min_ms: nextMin.slice(trim),
    p25_ms: nextP25.slice(trim),
    p50_ms: nextP50.slice(trim),
    p75_ms: nextP75.slice(trim),
    p95_ms: nextP95.slice(trim),
    max_ms: nextMax.slice(trim),
    jitter_ms: nextJitter.slice(trim),
    loss_pct: nextLoss.slice(trim),
  };
}

/** Appends or coalesces a live sparkline sample while keeping a fixed sliding window. */
export function appendSparkPoint(
  points: SparkPoint[] | undefined,
  next: SparkPoint,
  maxPoints = 36
): SparkPoint[] {
  const list = points ? [...points] : [];
  const last = list[list.length - 1];
  if (last && next.ts < last.ts) {
    return list;
  }
  if (last && next.ts === last.ts) {
    list[list.length - 1] = next;
  } else {
    list.push(next);
  }
  return list.length > maxPoints ? list.slice(list.length - maxPoints) : list;
}

/** Converts matrix rolling sparkline buckets into a ProbeSeriesInput for compact uPlot cards. */
export function sparklineToProbeSeries(
  probeId: string,
  probeName: string,
  locationLabel: string,
  points: SparkPoint[] | undefined,
  jitterMs = 0,
  warnMs?: number | null,
  baselineMs?: number | null
): ProbeSeriesInput {
  const list = points ?? [];
  const timestamps: number[] = [];
  const minMs: Array<number | null> = [];
  const p25Ms: Array<number | null> = [];
  const p50Ms: Array<number | null> = [];
  const p75Ms: Array<number | null> = [];
  const p95Ms: Array<number | null> = [];
  const maxMs: Array<number | null> = [];
  const jitterArr: Array<number | null> = [];
  const lossPct: number[] = [];

  for (const pt of list) {
    timestamps.push(pt.ts);
    minMs.push(pt.min);
    p50Ms.push(pt.p50);
    p95Ms.push(pt.p95);
    maxMs.push(pt.p95);
    p25Ms.push(pt.min !== null && pt.p50 !== null ? (pt.min + pt.p50) / 2 : pt.p50);
    p75Ms.push(pt.p50 !== null && pt.p95 !== null ? (pt.p50 + pt.p95) / 2 : pt.p50);
    jitterArr.push(pt.p50 !== null ? jitterMs : null);
    lossPct.push(pt.loss ?? 0);
  }

  return {
    probe_id: probeId,
    probe_name: probeName,
    location_label: locationLabel,
    baseline_ms: baselineMs ?? null,
    warn_ms: warnMs ?? null,
    timestamps,
    min_ms: minMs,
    p25_ms: p25Ms,
    p50_ms: p50Ms,
    p75_ms: p75Ms,
    p95_ms: p95Ms,
    max_ms: maxMs,
    jitter_ms: jitterArr,
    loss_pct: lossPct,
  };
}

/**
 * Maps UI time-window labels (5m..1y, including "Live 5m" or "15m Live") to seconds.
 */
export function rangeKeyToSeconds(rangeKey?: string | null): number | null {
  if (!rangeKey) return null;
  const clean = rangeKey.trim().toLowerCase();
  const match = clean.match(/(?:^|\s)(5m|15m|1h|3h|6h|12h|24h|3d|7d|30d|1y)(?:\s|$)/);
  const token = match ? match[1] : clean;
  switch (token) {
    case "5m":
      return 5 * 60;
    case "15m":
      return 15 * 60;
    case "1h":
      return 3600;
    case "3h":
      return 3 * 3600;
    case "6h":
      return 6 * 3600;
    case "12h":
      return 12 * 3600;
    case "24h":
      return 24 * 3600;
    case "3d":
      return 3 * 86400;
    case "7d":
      return 7 * 86400;
    case "30d":
      return 30 * 86400;
    case "1y":
      return 365 * 86400;
    default:
      return null;
  }
}

/**
 * Computes canonical X-axis [minSec, maxSec] bounds aligned to the active time window
 * so new targets or partially populated histories preserve the selected horizon.
 * When fixedBounds is provided (e.g. a custom historical date range), it takes precedence.
 */
export function computeChartXBounds(
  timestamps: readonly number[],
  windowSec?: number | null,
  nowSec = Math.floor(Date.now() / 1000),
  fixedBounds?: readonly [number, number] | null
): [number, number] | null {
  if (
    fixedBounds &&
    Number.isFinite(fixedBounds[0]) &&
    Number.isFinite(fixedBounds[1]) &&
    fixedBounds[1] > fixedBounds[0]
  ) {
    return [fixedBounds[0], fixedBounds[1]];
  }
  if (timestamps.length === 0 && (!windowSec || windowSec <= 0)) {
    return null;
  }
  const latestTs = timestamps.length > 0 ? timestamps[timestamps.length - 1] : nowSec;
  const isHistoricalFixture = timestamps.length > 0 && nowSec - latestTs > 600;
  const maxX = isHistoricalFixture ? latestTs : Math.max(latestTs, nowSec);
  if (windowSec && windowSec > 0) {
    return [maxX - windowSec, maxX];
  }
  const firstTs = timestamps[0] ?? maxX;
  return firstTs < maxX ? [firstTs, maxX] : [maxX - 60, maxX];
}

/**
 * Merges historical DB quantile series with the ultra-recent rolling cache sparkline
 * so the trailing live edge advances smoothly on every active time range.
 * Set skipLiveMerge=true for historical custom windows so live samples are not appended.
 */
export function mergeProbeSeriesWithCell(
  dbSeries: ProbeSeries | undefined,
  cell: MatrixCell,
  probeName: string,
  range: string,
  skipLiveMerge = false
): ProbeSeriesInput {
  const warnMs = cell.warn_ms ?? dbSeries?.warn_ms ?? null;
  const baselineMs = cell.baseline_ms ?? dbSeries?.baseline_ms ?? null;
  if (skipLiveMerge) {
    if (dbSeries) {
      return {
        ...dbSeries,
        warn_ms: warnMs,
        baseline_ms: baselineMs,
      };
    }
    return sparklineToProbeSeries(
      cell.probe_id,
      probeName,
      "",
      [],
      cell.jitter_ms,
      warnMs,
      baselineMs
    );
  }
  const wSec = rangeKeyToSeconds(range);
  const rawSpark = cell.sparkline ?? [];
  const latestSparkTs =
    rawSpark.length > 0 ? rawSpark[rawSpark.length - 1].ts : 0;
  const spark =
    wSec && latestSparkTs > 0
      ? rawSpark.filter((pt) => pt.ts >= latestSparkTs - wSec)
      : rawSpark;
  if (!dbSeries || dbSeries.timestamps.length === 0) {
    return sparklineToProbeSeries(
      cell.probe_id,
      probeName,
      "",
      spark,
      cell.jitter_ms,
      warnMs,
      baselineMs
    );
  }

  if (spark.length === 0) {
    return {
      ...dbSeries,
      warn_ms: warnMs,
      baseline_ms: baselineMs,
    };
  }

  const lastTs = dbSeries.timestamps[dbSeries.timestamps.length - 1] ?? 0;
  const trailing: SparkPoint[] = spark.filter((pt) => pt.ts > lastTs);
  if (trailing.length === 0) {
    return {
      ...dbSeries,
      warn_ms: warnMs,
      baseline_ms: baselineMs,
    };
  }

  const extra = sparklineToProbeSeries(
    cell.probe_id,
    probeName,
    dbSeries.location_label,
    trailing,
    cell.jitter_ms,
    warnMs,
    baselineMs
  );

  return {
    ...dbSeries,
    warn_ms: warnMs,
    baseline_ms: baselineMs,
    timestamps: [...dbSeries.timestamps, ...extra.timestamps],
    min_ms: [...dbSeries.min_ms, ...extra.min_ms],
    p25_ms: [...dbSeries.p25_ms, ...extra.p25_ms],
    p50_ms: [...dbSeries.p50_ms, ...extra.p50_ms],
    p75_ms: [...dbSeries.p75_ms, ...extra.p75_ms],
    p95_ms: [...dbSeries.p95_ms, ...extra.p95_ms],
    max_ms: [...dbSeries.max_ms, ...extra.max_ms],
    jitter_ms: [...dbSeries.jitter_ms, ...extra.jitter_ms],
    loss_pct: [...dbSeries.loss_pct, ...extra.loss_pct],
  };
}

export const FULL_LOSS_AXIS_SPLITS = [0, 25, 50, 75, 100] as const;
export const COMPACT_LOSS_AXIS_SPLITS = [0, 50, 100] as const;

/** Returns canonical right-hand Y-axis percentage ticks for compact or full graphs. */
export function getLossAxisSplits(compact = false): number[] {
  return compact ? [...COMPACT_LOSS_AXIS_SPLITS] : [...FULL_LOSS_AXIS_SPLITS];
}

export interface WindowLossSummary {
  sampleCount: number;
  avgLossPct: number;
  peakLossPct: number;
}

/**
 * Computes average and peak packet loss (%) across samples within [minTs, maxTs].
 * When minTs/maxTs are omitted, evaluates the entire series.
 */
export function computeWindowLossSummary(
  timestamps: readonly number[],
  lossPct: readonly number[],
  minTs?: number | null,
  maxTs?: number | null
): WindowLossSummary {
  let count = 0;
  let sum = 0;
  let peak = 0;
  const len = Math.min(timestamps.length, lossPct.length);

  for (let i = 0; i < len; i++) {
    const ts = timestamps[i];
    if (minTs !== null && minTs !== undefined && ts < minTs) continue;
    if (maxTs !== null && maxTs !== undefined && ts > maxTs) continue;
    const raw = lossPct[i];
    if (typeof raw !== "number" || !Number.isFinite(raw)) continue;
    const clamped = Math.min(100, Math.max(0, raw));
    count++;
    sum += clamped;
    if (clamped > peak) {
      peak = clamped;
    }
  }

  return {
    sampleCount: count,
    avgLossPct: count > 0 ? sum / count : 0,
    peakLossPct: peak,
  };
}

export interface TargetProbeBestPath {
  probeId: string;
  probeName: string;
  baselineMs: number | null;
  autoWarnMs: number;
  effectiveWarnMs: number;
  overrideMs: number | null;
}

export interface TargetBestPathSummary {
  probeEntries: TargetProbeBestPath[];
  primaryBaselineMs: number | null;
  primaryAutoWarnMs: number;
  concreteFillMs: number | null;
  recommendedRuleThresholdMs: number;
}

/**
 * Resolves live Best-Path telemetry (P25 baseline & effective Warn RTT) for each probe assigned to a target,
 * and computes recommended High Latency (P95) alert rule threshold:
 * - If target already sets explicit latency_warn_ms > 0 -> uses target.latency_warn_ms
 * - If 1 assigned probe -> auto-fills rounded effective Warn RTT (ms) from Best-Path
 * - If multi-probe with 0=Auto -> returns 0 (dynamic per-path Auto Best-Path)
 */
export function resolveTargetBestPathSummary(
  target: Pick<
    Target,
    | "id"
    | "assign_all_probes"
    | "probe_ids"
    | "latency_warn_ms"
    | "probe_latency_overrides"
    | "timeout_ms"
  >,
  cells: readonly MatrixCell[],
  probes: readonly Pick<Probe, "id" | "name">[]
): TargetBestPathSummary {
  const assignedProbes = target.assign_all_probes
    ? probes
    : probes.filter((p) => (target.probe_ids ?? []).includes(p.id));
  const targetCells = cells.filter((c) => c.target_id === target.id);
  const cellByProbe = new Map(targetCells.map((c) => [c.probe_id, c]));

  const fallbackTimeoutWarn =
    Math.round(
      (target.timeout_ms && target.timeout_ms > 0 ? target.timeout_ms : 1000) *
        0.5 *
        100
    ) / 100;

  const probeEntries: TargetProbeBestPath[] = assignedProbes.map((p) => {
    const cell = cellByProbe.get(p.id);
    const baselineMs =
      cell?.baseline_ms !== null &&
      cell?.baseline_ms !== undefined &&
      cell.baseline_ms > 0
        ? cell.baseline_ms
        : null;
    const autoWarnMs =
      baselineMs !== null
        ? Math.round(Math.max(baselineMs * 2, baselineMs + 15) * 100) / 100
        : fallbackTimeoutWarn;
    const rawOv = target.probe_latency_overrides?.[p.id];
    const overrideMs = typeof rawOv === "number" && rawOv > 0 ? rawOv : null;
    const effectiveWarnMs =
      overrideMs ??
      (target.latency_warn_ms > 0
        ? target.latency_warn_ms
        : cell?.warn_ms && cell.warn_ms > 0
        ? cell.warn_ms
        : autoWarnMs);

    return {
      probeId: p.id,
      probeName: p.name,
      baselineMs,
      autoWarnMs,
      effectiveWarnMs,
      overrideMs,
    };
  });

  const firstWithBase = probeEntries.find((e) => e.baselineMs !== null) ?? probeEntries[0];
  const primaryBaselineMs = firstWithBase?.baselineMs ?? null;
  const primaryAutoWarnMs = firstWithBase?.autoWarnMs ?? fallbackTimeoutWarn;

  const concreteFillMs =
    target.latency_warn_ms > 0
      ? target.latency_warn_ms
      : probeEntries.length === 1
      ? Math.round(probeEntries[0].effectiveWarnMs)
      : probeEntries.length > 1
      ? Math.round(Math.max(...probeEntries.map((e) => e.effectiveWarnMs)))
      : Math.round(fallbackTimeoutWarn);

  const recommendedRuleThresholdMs =
    target.latency_warn_ms > 0
      ? target.latency_warn_ms
      : probeEntries.length === 1
      ? Math.round(probeEntries[0].effectiveWarnMs)
      : 0;

  return {
    probeEntries,
    primaryBaselineMs,
    primaryAutoWarnMs,
    concreteFillMs,
    recommendedRuleThresholdMs,
  };
}

export interface SeriesEvidenceStats {
  bestMs: number | null;
  normalMs: number | null;
  highMs: number | null;
  jitterMs: number | null;
  lossPct: number;
  peakLossPct: number;
  sampleCount: number;
  startTs: number | null;
  endTs: number | null;
}

/**
 * Slices a ProbeSeriesInput strictly to points within [minTs, maxTs] (inclusive).
 * Returns the original series unchanged only if bounds are absent or non-finite.
 * If bounds contain zero samples, returns an empty sliced series rather than leaking out-of-window data.
 */
export function sliceSeriesToBounds(
  series: ProbeSeriesInput,
  bounds?: readonly [number, number] | null
): ProbeSeriesInput {
  if (!bounds || !Number.isFinite(bounds[0]) || !Number.isFinite(bounds[1])) {
    return series;
  }
  const minTs = Math.min(bounds[0], bounds[1]);
  const maxTs = Math.max(bounds[0], bounds[1]);
  const timestamps: number[] = [];
  const min_ms: Array<number | null> = [];
  const p25_ms: Array<number | null> = [];
  const p50_ms: Array<number | null> = [];
  const p75_ms: Array<number | null> = [];
  const p95_ms: Array<number | null> = [];
  const max_ms: Array<number | null> = [];
  const jitter_ms: Array<number | null> = [];
  const loss_pct: number[] = [];

  for (let i = 0; i < series.timestamps.length; i++) {
    const ts = series.timestamps[i];
    if (ts < minTs || ts > maxTs) continue;
    timestamps.push(ts);
    min_ms.push(series.min_ms[i] ?? null);
    p25_ms.push(series.p25_ms[i] ?? null);
    p50_ms.push(series.p50_ms[i] ?? null);
    p75_ms.push(series.p75_ms[i] ?? null);
    p95_ms.push(series.p95_ms[i] ?? null);
    max_ms.push(series.max_ms[i] ?? null);
    jitter_ms.push(series.jitter_ms[i] ?? null);
    loss_pct.push(series.loss_pct[i] ?? 0);
  }

  return {
    ...series,
    timestamps,
    min_ms,
    p25_ms,
    p50_ms,
    p75_ms,
    p95_ms,
    max_ms,
    jitter_ms,
    loss_pct,
  };
}

/** Formats a zoomed [minTs, maxTs] window into a compact duration badge (e.g. "42M ZOOM", "1H 15M ZOOM"). */
export function formatZoomRangeBadge(minTs: number, maxTs: number): string {
  const sec = Math.max(1, Math.round(Math.abs(maxTs - minTs)));
  if (sec < 60) return `${sec}S ZOOM`;
  if (sec < 3600) return `${Math.max(1, Math.round(sec / 60))}M ZOOM`;
  if (sec < 86400) {
    const h = Math.floor(sec / 3600);
    const m = Math.round((sec % 3600) / 60);
    if (m === 60) return `${h + 1}H ZOOM`;
    return m > 0 ? `${h}H ${m}M ZOOM` : `${h}H ZOOM`;
  }
  const d = Math.floor(sec / 86400);
  const h = Math.round((sec % 86400) / 3600);
  if (h === 24) return `${d + 1}D ZOOM`;
  return h > 0 ? `${d}D ${h}H ZOOM` : `${d}D ZOOM`;
}

/**
 * Computes range-based summary statistics across a series (or optional [minTs, maxTs] zoom slice):
 * MIN (best), NORMAL (avg P50), PEAK (max P95 matching top of drawn smoke cloud),
 * JITTER (avg), AVG LOSS, and PEAK LOSS.
 */
export function computeSeriesSummary(
  series: ProbeSeriesInput,
  bounds?: readonly [number, number] | null
): SeriesEvidenceStats {
  const targetSeries = bounds ? sliceSeriesToBounds(series, bounds) : series;
  let bestMs: number | null = null;
  let highMs: number | null = null;
  let p50Sum = 0;
  let p50Cnt = 0;
  let jitSum = 0;
  let jitCnt = 0;
  let lossSum = 0;
  let lossCnt = 0;
  let peakLossPct = 0;

  const len = targetSeries.timestamps.length;
  for (let i = 0; i < len; i++) {
    const minVal = targetSeries.min_ms[i] ?? targetSeries.p50_ms[i] ?? null;
    if (minVal !== null && (bestMs === null || minVal < bestMs)) {
      bestMs = minVal;
    }

    const p50Val = targetSeries.p50_ms[i] ?? null;
    if (p50Val !== null) {
      p50Sum += p50Val;
      p50Cnt++;
    }

    const hiVal = targetSeries.p95_ms[i] ?? targetSeries.max_ms[i] ?? p50Val;
    if (hiVal !== null && (highMs === null || hiVal > highMs)) {
      highMs = hiVal;
    }

    const jVal = targetSeries.jitter_ms[i] ?? null;
    if (jVal !== null) {
      jitSum += jVal;
      jitCnt++;
    }

    const lVal = targetSeries.loss_pct[i];
    if (typeof lVal === "number" && Number.isFinite(lVal)) {
      lossSum += lVal;
      lossCnt++;
      if (lVal > peakLossPct) {
        peakLossPct = lVal;
      }
    }
  }

  const hasFiniteBounds =
    Boolean(bounds) && Number.isFinite(bounds![0]) && Number.isFinite(bounds![1]);
  const fallbackStart = hasFiniteBounds ? Math.round(Math.min(bounds![0], bounds![1])) : null;
  const fallbackEnd = hasFiniteBounds ? Math.round(Math.max(bounds![0], bounds![1])) : null;

  return {
    bestMs,
    normalMs: p50Cnt > 0 ? p50Sum / p50Cnt : null,
    highMs,
    jitterMs: jitCnt > 0 ? jitSum / jitCnt : null,
    lossPct: lossCnt > 0 ? lossSum / lossCnt : 0,
    peakLossPct,
    sampleCount: len,
    startTs: len > 0 ? targetSeries.timestamps[0] : fallbackStart,
    endTs: len > 0 ? targetSeries.timestamps[len - 1] : fallbackEnd,
  };
}

/** Maps a Smoker range preset label (e.g. "5m", "3h", "24h", "Live 5m") to its backend SQL bucket_sec. */
export function rangeKeyToBucketSec(rangeLabel?: string | null): number {
  if (!rangeLabel) return 0;
  const clean = rangeLabel
    .trim()
    .toLowerCase()
    .replace(/^live\s+/, "")
    .replace(/\s+live$/, "");
  switch (clean) {
    case "5m":
      return 1;
    case "15m":
      return 5;
    case "1h":
      return 15;
    case "3h":
      return 30;
    case "6h":
    case "12h":
    case "24h":
      return 60;
    case "3d":
    case "7d":
      return 300;
    case "30d":
      return 3600;
    case "1y":
      return 21600;
    default:
      return 0;
  }
}

/** Computes the median positive step (seconds) between consecutive timestamps in a series. */
export function inferMedianStepSec(timestamps: readonly number[]): number {
  if (!timestamps || timestamps.length < 2) return 0;
  const diffs: number[] = [];
  for (let i = 1; i < timestamps.length; i++) {
    const dt = timestamps[i] - timestamps[i - 1];
    if (Number.isFinite(dt) && dt > 0) {
      diffs.push(dt);
    }
  }
  if (diffs.length === 0) return 0;
  diffs.sort((a, b) => a - b);
  return diffs[Math.floor(diffs.length / 2)];
}

export interface GapThresholdOptions {
  timestamps?: readonly number[];
  bucketSec?: number | null;
  intervalSec?: number | null;
  rangeLabel?: string | null;
}

/**
 * Resolves the time delta (in seconds) beyond which two adjacent timestamps are treated as a
 * probe-offline / missing-data gap rather than a continuous trace:
 *   max(bucketSec * 2.5, intervalSec * 3, 15)
 * Falls back gracefully to rangeLabel bucket width and median observed step when bucketSec is omitted.
 */
export function resolveGapThresholdSec({
  timestamps,
  bucketSec,
  intervalSec,
  rangeLabel,
}: GapThresholdOptions): number {
  const explicitBucket =
    typeof bucketSec === "number" && Number.isFinite(bucketSec) && bucketSec > 0
      ? bucketSec
      : 0;
  const effInterval =
    typeof intervalSec === "number" &&
    Number.isFinite(intervalSec) &&
    intervalSec > 0
      ? intervalSec
      : 0;

  if (explicitBucket > 0) {
    return Math.max(explicitBucket * 2.5, effInterval * 3, 15);
  }

  const labelBucket = rangeKeyToBucketSec(rangeLabel);
  const medianStep = timestamps ? inferMedianStepSec(timestamps) : 0;
  const fallbackStep = Math.max(labelBucket, effInterval, medianStep);
  return Math.max(fallbackStep * 2.5, effInterval * 3, 15);
}
