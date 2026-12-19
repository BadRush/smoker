"use client";

import React, {
  forwardRef,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
} from "react";
import { Camera, Check, Download, Maximize2, RotateCcw } from "lucide-react";
import type uPlot from "uplot";
import { formatAxisTicks24, formatDateSpan24, formatDateTime24 } from "@/lib/date-format";
import { exportSmokeChartPng } from "@/lib/export-chart-png";
import {
  classifySampleSeverity,
  computeChartXBounds,
  computeChartYUpper,
  computeSeriesSummary,
  computeWindowLossSummary,
  formatLoss,
  formatMs,
  getLossAxisSplits,
  rangeKeyToSeconds,
  resolveGapThresholdSec,
  type ProbeSeriesInput,
} from "@/lib/smoke-math";
import { createSmokePlugin } from "./uplotSmokePlugin";

type UPlotCtor = typeof import("uplot");

let uplotLoader: Promise<UPlotCtor> | null = null;

async function getUPlot(): Promise<UPlotCtor> {
  if (!uplotLoader) {
    if (typeof navigator !== "undefined") {
      try {
        new Intl.NumberFormat(navigator.language);
      } catch {
        try {
          Object.defineProperty(navigator, "language", {
            value: "en-US",
            configurable: true,
          });
        } catch {
          // ignore read-only navigator environments
        }
      }
    }
    uplotLoader = import("uplot").then((mod) => {
      const m = mod as unknown as { default?: UPlotCtor };
      return m.default ?? (mod as unknown as UPlotCtor);
    });
  }
  return uplotLoader;
}

export type ExportButtonState = "idle" | "copied" | "downloaded" | "error";

const resetZoomSyncListeners = new Map<string, Set<() => void>>();

export interface SmokeChartPanelHandle {
  exportPng: () => Promise<void>;
  resetZoom: () => void;
}

interface SmokeChartPanelProps {
  series: ProbeSeriesInput;
  syncKey: string;
  compact?: boolean;
  fillHeight?: boolean;
  fixedHeight?: number;
  targetName?: string;
  targetHost?: string;
  rangeLabel?: string;
  windowSec?: number | null;
  fixedBounds?: readonly [number, number] | null;
  rangeVersion?: number;
  loading?: boolean;
  bucketSec?: number | null;
  intervalSec?: number | null;
  baselineMs?: number | null;
  warnMs?: number | null;
  showThresholdMeta?: boolean;
  enableExport?: boolean;
  hideActions?: boolean;
  probeBadgeTestId?: string;
  onZoomClick?: () => void;
  onZoomStateChange?: (isZoomed: boolean) => void;
  onExportStateChange?: (state: ExportButtonState) => void;
}

interface HoverReadout {
  ts: number | null;
  min: number | null;
  p50: number | null;
  p95: number | null;
  jitter: number | null;
  loss: number | null;
}

type HoverState =
  | { kind: "point"; idx: number }
  | { kind: "gap"; ts: number }
  | null;

export const SmokeChartPanel = React.memo(forwardRef<
  SmokeChartPanelHandle,
  SmokeChartPanelProps
>(function SmokeChartPanel(
  {
    series,
    syncKey,
    compact = false,
    fillHeight = false,
    fixedHeight,
    targetName,
    targetHost,
    rangeLabel,
    windowSec,
    fixedBounds,
    rangeVersion = 0,
    loading = false,
    bucketSec,
    intervalSec,
    baselineMs,
    warnMs,
    showThresholdMeta,
    enableExport = true,
    hideActions = false,
    probeBadgeTestId,
    onZoomClick,
    onZoomStateChange,
    onExportStateChange,
  },
  ref
) {
  const [isNarrow, setIsNarrow] = useState<boolean>(() => {
    if (typeof window === "undefined") return false;
    return window.innerWidth > 0 && window.innerWidth < 640;
  });
  const isNarrowRef = useRef(isNarrow);
  isNarrowRef.current = isNarrow;

  const effectiveFillHeight = fillHeight || (fixedHeight !== undefined && fixedHeight > 0);
  const defaultHeight = isNarrow
    ? compact
      ? effectiveFillHeight
        ? 96
        : 162
      : 196
    : compact
    ? effectiveFillHeight
      ? 96
      : 132
    : 210;
  const shouldShowMeta = showThresholdMeta ?? !compact;
  const effectiveWarnMs = warnMs ?? series.warn_ms ?? null;
  const effectiveBaselineMs = baselineMs ?? series.baseline_ms ?? null;
  const effectiveWindowSec = fixedBounds ? null : windowSec ?? rangeKeyToSeconds(rangeLabel);
  const fixedFromSec = fixedBounds ? fixedBounds[0] : null;
  const fixedToSec = fixedBounds ? fixedBounds[1] : null;
  const containerRef = useRef<HTMLDivElement | null>(null);
  const plotRef = useRef<uPlot | null>(null);
  const sizeRef = useRef<{ w: number; h: number }>({ w: 0, h: 0 });
  const seriesRef = useRef<ProbeSeriesInput>(series);
  seriesRef.current = series;
  const warnMsRef = useRef<number | null>(effectiveWarnMs);
  warnMsRef.current = effectiveWarnMs;
  const windowSecRef = useRef<number | null>(effectiveWindowSec);
  windowSecRef.current = effectiveWindowSec;
  const fixedBoundsRef = useRef<readonly [number, number] | null>(
    fixedFromSec !== null && fixedToSec !== null ? [fixedFromSec, fixedToSec] : null
  );
  fixedBoundsRef.current =
    fixedFromSec !== null && fixedToSec !== null ? [fixedFromSec, fixedToSec] : null;
  const onZoomStateChangeRef = useRef(onZoomStateChange);
  onZoomStateChangeRef.current = onZoomStateChange;
  const onExportStateChangeRef = useRef(onExportStateChange);
  onExportStateChangeRef.current = onExportStateChange;

  const [isZoomed, setIsZoomed] = useState(false);
  const [zoomedXRange, setZoomedXRange] = useState<[number, number] | null>(null);
  const isZoomedRef = useRef(false);
  const zoomedXRangeRef = useRef<[number, number] | null>(null);
  const programmaticScaleRef = useRef(false);
  const prevWindowKeyRef = useRef<string>(
    `${
      fixedFromSec !== null && fixedToSec !== null
        ? `fixed:${fixedFromSec}:${fixedToSec}`
        : effectiveWindowSec ?? rangeLabel ?? ""
    }:${rangeVersion}`
  );
  const pointerDownPosRef = useRef<{ x: number; y: number } | null>(null);
  const suppressNextClickRef = useRef(false);

  const latestIdx = useMemo(() => {
    for (let i = series.timestamps.length - 1; i >= 0; i--) {
      if (series.p50_ms[i] !== null || series.loss_pct[i] > 0) return i;
    }
    return series.timestamps.length - 1;
  }, [series]);

  const [hoverState, setHoverState] = useState<HoverState>(null);
  const [exportState, setExportState] = useState<ExportButtonState>("idle");

  const gapThresholdSec = useMemo(
    () =>
      resolveGapThresholdSec({
        timestamps: series.timestamps,
        bucketSec,
        intervalSec,
        rangeLabel,
      }),
    [series.timestamps, bucketSec, intervalSec, rangeLabel]
  );
  const gapThresholdRef = useRef<number>(gapThresholdSec);
  gapThresholdRef.current = gapThresholdSec;

  const getCanonicalBounds = () =>
    computeChartXBounds(
      seriesRef.current.timestamps,
      windowSecRef.current,
      Math.floor(Date.now() / 1000),
      fixedBoundsRef.current
    );

  const updateZoomState = (zoomed: boolean, bounds?: [number, number] | null) => {
    isZoomedRef.current = zoomed;
    zoomedXRangeRef.current = zoomed && bounds ? bounds : null;
    setIsZoomed(zoomed);
    setZoomedXRange(zoomed && bounds ? bounds : null);
    onZoomStateChangeRef.current?.(zoomed);
  };

  const updateExportState = (state: ExportButtonState) => {
    setExportState(state);
    onExportStateChangeRef.current?.(state);
  };

  const displayReadout: HoverReadout = useMemo(() => {
    if (hoverState?.kind === "gap") {
      return {
        ts: hoverState.ts,
        min: null,
        p50: null,
        p95: null,
        jitter: null,
        loss: null,
      };
    }
    const idx =
      hoverState?.kind === "point" && hoverState.idx < series.timestamps.length
        ? hoverState.idx
        : latestIdx;
    if (idx < 0 || idx >= series.timestamps.length) {
      return { ts: null, min: null, p50: null, p95: null, jitter: null, loss: 0 };
    }
    return {
      ts: series.timestamps[idx] ?? null,
      min: series.min_ms[idx] ?? null,
      p50: series.p50_ms[idx] ?? null,
      p95: series.p95_ms[idx] ?? null,
      jitter: series.jitter_ms[idx] ?? null,
      loss: series.loss_pct[idx] ?? 0,
    };
  }, [hoverState, latestIdx, series]);

  const hasData = series.timestamps.length > 0;

  const runProgrammaticScale = useCallback((plot: uPlot, fn: () => void) => {
    programmaticScaleRef.current = true;
    try {
      if (typeof plot.batch === "function") {
        plot.batch(fn);
      } else {
        fn();
      }
    } finally {
      programmaticScaleRef.current = false;
    }
  }, []);

  function resetThisChartZoom() {
    const plot = plotRef.current;
    const bounds = getCanonicalBounds();
    if (!plot || !bounds) return;
    updateZoomState(false);
    runProgrammaticScale(plot, () => {
      plot.setScale?.("x", { min: bounds[0], max: bounds[1] });
    });
  }

  function handleResetZoom() {
    if (!compact) {
      const listeners = resetZoomSyncListeners.get(syncKey);
      if (listeners && listeners.size > 0) {
        listeners.forEach((fn) => fn());
        return;
      }
    }
    resetThisChartZoom();
  }

  const resetThisChartZoomRef = useRef(resetThisChartZoom);
  resetThisChartZoomRef.current = resetThisChartZoom;

  useEffect(() => {
    if (compact) return;
    const listener = () => resetThisChartZoomRef.current();
    let set = resetZoomSyncListeners.get(syncKey);
    if (!set) {
      set = new Set();
      resetZoomSyncListeners.set(syncKey, set);
    }
    set.add(listener);
    return () => {
      set?.delete(listener);
      if (set && set.size === 0) {
        resetZoomSyncListeners.delete(syncKey);
      }
    };
  }, [compact, syncKey]);

  async function handleExportPng() {
    if (!containerRef.current && series.timestamps.length === 0) return;
    try {
      const activeBounds = zoomedXRangeRef.current ?? fixedBoundsRef.current ?? null;
      const outcome = await exportSmokeChartPng({
        chartContainer: containerRef.current,
        series,
        targetName,
        targetHost,
        rangeLabel,
        warnMs: effectiveWarnMs,
        bucketSec,
        intervalSec,
        visibleBounds: activeBounds,
        isZoomed: isZoomedRef.current,
      });
      updateExportState(outcome);
      setTimeout(() => updateExportState("idle"), 2000);
    } catch {
      updateExportState("error");
      setTimeout(() => updateExportState("idle"), 2000);
    }
  }

  useImperativeHandle(ref, () => ({
    exportPng: handleExportPng,
    resetZoom: handleResetZoom,
  }));

  useEffect(() => {
    const el = containerRef.current;
    if (!el || !hasData) {
      if (plotRef.current) {
        plotRef.current.destroy();
        plotRef.current = null;
      }
      sizeRef.current = { w: 0, h: 0 };
      return;
    }

    let cancelled = false;
    let ro: ResizeObserver | null = null;
    let plot: uPlot | null = null;

    void getUPlot().then((UPlot) => {
      if (cancelled || !containerRef.current) return;
      const targetEl = containerRef.current;
      const sync = UPlot.sync(syncKey);

      const narrow = isNarrowRef.current;
      const measureHeight = (rectH?: number) => {
        if (!effectiveFillHeight) return defaultHeight;
        const raw = rectH ?? targetEl.clientHeight;
        return Math.max(72, Math.floor(raw > 20 ? raw : defaultHeight));
      };

      const measuredW = targetEl.clientWidth;
      const initW =
        measuredW > 0
          ? Math.max(180, measuredW)
          : compact
          ? 220
          : 300;
      const initH = measureHeight();
      sizeRef.current = { w: initW, h: initH };

      const useSlimAxes = narrow;
      const xAxisSize = useSlimAxes ? 30 : compact ? 34 : 38;
      const xAxisSpace = useSlimAxes ? 58 : compact ? 52 : 64;
      const yAxisSize = useSlimAxes ? 40 : compact ? 56 : 64;
      const lossAxisSize = useSlimAxes ? 28 : compact ? 36 : 44;
      const axisFont = useSlimAxes
        ? "9.5px JetBrains Mono, monospace"
        : compact
        ? "10px JetBrains Mono, monospace"
        : "11px JetBrains Mono, monospace";

      const opts: uPlot.Options = {
        width: initW,
        height: initH,
        padding: useSlimAxes ? [8, 4, 0, 4] : [10, compact ? 4 : 6, 0, 6],
        legend: { show: false },
        cursor: {
          sync: compact
            ? {
                key: sync.key,
                setSeries: true,
                scales: ["x", null],
                filters: {
                  pub: (type) =>
                    type === "mousemove" ||
                    type === "mouseleave" ||
                    type === "mouseenter",
                  sub: (type) =>
                    type === "mousemove" ||
                    type === "mouseleave" ||
                    type === "mouseenter",
                },
              }
            : {
                key: sync.key,
                setSeries: true,
                scales: ["x", null],
              },
          drag:
            compact && useSlimAxes
              ? { x: false, y: false, dist: 8 }
              : { x: true, y: false, dist: 6 },
          bind: {
            dblclick: () => null,
          },
        },
        scales: {
          x: {
            time: true,
            auto: false,
            range: (_u, min, max) => {
              if (
                min != null &&
                max != null &&
                Number.isFinite(min) &&
                Number.isFinite(max) &&
                max > min
              ) {
                return [min, max];
              }
              const bounds = getCanonicalBounds();
              if (bounds) return bounds;
              return [min, max];
            },
          },
          y: {
            auto: true,
            range: (u, _min, dataMax) => {
              const s = seriesRef.current;
              // uPlot calls scales.y.range BEFORE committing wipScales.x to u.scales.x,
              // whereas u.series[0].idxs already reflects the new visible X slice.
              const idxs = u.series?.[0]?.idxs;
              const idx0 =
                Array.isArray(idxs) && typeof idxs[0] === "number" ? idxs[0] : null;
              const idx1 =
                Array.isArray(idxs) && typeof idxs[1] === "number" ? idxs[1] : null;

              let top = 0;
              let matched = 0;
              if (
                idx0 !== null &&
                idx1 !== null &&
                idx0 >= 0 &&
                idx1 >= idx0 &&
                idx1 < s.timestamps.length
              ) {
                for (let i = idx0; i <= idx1; i++) {
                  const candidate = s.p95_ms[i] ?? s.max_ms[i] ?? s.p50_ms[i] ?? 0;
                  if (candidate > 0) {
                    matched++;
                    if (candidate > top) top = candidate;
                  }
                }
              } else {
                const xMin = u.scales.x?.min;
                const xMax = u.scales.x?.max;
                const hasXWindow =
                  xMin !== undefined &&
                  xMax !== undefined &&
                  Number.isFinite(xMin) &&
                  Number.isFinite(xMax) &&
                  xMax > xMin;
                for (let i = 0; i < s.timestamps.length; i++) {
                  const ts = s.timestamps[i];
                  if (hasXWindow && (ts < xMin || ts > xMax)) continue;
                  const candidate = s.p95_ms[i] ?? s.max_ms[i] ?? s.p50_ms[i] ?? 0;
                  if (candidate > 0) {
                    matched++;
                    if (candidate > top) top = candidate;
                  }
                }
              }
              if (matched === 0) {
                top = dataMax || 10;
                for (let i = 0; i < s.p95_ms.length; i++) {
                  const candidate = s.p95_ms[i] ?? s.max_ms[i] ?? s.p50_ms[i] ?? 0;
                  if (candidate > top) top = candidate;
                }
              }
              const upper = computeChartYUpper(top, warnMsRef.current);
              return [0, Math.max(5, upper * 1.15)];
            },
          },
          loss: {
            auto: false,
            range: () => [0, 100],
          },
        },
        axes: [
          {
            stroke: "#71717a",
            size: xAxisSize,
            gap: useSlimAxes ? 3 : 4,
            space: xAxisSpace,
            grid: { stroke: "rgba(39, 39, 42, 0.7)", width: 1 },
            ticks: { stroke: "#27272a", width: 1, size: 4 },
            font: axisFont,
            values: (_u, splits) => formatAxisTicks24(splits),
          },
          {
            stroke: "#71717a",
            size: yAxisSize,
            gap: useSlimAxes ? 3 : 4,
            grid: { stroke: "rgba(39, 39, 42, 0.7)", width: 1 },
            ticks: { stroke: "#27272a", width: 1, size: 4 },
            font: axisFont,
            values: (_u, vals) =>
              vals.map((v) =>
                useSlimAxes
                  ? v === 0
                    ? "0"
                    : `${v.toFixed(v < 10 ? 1 : 0)}ms`
                  : `${v.toFixed(v < 10 ? 1 : 0)}ms`
              ),
          },
          {
            scale: "loss",
            side: 1,
            stroke: compact || useSlimAxes ? "#71717a" : "#a1a1aa",
            size: lossAxisSize,
            gap: useSlimAxes ? 3 : 4,
            space: compact || useSlimAxes ? 16 : 24,
            incrs: compact || useSlimAxes ? [50, 100] : [25, 50, 100],
            grid: { show: false },
            ticks: { stroke: "#27272a", width: 1, size: 4 },
            font: axisFont,
            splits: () => getLossAxisSplits(compact || useSlimAxes),
            values: (_u, vals) => vals.map((v) => `${v}%`),
          },
        ],
        series: [
          {},
          {
            label: "Normal RTT",
            stroke: "#10B981",
            width: 2,
            spanGaps: false,
            paths: () => null,
            points: { show: false },
          },
        ],
        hooks: {
          setCursor: [
            (u) => {
              const idx = u.cursor.idx;
              if (idx === null || idx === undefined) {
                setHoverState(null);
                return;
              }
              const left = u.cursor.left;
              const tsArr = seriesRef.current.timestamps;
              if (
                typeof left === "number" &&
                left >= 0 &&
                typeof u.posToVal === "function" &&
                idx >= 0 &&
                idx < tsArr.length
              ) {
                const cursorTs = u.posToVal(left, "x");
                if (
                  Number.isFinite(cursorTs) &&
                  Math.abs(cursorTs - tsArr[idx]) > gapThresholdRef.current / 2
                ) {
                  setHoverState({ kind: "gap", ts: Math.round(cursorTs) });
                  return;
                }
              }
              setHoverState({ kind: "point", idx });
            },
          ],
          setScale: [
            (u, key) => {
              if (key !== "x") return;
              if (programmaticScaleRef.current) return;
              const bounds = getCanonicalBounds();
              if (!bounds) return;
              const min = u.scales.x?.min;
              const max = u.scales.x?.max;
              if (min === undefined || max === undefined) return;
              const zoomed = min > bounds[0] + 2 || max < bounds[1] - 2;
              updateZoomState(zoomed, zoomed ? [min, max] : null);
            },
          ],
        },
        plugins: [createSmokePlugin(seriesRef, warnMsRef, !compact, gapThresholdRef)],
      };

      programmaticScaleRef.current = true;
      try {
        plot = new UPlot(
          opts,
          [seriesRef.current.timestamps, seriesRef.current.p50_ms] as unknown as uPlot.AlignedData,
          targetEl
        );
        plotRef.current = plot;
        const initBounds = getCanonicalBounds();
        if (initBounds) {
          const createdPlot = plot;
          if (typeof createdPlot.batch === "function") {
            createdPlot.batch(() => {
              createdPlot.setScale?.("x", { min: initBounds[0], max: initBounds[1] });
            });
          } else {
            createdPlot.setScale?.("x", { min: initBounds[0], max: initBounds[1] });
          }
        }
      } finally {
        programmaticScaleRef.current = false;
      }

      if (typeof ResizeObserver !== "undefined") {
        ro = new ResizeObserver((entries) => {
          for (const entry of entries) {
            const w = Math.floor(entry.contentRect.width);
            const h = measureHeight(entry.contentRect.height);
            if (w > 100) {
              const curNarrow = isNarrowRef.current;
              if (!curNarrow && w < 450) {
                setIsNarrow(true);
                return;
              }
              if (curNarrow && w >= 475) {
                setIsNarrow(false);
                return;
              }
            }
            if (
              w > 100 &&
              plotRef.current &&
              (w !== sizeRef.current.w || h !== sizeRef.current.h)
            ) {
              sizeRef.current = { w, h };
              plotRef.current.setSize({ width: w, height: h });
            }
          }
        });
        ro.observe(targetEl);
      }
    });

    return () => {
      cancelled = true;
      ro?.disconnect();
      if (plot) {
        plot.destroy();
      }
      plotRef.current = null;
      isZoomedRef.current = false;
      zoomedXRangeRef.current = null;
      setIsZoomed(false);
      setZoomedXRange(null);
    };
  }, [hasData, syncKey, defaultHeight, compact, effectiveFillHeight, isNarrow]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onResize = () => {
      const el = containerRef.current;
      const w = el && el.clientWidth > 100 ? el.clientWidth : window.innerWidth;
      if (!isNarrowRef.current && w < 450) {
        setIsNarrow(true);
      } else if (isNarrowRef.current && w >= 640 && (!el || el.clientWidth === 0 || el.clientWidth >= 475)) {
        setIsNarrow(false);
      }
    };
    window.addEventListener("resize", onResize);
    return () => window.removeEventListener("resize", onResize);
  }, []);

  // Touch interaction for detail/zoom charts (!compact):
  // - 1-finger tap or horizontal scrub inspects live POINT readout while preserving vertical scroll
  // - 2-finger pinch zooms the X time axis smoothly and reveals Reset Zoom
  useEffect(() => {
    const el = containerRef.current;
    if (!el || !hasData || compact) return;

    type TouchGesture =
      | { kind: "none" }
      | { kind: "single"; startX: number; startY: number; mode: "pending" | "scrub" | "scroll" }
      | {
          kind: "pinch";
          initDist: number;
          anchorRatio: number;
          initMin: number;
          initMax: number;
          canonMin: number;
          canonMax: number;
        };

    let gesture: TouchGesture = { kind: "none" };

    const getPlotHorizontalBounds = () => {
      const rect = el.getBoundingClientRect();
      const plot = plotRef.current;
      const dpr = typeof window !== "undefined" ? window.devicePixelRatio || 1 : 1;
      const bbox = (plot as unknown as { bbox?: { left?: number; width?: number } })?.bbox;
      if (bbox && typeof bbox.width === "number" && bbox.width > 20) {
        const left = (bbox.left ?? 0) / dpr;
        const width = bbox.width / dpr;
        return { rectLeft: rect.left, plotLeft: left, plotWidth: width };
      }
      const leftPad = isNarrowRef.current ? 44 : 68;
      const rightPad = isNarrowRef.current ? 32 : 48;
      const fallbackW = Math.max(40, (rect.width || sizeRef.current.w || 300) - leftPad - rightPad);
      return { rectLeft: rect.left, plotLeft: leftPad, plotWidth: fallbackW };
    };

    const scrubAtClientX = (clientX: number) => {
      const s = seriesRef.current;
      const ts = s.timestamps;
      if (!ts || ts.length === 0) return;
      const plot = plotRef.current;
      const { rectLeft, plotLeft, plotWidth } = getPlotHorizontalBounds();
      const relX = clientX - rectLeft - plotLeft;
      const clampedRel = Math.max(0, Math.min(plotWidth, relX));
      const ratio = plotWidth > 0 ? clampedRel / plotWidth : 0;

      const xMin = plot?.scales?.x?.min ?? ts[0];
      const xMax = plot?.scales?.x?.max ?? ts[ts.length - 1];
      const targetTs = xMin + ratio * Math.max(1, xMax - xMin);

      // Binary search nearest timestamp index
      let lo = 0;
      let hi = ts.length - 1;
      while (lo < hi) {
        const mid = (lo + hi) >> 1;
        if (ts[mid] < targetTs) lo = mid + 1;
        else hi = mid;
      }
      let bestIdx = lo;
      if (bestIdx > 0 && Math.abs(ts[bestIdx - 1] - targetTs) < Math.abs(ts[bestIdx] - targetTs)) {
        bestIdx = bestIdx - 1;
      }
      if (Math.abs(ts[bestIdx] - targetTs) > gapThresholdRef.current / 2) {
        setHoverState({ kind: "gap", ts: Math.round(targetTs) });
      } else {
        setHoverState({ kind: "point", idx: bestIdx });
      }
      (plot as unknown as { setCursor?: (c: { left: number; top: number }) => void })?.setCursor?.({
        left: clampedRel,
        top: 10,
      });
    };

    const onTouchStart = (e: TouchEvent) => {
      if (e.touches.length === 2) {
        const t0 = e.touches[0];
        const t1 = e.touches[1];
        const dist = Math.hypot(t1.clientX - t0.clientX, t1.clientY - t0.clientY);
        const midClientX = (t0.clientX + t1.clientX) / 2;
        const { rectLeft, plotLeft, plotWidth } = getPlotHorizontalBounds();
        const anchorRatio = Math.max(
          0,
          Math.min(1, (midClientX - rectLeft - plotLeft) / Math.max(1, plotWidth))
        );
        const canon = getCanonicalBounds();
        const plot = plotRef.current;
        const ts = seriesRef.current.timestamps;
        const canonMin = canon ? canon[0] : ts[0] ?? 0;
        const canonMax = canon ? canon[1] : ts[ts.length - 1] ?? canonMin + 60;
        const initMin = plot?.scales?.x?.min ?? canonMin;
        const initMax = plot?.scales?.x?.max ?? canonMax;
        gesture = {
          kind: "pinch",
          initDist: Math.max(12, dist),
          anchorRatio,
          initMin,
          initMax,
          canonMin,
          canonMax,
        };
        return;
      }
      if (e.touches.length === 1) {
        const t = e.touches[0];
        gesture = {
          kind: "single",
          startX: t.clientX,
          startY: t.clientY,
          mode: "pending",
        };
      }
    };

    const onTouchMove = (e: TouchEvent) => {
      if (gesture.kind === "pinch" && e.touches.length === 2) {
        e.preventDefault();
        const plot = plotRef.current;
        if (!plot) return;
        const t0 = e.touches[0];
        const t1 = e.touches[1];
        const curDist = Math.max(
          12,
          Math.hypot(t1.clientX - t0.clientX, t1.clientY - t0.clientY)
        );
        const scaleFactor = gesture.initDist / curDist;
        const initSpan = Math.max(10, gesture.initMax - gesture.initMin);
        const canonSpan = Math.max(10, gesture.canonMax - gesture.canonMin);
        const minSpan = Math.min(canonSpan, Math.max(30, Math.round(canonSpan * 0.04)));
        const nextSpan = Math.max(minSpan, Math.min(canonSpan, initSpan * scaleFactor));
        const anchorTs = gesture.initMin + gesture.anchorRatio * initSpan;
        let nextMin = anchorTs - gesture.anchorRatio * nextSpan;
        let nextMax = nextMin + nextSpan;
        if (nextMin < gesture.canonMin) {
          nextMin = gesture.canonMin;
          nextMax = Math.min(gesture.canonMax, nextMin + nextSpan);
        }
        if (nextMax > gesture.canonMax) {
          nextMax = gesture.canonMax;
          nextMin = Math.max(gesture.canonMin, nextMax - nextSpan);
        }
        const zoomed = nextMin > gesture.canonMin + 2 || nextMax < gesture.canonMax - 2;
        updateZoomState(zoomed, zoomed ? [nextMin, nextMax] : null);
        runProgrammaticScale(plot, () => {
          plot.setScale?.("x", { min: nextMin, max: nextMax });
        });
        return;
      }

      if (gesture.kind === "single" && e.touches.length === 1) {
        const t = e.touches[0];
        const dx = Math.abs(t.clientX - gesture.startX);
        const dy = Math.abs(t.clientY - gesture.startY);
        if (gesture.mode === "pending" && (dx >= 6 || dy >= 6)) {
          gesture.mode = dx >= dy ? "scrub" : "scroll";
        }
        if (gesture.mode === "scrub") {
          e.preventDefault();
          scrubAtClientX(t.clientX);
        }
      }
    };

    const onTouchEnd = (e: TouchEvent) => {
      if (gesture.kind === "single" && gesture.mode === "pending" && e.changedTouches.length > 0) {
        scrubAtClientX(e.changedTouches[0].clientX);
      }
      if (e.touches.length === 0) {
        gesture = { kind: "none" };
      }
    };

    el.addEventListener("touchstart", onTouchStart, { passive: true });
    el.addEventListener("touchmove", onTouchMove, { passive: false });
    el.addEventListener("touchend", onTouchEnd, { passive: true });
    el.addEventListener("touchcancel", onTouchEnd, { passive: true });
    return () => {
      el.removeEventListener("touchstart", onTouchStart);
      el.removeEventListener("touchmove", onTouchMove);
      el.removeEventListener("touchend", onTouchEnd);
      el.removeEventListener("touchcancel", onTouchEnd);
    };
  }, [hasData, compact, runProgrammaticScale]);

  useEffect(() => {
    const plot = plotRef.current;
    const el = containerRef.current;
    if (!plot || !el || !fixedHeight || fixedHeight <= 0) return;
    const rawW = el.clientWidth || sizeRef.current.w;
    const w = rawW > 0 ? Math.max(180, rawW) : compact ? 220 : 300;
    const measuredH = el.clientHeight > 20 ? el.clientHeight : Math.max(72, fixedHeight - 24);
    const h = Math.max(72, Math.floor(measuredH));
    if (w !== sizeRef.current.w || h !== sizeRef.current.h) {
      sizeRef.current = { w, h };
      plot.setSize?.({ width: w, height: h });
    }
  }, [fixedHeight, compact]);

  useEffect(() => {
    const fixedKey =
      fixedFromSec !== null && fixedToSec !== null
        ? `fixed:${fixedFromSec}:${fixedToSec}`
        : null;
    const nextRangeKey = `${fixedKey ?? effectiveWindowSec ?? rangeLabel ?? ""}:${rangeVersion}`;
    const rangeChanged = prevWindowKeyRef.current !== nextRangeKey;
    prevWindowKeyRef.current = nextRangeKey;

    if (rangeChanged) {
      updateZoomState(false);
    }

    const plot = plotRef.current;
    if (plot && series.timestamps.length > 0) {
      const shouldResetScale = rangeChanged || !isZoomedRef.current;
      const targetBounds = shouldResetScale
        ? getCanonicalBounds()
        : zoomedXRangeRef.current;

      // IMPORTANT: Use plot.batch() so uPlot executes _commit() synchronously while
      // programmaticScaleRef is true, and never call plot.redraw() after setScale("x", ...)
      // because uPlot's redraw() re-queues _setScale("x", staleScaleX.min, staleScaleX.max).
      runProgrammaticScale(plot, () => {
        plot.setData(
          [
            series.timestamps,
            series.p50_ms,
          ] as unknown as uPlot.AlignedData,
          false
        );
        if (targetBounds) {
          plot.setScale?.("x", {
            min: targetBounds[0],
            max: targetBounds[1],
          });
        } else {
          plot.redraw?.(false, false);
        }
      });
    }
  }, [
    series,
    effectiveWarnMs,
    effectiveWindowSec,
    rangeLabel,
    fixedFromSec,
    fixedToSec,
    rangeVersion,
    gapThresholdSec,
    runProgrammaticScale,
  ]);

  const zoomWindowLoss = useMemo(() => {
    if (compact || !zoomedXRange) return null;
    const stats = computeWindowLossSummary(
      series.timestamps,
      series.loss_pct,
      zoomedXRange[0],
      zoomedXRange[1]
    );
    return stats.sampleCount > 0 ? stats : null;
  }, [compact, zoomedXRange, series.timestamps, series.loss_pct]);

  const activeWindowBounds = useMemo<[number, number] | null>(() => {
    if (zoomedXRange) return zoomedXRange;
    if (fixedFromSec !== null && fixedToSec !== null) {
      return [fixedFromSec, fixedToSec];
    }
    return null;
  }, [zoomedXRange, fixedFromSec, fixedToSec]);

  const windowSummary = useMemo(
    () => computeSeriesSummary(series, activeWindowBounds),
    [series, activeWindowBounds]
  );

  const isGapHover = hoverState?.kind === "gap";
  const isHovering =
    isGapHover ||
    (hoverState?.kind === "point" &&
      hoverState.idx >= 0 &&
      hoverState.idx < series.timestamps.length);

  const readoutSeverity = classifySampleSeverity({
    p50: !compact && !isHovering ? windowSummary.normalMs : displayReadout.p50,
    p95: !compact && !isHovering ? windowSummary.highMs : displayReadout.p95,
    lossPct:
      !compact && !isHovering
        ? windowSummary.peakLossPct
        : displayReadout.loss ?? 0,
    warnMs: effectiveWarnMs,
  });

  const lossToneClass = (pct: number) =>
    pct >= 50
      ? "text-rose-400 font-semibold"
      : pct > 0
      ? "text-amber-300 font-semibold"
      : "text-emerald-400";

  const peakToneClass = (val: number | null, bold = true) => {
    if (val === null) return "text-zinc-400";
    if (
      effectiveWarnMs !== null &&
      effectiveWarnMs > 0 &&
      val > effectiveWarnMs
    ) {
      return "text-rose-400 font-semibold";
    }
    return bold ? "text-cyan-400 font-semibold" : "text-cyan-400";
  };

  const showTopActionBar =
    !hideActions &&
    Boolean(
      isZoomed ||
        onZoomClick ||
        (enableExport && hasData) ||
        (!compact && (displayReadout.ts || windowSummary.startTs !== null))
    );

  return (
    <section
      aria-label={`Latency smoke chart from ${series.probe_name}`}
      data-testid="smoke-chart-panel"
      style={fixedHeight && fixedHeight > 0 ? { height: fixedHeight } : undefined}
      className={
        fixedHeight && fixedHeight > 0
          ? "group flex shrink-0 min-h-0 flex-col gap-1 overflow-hidden"
          : effectiveFillHeight
          ? "group flex flex-1 min-h-0 flex-col gap-1 overflow-hidden"
          : compact
          ? "group flex flex-col gap-1.5"
          : "group rounded-lg border border-border bg-surface p-2.5 sm:p-4 space-y-2 sm:space-y-2.5"
      }
    >
      {showTopActionBar && (
        <div className="flex shrink-0 items-center justify-between gap-2 min-w-0">
          <div className="flex min-w-0 flex-1 items-center gap-2.5 font-mono text-xs text-zinc-400">
            <span className="truncate">
              {!compact
                ? isHovering && displayReadout.ts
                  ? formatDateTime24(displayReadout.ts)
                  : windowSummary.startTs !== null
                  ? formatDateSpan24(windowSummary.startTs, windowSummary.endTs)
                  : null
                : null}
            </span>
            {zoomWindowLoss && (
              <span
                data-testid="zoom-window-loss"
                className={`inline-flex shrink-0 items-center gap-1 rounded border px-1.5 py-0.5 text-[11px] font-mono tabular-nums ${
                  zoomWindowLoss.peakLossPct > 0
                    ? "border-rose-500/40 bg-rose-500/10 text-rose-300"
                    : "border-border bg-elevated/80 text-zinc-300"
                }`}
              >
                <span>Zoom Loss:</span>
                <span>avg {formatLoss(zoomWindowLoss.avgLossPct)}</span>
                <span>·</span>
                <span>peak {formatLoss(zoomWindowLoss.peakLossPct)}</span>
              </span>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-1">
            {isZoomed && (
              <button
                type="button"
                onClick={handleResetZoom}
                data-testid="reset-zoom-btn"
                title="Reset time zoom to full window"
                aria-label="Reset zoom"
                className="inline-flex items-center gap-1 rounded border border-amber-500/50 bg-amber-500/15 px-1.5 py-0.5 text-[10px] font-mono font-semibold text-amber-300 transition-colors hover:bg-amber-500/25"
              >
                <RotateCcw className="h-3 w-3" aria-hidden="true" />
                {!compact && <span>Reset Zoom</span>}
              </button>
            )}

            {onZoomClick && (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  onZoomClick();
                }}
                data-testid="zoom-chart-btn"
                title="Zoom & inspect target graph"
                aria-label="Zoom graph"
                className="inline-flex items-center gap-1 rounded border border-border bg-elevated/90 px-1.5 py-0.5 text-[10px] font-mono text-zinc-200 transition-colors hover:border-emerald-500/50 hover:text-emerald-300"
              >
                <Maximize2 className="h-3 w-3" aria-hidden="true" />
              </button>
            )}

            {enableExport && hasData && (
              <button
                type="button"
                onClick={(e) => {
                  e.stopPropagation();
                  void handleExportPng();
                }}
                data-testid="copy-chart-png-btn"
                title="Copy evidence graph as PNG (or download on HTTP)"
                aria-label="Copy graph as PNG"
                className="inline-flex items-center gap-1 rounded border border-border bg-elevated/90 px-1.5 py-0.5 text-[10px] font-mono text-zinc-200 transition-colors hover:border-cyan-500/50 hover:text-cyan-300"
              >
                {exportState === "copied" ? (
                  <>
                    <Check className="h-3 w-3 text-emerald-400" aria-hidden="true" />
                    <span className="text-emerald-400">Copied PNG</span>
                  </>
                ) : exportState === "downloaded" ? (
                  <>
                    <Download className="h-3 w-3 text-cyan-400" aria-hidden="true" />
                    <span className="text-cyan-300">Saved PNG</span>
                  </>
                ) : exportState === "error" ? (
                  <span className="text-rose-400">Export err</span>
                ) : (
                  <>
                    <Camera className="h-3 w-3" aria-hidden="true" />
                    {!compact && <span>Copy PNG</span>}
                  </>
                )}
              </button>
            )}
          </div>
        </div>
      )}

      {/* Clean Graph Box (No text or buttons inside graph area) */}
      <div
        className={
          effectiveFillHeight
            ? "flex flex-1 min-h-0 flex-col rounded border border-border/40 bg-canvas/35 px-1 sm:px-1.5 py-0.5 overflow-hidden"
            : compact
            ? "rounded border border-border/50 bg-canvas/40 px-1 sm:px-2 py-0.5 sm:py-1 overflow-hidden"
            : "rounded-md border border-border/60 bg-canvas/40 p-1 sm:p-2 overflow-hidden"
        }
      >
        {series.timestamps.length === 0 ? (
          onZoomClick ? (
            <button
              type="button"
              onClick={onZoomClick}
              data-testid="smoke-chart-empty-zoom"
              style={effectiveFillHeight ? undefined : { height: defaultHeight }}
              className={`${
                effectiveFillHeight ? "flex-1 min-h-[72px]" : ""
              } flex w-full flex-col items-center justify-center rounded border border-dashed border-border bg-canvas/50 px-2 text-center text-xs font-mono text-zinc-400 cursor-zoom-in transition-colors hover:border-emerald-500/40 hover:text-zinc-200`}
            >
              <span>
                {loading
                  ? "Loading telemetry for selected time range..."
                  : fixedBounds
                  ? "No samples in selected time range."
                  : "Waiting for telemetry samples from this probe..."}
              </span>
              <span className="mt-1 inline-flex items-center gap-1 text-[10px] text-emerald-400">
                <Maximize2 className="h-3 w-3" aria-hidden="true" />
                Click to zoom &amp; inspect MTR
              </span>
            </button>
          ) : (
            <div
              data-testid="smoke-chart-empty-state"
              style={effectiveFillHeight ? undefined : { height: defaultHeight }}
              className={
                effectiveFillHeight
                  ? "flex flex-1 min-h-[72px] items-center justify-center rounded border border-dashed border-border bg-canvas/50 text-xs font-mono text-zinc-400"
                  : "flex items-center justify-center rounded border border-dashed border-border bg-canvas/50 text-xs font-mono text-zinc-400"
              }
            >
              {loading
                ? "Loading telemetry for selected time range..."
                : fixedBounds
                ? "No samples in selected time range."
                : "Waiting for telemetry samples from this probe..."}
            </div>
          )
        ) : (
          <div
            ref={containerRef}
            onDoubleClick={handleResetZoom}
            onPointerDown={(e) => {
              if (e.pointerType === "mouse" && e.button !== 0) return;
              suppressNextClickRef.current = false;
              pointerDownPosRef.current = { x: e.clientX ?? 0, y: e.clientY ?? 0 };
            }}
            onMouseDown={(e) => {
              if (e.button !== 0 || pointerDownPosRef.current) return;
              suppressNextClickRef.current = false;
              pointerDownPosRef.current = { x: e.clientX, y: e.clientY };
            }}
            onPointerCancel={() => {
              pointerDownPosRef.current = null;
              suppressNextClickRef.current = false;
            }}
            onPointerUp={(e) => {
              const start = pointerDownPosRef.current;
              pointerDownPosRef.current = null;
              if (!start) return;
              const dx = Math.abs((e.clientX ?? 0) - start.x);
              const dy = Math.abs((e.clientY ?? 0) - start.y);
              if (dx >= 8 || dy >= 8) {
                suppressNextClickRef.current = true;
              }
            }}
            onMouseUp={(e) => {
              const start = pointerDownPosRef.current;
              if (!start) return;
              pointerDownPosRef.current = null;
              const dx = Math.abs(e.clientX - start.x);
              const dy = Math.abs(e.clientY - start.y);
              if (dx >= 8 || dy >= 8) {
                suppressNextClickRef.current = true;
              }
            }}
            onClick={() => {
              if (suppressNextClickRef.current) {
                suppressNextClickRef.current = false;
                return;
              }
              onZoomClick?.();
            }}
            style={effectiveFillHeight ? undefined : { minHeight: defaultHeight }}
            className={`touch-pan-y ${
              effectiveFillHeight ? "flex-1 min-h-[72px] w-full overflow-hidden" : "w-full"
            } ${onZoomClick ? "cursor-zoom-in" : "cursor-crosshair"}`}
          />
        )}
      </div>

      {/* Bottom Footer: Compact 1-row card footer OR structured 2-tier live panel footer */}
      {compact ? (
        <div className="flex shrink-0 flex-col gap-1 sm:h-[18px] sm:flex-row sm:items-center sm:justify-between sm:gap-2 border-t border-border/50 pt-1 sm:pt-0.5 text-[11px] font-mono tabular-nums min-w-0">
          <div className="min-w-0 flex-1 truncate text-zinc-400">
            <span
              data-testid={probeBadgeTestId}
              className="font-medium text-zinc-300"
            >
              {series.probe_name}
            </span>
            {series.location_label ? ` · ${series.location_label}` : ""}
          </div>

          <div className="flex min-w-0 shrink-0 items-center justify-between sm:justify-end gap-2 overflow-hidden whitespace-nowrap">
            <div title="Typical median latency (50th percentile)">
              <span className="text-zinc-400 mr-1 cursor-help">NORMAL</span>
              <span
                className={
                  readoutSeverity === "critical"
                    ? "text-rose-400 font-semibold"
                    : readoutSeverity === "warn"
                    ? "text-amber-400 font-semibold"
                    : "text-emerald-400 font-semibold"
                }
              >
                {formatMs(displayReadout.p50)}
              </span>
            </div>
            {shouldShowMeta && effectiveBaselineMs !== null && (
              <div title="Learned best-path baseline RTT from this probe">
                <span className="text-zinc-400 mr-1 cursor-help">BASE</span>
                <span className="text-zinc-200">{formatMs(effectiveBaselineMs)}</span>
              </div>
            )}
            {shouldShowMeta && effectiveWarnMs !== null && (
              <div title="Latency threshold for this probe">
                <span className="text-zinc-400 mr-1 cursor-help">THRESHOLD</span>
                <span className="text-amber-300">{formatMs(effectiveWarnMs)}</span>
              </div>
            )}
            <div title="High-water latency (95th percentile, excl. top 5% spikes)">
              <span className="text-zinc-400 mr-1 cursor-help">HIGH</span>
              <span className={peakToneClass(displayReadout.p95, false)}>
                {formatMs(displayReadout.p95)}
              </span>
            </div>
            <div title="Packet loss percentage">
              <span className="text-zinc-400 mr-1 cursor-help">LOSS</span>
              <span
                className={
                  displayReadout.loss === null
                    ? "text-zinc-400"
                    : displayReadout.loss > 0
                    ? "text-rose-400 font-semibold"
                    : "text-zinc-300"
                }
              >
                {displayReadout.loss === null ? "—" : formatLoss(displayReadout.loss)}
              </span>
            </div>
          </div>
        </div>
      ) : (
        <div className="space-y-2 pt-0.5 font-mono tabular-nums min-w-0">
          {/* Tier 1: Structured KPI summary bar matching PNG evidence rhythm */}
          <div
            data-testid="chart-summary-readouts"
            className={`grid gap-x-3 gap-y-2 rounded-md border border-border/60 bg-canvas/55 px-3 py-2 ${
              isHovering ? "grid-cols-3 sm:grid-cols-5" : "grid-cols-3 sm:grid-cols-6"
            }`}
          >
            {isHovering ? (
              <>
                <div
                  title="Minimum RTT in hovered bucket"
                  className="flex flex-col gap-0.5"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    MIN
                  </span>
                  <span className="text-xs font-semibold text-zinc-200">
                    {formatMs(displayReadout.min)}
                  </span>
                </div>
                <div
                  title="Median latency (P50) in hovered bucket"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    NORMAL
                  </span>
                  <span
                    className={`text-xs font-semibold ${
                      isGapHover
                        ? "text-zinc-400"
                        : readoutSeverity === "critical"
                        ? "text-rose-400"
                        : readoutSeverity === "warn"
                        ? "text-amber-400"
                        : "text-emerald-400"
                    }`}
                  >
                    {formatMs(displayReadout.p50)}
                  </span>
                </div>
                <div
                  title="95th percentile RTT in hovered bucket"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    HIGH
                  </span>
                  <span
                    className={`text-xs ${
                      isGapHover
                        ? "text-zinc-400 font-semibold"
                        : peakToneClass(displayReadout.p95)
                    }`}
                  >
                    {formatMs(displayReadout.p95)}
                  </span>
                </div>
                <div
                  title="Jitter in hovered bucket"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    JITTER
                  </span>
                  <span className="text-xs font-semibold text-zinc-300">
                    {formatMs(displayReadout.jitter)}
                  </span>
                </div>
                <div
                  title="Packet loss in hovered bucket"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    LOSS
                  </span>
                  <span
                    className={`text-xs font-semibold ${
                      displayReadout.loss === null
                        ? "text-zinc-400"
                        : lossToneClass(displayReadout.loss)
                    }`}
                  >
                    {displayReadout.loss === null ? "—" : formatLoss(displayReadout.loss)}
                  </span>
                </div>
              </>
            ) : (
              <>
                <div
                  title="Best (minimum) observed RTT across active window"
                  className="flex flex-col gap-0.5"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    MIN
                  </span>
                  <span className="text-xs font-semibold text-zinc-200">
                    {formatMs(windowSummary.bestMs)}
                  </span>
                </div>
                <div
                  title="Average typical latency (P50) across active window"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    NORMAL
                  </span>
                  <span
                    className={`text-xs font-semibold ${
                      readoutSeverity === "critical"
                        ? "text-rose-400"
                        : readoutSeverity === "warn"
                        ? "text-amber-400"
                        : "text-emerald-400"
                    }`}
                  >
                    {formatMs(windowSummary.normalMs)}
                  </span>
                </div>
                <div
                  title="Peak P95 latency across active window (matches top of smoke band)"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    PEAK
                  </span>
                  <span className={`text-xs ${peakToneClass(windowSummary.highMs)}`}>
                    {formatMs(windowSummary.highMs)}
                  </span>
                </div>
                <div
                  title="Average jitter across active window"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    JITTER
                  </span>
                  <span className="text-xs font-semibold text-zinc-300">
                    {formatMs(windowSummary.jitterMs)}
                  </span>
                </div>
                <div
                  title="Average packet loss across active window"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    AVG LOSS
                  </span>
                  <span
                    className={`text-xs font-semibold ${
                      windowSummary.sampleCount > 0
                        ? lossToneClass(windowSummary.lossPct)
                        : "text-zinc-400"
                    }`}
                  >
                    {windowSummary.sampleCount > 0
                      ? formatLoss(windowSummary.lossPct)
                      : "—"}
                  </span>
                </div>
                <div
                  title="Maximum peak packet loss burst across active window"
                  className="flex flex-col gap-0.5 sm:border-l sm:border-border/50 sm:pl-3"
                >
                  <span className="text-[10px] uppercase tracking-wider text-zinc-400 cursor-help">
                    PEAK LOSS
                  </span>
                  <span
                    className={`text-xs font-semibold ${
                      windowSummary.sampleCount > 0
                        ? lossToneClass(windowSummary.peakLossPct)
                        : "text-zinc-400"
                    }`}
                  >
                    {windowSummary.sampleCount > 0
                      ? formatLoss(windowSummary.peakLossPct)
                      : "—"}
                  </span>
                </div>
              </>
            )}
          </div>

          {/* Tier 2: Calm 1-line probe & threshold metadata row (no RANGE badge) */}
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1 px-0.5 text-xs text-zinc-400 min-w-0">
            <div className="min-w-0 flex-1 truncate">
              <span
                data-testid={probeBadgeTestId}
                className="font-semibold text-zinc-200"
              >
                {series.probe_name}
              </span>
              {series.location_label ? ` · ${series.location_label}` : ""}
            </div>

            {(shouldShowMeta &&
              (effectiveBaselineMs !== null || effectiveWarnMs !== null)) ||
            isHovering ||
            isZoomed ? (
              <div className="flex shrink-0 flex-wrap items-center gap-2">
                {shouldShowMeta && effectiveBaselineMs !== null && (
                  <span
                    title="Learned best-path baseline RTT from this probe"
                    className="cursor-help"
                  >
                    Base{" "}
                    <span className="text-zinc-200">
                      {formatMs(effectiveBaselineMs)}
                    </span>
                  </span>
                )}
                {shouldShowMeta &&
                  effectiveBaselineMs !== null &&
                  effectiveWarnMs !== null && (
                    <span className="text-zinc-600" aria-hidden="true">
                      ·
                    </span>
                  )}
                {shouldShowMeta && effectiveWarnMs !== null && (
                  <span
                    title="Latency threshold for this probe"
                    className="cursor-help"
                  >
                    Threshold{" "}
                    <span className="text-amber-300">
                      {formatMs(effectiveWarnMs)}
                    </span>
                  </span>
                )}
                {isHovering ? (
                  <button
                    type="button"
                    data-testid="chart-readout-mode"
                    onClick={() => setHoverState(null)}
                    title="Tap to clear point inspection"
                    className={`cursor-pointer rounded border px-1.5 py-0 text-[10px] font-mono font-semibold ${
                      isGapHover
                        ? "border-zinc-600 bg-zinc-800/80 text-zinc-300"
                        : "border-cyan-500/40 bg-cyan-500/15 text-cyan-300"
                    }`}
                  >
                    {isGapHover ? "NO DATA" : "POINT"}
                  </button>
                ) : isZoomed ? (
                  <button
                    type="button"
                    disabled
                    data-testid="chart-readout-mode"
                    className="cursor-default rounded border border-amber-500/45 bg-amber-500/15 px-1.5 py-0 text-[10px] font-mono font-semibold text-amber-300"
                  >
                    ZOOM
                  </button>
                ) : null}
              </div>
            ) : null}
          </div>
        </div>
      )}
    </section>
  );
}));
