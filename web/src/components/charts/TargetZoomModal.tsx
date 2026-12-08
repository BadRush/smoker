"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { ArrowUpRight, Check, Link2, Play, Route, X } from "lucide-react";
import { SmokeChartPanel } from "@/components/charts/SmokeChartPanel";
import { TimeRangePicker } from "@/components/charts/TimeRangePicker";
import { MtrSnapshotsPanel } from "@/components/mtr/MtrSnapshotsPanel";
import {
  apiRequest,
  type BatchSeriesResponse,
  type MatrixCell,
  type MTRSnapshot,
  type ProbeSeries,
  type Target,
  type TargetSeriesResponse,
} from "@/lib/api";
import { copyTextToClipboard, createTargetShareUrl } from "@/lib/share-link";
import {
  formatMs,
  mergeProbeSeriesWithCell,
  rangeKeyToSeconds,
  resolveEffectiveWarnMs,
  statusVisuals,
  type CellStatus,
  type ProbeSeriesInput,
} from "@/lib/smoke-math";
import { type CustomTimeWindow, type TvRange } from "@/lib/tv-config";
import { useLiveSocket, type LiveEventMessage } from "@/lib/useLiveSocket";
import { useViewport } from "@/lib/useViewport";

interface TargetZoomModalProps {
  mode: "tv" | "dashboard";
  isAdmin?: boolean;
  canRunMtr?: boolean;
  target: Target;
  groupName?: string | null;
  cells: MatrixCell[];
  probeMap: Map<string, string>;
  initialRange?: TvRange;
  initialCustomWindow?: CustomTimeWindow | null;
  fallbackSeries?: ProbeSeries[];
  onClose: () => void;
}

/**
 * Shared multi-probe zoom modal supporting both public TV endpoints and authenticated dashboard endpoints.
 */
export function TargetZoomModal({
  mode,
  isAdmin = false,
  canRunMtr: canRunMtrProp,
  target,
  groupName,
  cells,
  probeMap,
  initialRange = "3h",
  initialCustomWindow = null,
  fallbackSeries = [],
  onClose,
}: TargetZoomModalProps) {
  const { isMobile } = useViewport();
  const canRunMtr =
    canRunMtrProp !== undefined
      ? canRunMtrProp
      : mode === "dashboard" || Boolean(isAdmin);
  const canShareLink =
    canRunMtrProp !== undefined
      ? canRunMtrProp
      : mode === "dashboard" || Boolean(isAdmin);
  const [zoomRange, setZoomRange] = useState<TvRange>(initialRange);
  const [customWindow, setCustomWindow] = useState<CustomTimeWindow | null>(
    initialCustomWindow
  );
  const [rangeVersion, setRangeVersion] = useState<number>(0);
  const [zoomProbeFilter, setZoomProbeFilter] = useState<string>("");
  const [zoomSeries, setZoomSeries] = useState<ProbeSeries[]>([]);
  const [zoomBucketSec, setZoomBucketSec] = useState<number | null>(null);
  const [zoomMtrSnaps, setZoomMtrSnaps] = useState<MTRSnapshot[]>([]);
  const [shareState, setShareState] = useState<"idle" | "copying" | "copied" | "error">("idle");
  const [zoomLoading, setZoomLoading] = useState<boolean>(true);
  const [hasLoadedSeries, setHasLoadedSeries] = useState<boolean>(false);
  const [runningMtr, setRunningMtr] = useState<boolean>(false);
  const [mtrErr, setMtrErr] = useState<string | null>(null);

  useEffect(() => {
    setZoomProbeFilter("");
    setHasLoadedSeries(false);
  }, [target.id]);

  useEffect(() => {
    let cancelled = false;
    setZoomLoading(true);
    const rangeQuery = customWindow
      ? `from=${customWindow.fromSec}&to=${customWindow.toSec}`
      : `range=${zoomRange}`;
    const seriesPromise =
      mode === "tv"
        ? apiRequest<BatchSeriesResponse>(
            `/api/tv/series?${rangeQuery}&ids=${encodeURIComponent(target.id)}`
          )
            .then((res) => ({
              series: res.targets[target.id] ?? [],
              bucketSec: typeof res.bucket_sec === "number" ? res.bucket_sec : null,
            }))
            .catch(() => ({ series: [] as ProbeSeries[], bucketSec: null }))
        : apiRequest<TargetSeriesResponse>(
            `/api/targets/${encodeURIComponent(target.id)}/series?${rangeQuery}`
          )
            .then((res) => ({
              series: res.series ?? [],
              bucketSec: typeof res.bucket_sec === "number" ? res.bucket_sec : null,
            }))
            .catch(() => ({ series: [] as ProbeSeries[], bucketSec: null }));

    const mtrUrl =
      mode === "tv"
        ? `/api/tv/targets/${encodeURIComponent(target.id)}/mtr?limit=10`
        : `/api/targets/${encodeURIComponent(target.id)}/mtr?limit=10`;

    const mtrPromise = apiRequest<MTRSnapshot[]>(mtrUrl).catch(() => []);

    void Promise.all([seriesPromise, mtrPromise]).then(([serPayload, mtrList]) => {
      if (cancelled) return;
      setZoomSeries(Array.isArray(serPayload.series) ? serPayload.series : []);
      setZoomBucketSec(serPayload.bucketSec);
      setZoomMtrSnaps(Array.isArray(mtrList) ? mtrList : []);
      setHasLoadedSeries(true);
      setZoomLoading(false);
    });

    return () => {
      cancelled = true;
    };
  }, [mode, target.id, zoomRange, customWindow, rangeVersion]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        onClose();
      }
    };
    window.addEventListener("keydown", onKeyDown, true);
    return () => window.removeEventListener("keydown", onKeyDown, true);
  }, [onClose]);

  const targetCells = useMemo(
    () => cells.filter((c) => c.target_id === target.id),
    [cells, target.id]
  );

  const mergedList = useMemo(() => {
    const isHistorical = Boolean(customWindow);
    const canUseFallback =
      !hasLoadedSeries &&
      !isHistorical &&
      zoomRange === initialRange &&
      fallbackSeries.length > 0;
    const rawList =
      zoomSeries.length > 0 || isHistorical || !canUseFallback
        ? zoomSeries
        : fallbackSeries;
    const rawByProbe = new Map(rawList.map((s) => [s.probe_id, s]));
    const items: Array<{ cell: MatrixCell; series: ProbeSeriesInput }> = targetCells.map(
      (cell) => ({
        cell,
        series: mergeProbeSeriesWithCell(
          rawByProbe.get(cell.probe_id),
          cell,
          probeMap.get(cell.probe_id) ?? "Probe",
          zoomRange,
          isHistorical
        ),
      })
    );

    // Include any series whose probe has not reported a matrix cell yet
    const seenProbes = new Set(targetCells.map((c) => c.probe_id));
    for (const s of rawList) {
      if (seenProbes.has(s.probe_id)) continue;
      items.push({
        cell: {
          target_id: target.id,
          probe_id: s.probe_id,
          p50_ms: s.p50_ms[s.p50_ms.length - 1] ?? null,
          p95_ms: s.p95_ms[s.p95_ms.length - 1] ?? null,
          baseline_ms: s.baseline_ms ?? null,
          warn_ms: s.warn_ms ?? null,
          jitter_ms: s.jitter_ms[s.jitter_ms.length - 1] ?? 0,
          loss_pct: s.loss_pct[s.loss_pct.length - 1] ?? 0,
          sample_count: s.timestamps.length,
          status: "unknown",
          sparkline: [],
        },
        series: s,
      });
    }
    return items;
  }, [
    zoomSeries,
    fallbackSeries,
    hasLoadedSeries,
    initialRange,
    targetCells,
    probeMap,
    zoomRange,
    customWindow,
    target.id,
  ]);

  const visibleProbes = useMemo(
    () =>
      zoomProbeFilter
        ? mergedList.filter((m) => m.cell.probe_id === zoomProbeFilter)
        : mergedList,
    [mergedList, zoomProbeFilter]
  );

  const handleCopyShareLink = useCallback(async () => {
    setShareState("copying");
    try {
      const { url } = await createTargetShareUrl(target.id, customWindow);
      await copyTextToClipboard(url);
      setShareState("copied");
      setTimeout(() => setShareState("idle"), 2000);
    } catch {
      setShareState("error");
      setTimeout(() => setShareState("idle"), 2500);
    }
  }, [target.id, customWindow]);

  const mtrProbes = useMemo(
    () =>
      mergedList.length > 0
        ? mergedList.map(({ cell, series }) => ({
            id: cell.probe_id,
            name: series.probe_name,
          }))
        : Array.from(probeMap.entries()).map(([id, name]) => ({ id, name })),
    [mergedList, probeMap]
  );

  const mtrTimersRef = useRef<ReturnType<typeof setTimeout>[]>([]);
  const mtrSectionRef = useRef<HTMLDivElement | null>(null);

  const clearMtrTimers = useCallback(() => {
    for (const timer of mtrTimersRef.current) {
      clearTimeout(timer);
    }
    mtrTimersRef.current = [];
  }, []);

  useEffect(() => {
    return () => clearMtrTimers();
  }, [clearMtrTimers]);

  const handleLiveMtrEvent = useCallback(
    (ev: LiveEventMessage) => {
      if (ev.type !== "mtr_ready") return;
      const raw = ev.data as
        | (MTRSnapshot & { error?: string })
        | { target_id?: string; probe_name?: string; error?: string };
      if (!raw || raw.target_id !== target.id) return;
      clearMtrTimers();
      setRunningMtr(false);
      if ("error" in raw && raw.error) {
        const who = raw.probe_name ? `${raw.probe_name}: ` : "";
        setMtrErr(`${who}${raw.error}`);
        return;
      }
      if ("hops" in raw && Array.isArray(raw.hops)) {
        setMtrErr(null);
        setZoomMtrSnaps((prev) =>
          [raw as MTRSnapshot, ...prev.filter((s) => s.id !== raw.id)].slice(0, 15)
        );
      }
    },
    [target.id, clearMtrTimers]
  );

  useLiveSocket(
    [`target:${target.id}`],
    handleLiveMtrEvent,
    mode === "tv" ? { scope: "tv" } : undefined
  );

  async function handleRunMtr(probeId?: string, scrollToMtr = false) {
    clearMtrTimers();
    setRunningMtr(true);
    setMtrErr(null);
    if (scrollToMtr) {
      setTimeout(() => {
        mtrSectionRef.current?.scrollIntoView?.({ behavior: "smooth", block: "start" });
      }, 60);
    }
    const triggeredAtMs = Date.now();
    const runUrl =
      mode === "tv"
        ? `/api/tv/targets/${encodeURIComponent(target.id)}/mtr/run`
        : `/api/targets/${encodeURIComponent(target.id)}/mtr/run`;
    const listUrl =
      mode === "tv"
        ? `/api/tv/targets/${encodeURIComponent(target.id)}/mtr?limit=10`
        : `/api/targets/${encodeURIComponent(target.id)}/mtr?limit=10`;

    try {
      const resp = await apiRequest<{ request_ids?: string[] }>(runUrl, {
        method: "POST",
        body: JSON.stringify(probeId ? { probe_id: probeId } : {}),
      });
      if (resp && Array.isArray(resp.request_ids) && resp.request_ids.length === 0) {
        setRunningMtr(false);
        setMtrErr("No online probes available to execute MTR.");
        return;
      }

      const delays = [2500, 5000, 8500, 12500];
      delays.forEach((delay, idx) => {
        const timer = setTimeout(async () => {
          try {
            const latest = await apiRequest<MTRSnapshot[]>(listUrl);
            if (Array.isArray(latest)) {
              setZoomMtrSnaps(latest);
              const arrived = latest.some(
                (s) => new Date(s.captured_at).getTime() >= triggeredAtMs - 2000
              );
              if (arrived) {
                clearMtrTimers();
                setRunningMtr(false);
                return;
              }
            }
          } catch {
            // Keep polling until final fallback tick
          }
          if (idx === delays.length - 1) {
            setRunningMtr(false);
          }
        }, delay);
        mtrTimersRef.current.push(timer);
      });
    } catch (err) {
      setMtrErr(err instanceof Error ? err.message : "Failed to trigger MTR");
      setRunningMtr(false);
    }
  }

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-labelledby="tv-zoom-modal-title"
      data-testid="tv-zoom-modal"
      onClick={onClose}
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/80 p-0 sm:p-6"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="flex h-[100dvh] sm:h-full sm:max-h-[92vh] w-full max-w-6xl flex-col rounded-none sm:rounded-xl border-0 sm:border border-border bg-surface shadow-2xl overflow-hidden pb-safe sm:pb-0"
      >
        <div className="flex shrink-0 flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between sm:gap-3 border-b border-border bg-elevated/60 px-3 py-2.5 sm:px-4 sm:py-3">
          <div className="flex items-start justify-between gap-2 min-w-0 sm:block">
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
                <h2 id="tv-zoom-modal-title" className="truncate text-sm sm:text-base font-bold text-zinc-100">
                  {target.name}
                </h2>
                <span className="rounded border border-border bg-canvas px-1.5 sm:px-2 py-0.5 text-[10px] sm:text-[11px] font-mono uppercase text-emerald-400">
                  {target.probe_type}
                </span>
                {groupName ? (
                  <span className="hidden sm:inline-flex rounded border border-border bg-canvas px-2 py-0.5 text-[11px] font-mono text-zinc-300">
                    {groupName}
                  </span>
                ) : (
                  <span className="hidden sm:inline-flex rounded border border-border bg-canvas px-2 py-0.5 text-[11px] font-mono text-zinc-400">
                    Ungrouped
                  </span>
                )}
              </div>
              <p className="mt-0.5 truncate font-mono text-[11px] sm:text-xs text-zinc-400">
                {target.host} · Poll {target.interval_sec}s
                <span className="hidden sm:inline">
                  {" "}· Drag horizontally on any graph to zoom time window
                </span>
              </p>
            </div>

            {isMobile && (
              <button
                type="button"
                data-testid="tv-zoom-close-btn"
                aria-label="Close zoom modal"
                onClick={onClose}
                className="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md border border-border bg-canvas text-zinc-200 hover:border-zinc-500 hover:text-white"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            )}
          </div>

          <div className="flex items-center gap-1.5 sm:flex-wrap sm:gap-2 overflow-x-auto sm:overflow-visible pb-0.5 sm:pb-0">
            <TimeRangePicker
              value={zoomRange}
              customWindow={customWindow}
              loading={zoomLoading}
              onSelectPreset={(r) => {
                setCustomWindow(null);
                setZoomRange(r as TvRange);
                setRangeVersion((v) => v + 1);
              }}
              onApplyCustom={(win) => {
                setCustomWindow(win);
                setRangeVersion((v) => v + 1);
              }}
              ariaLabel="Zoom modal time range"
              testId="tv-zoom-range-selector"
            />

            {canRunMtr && (
              <button
                type="button"
                data-testid="tv-zoom-run-mtr-btn"
                disabled={runningMtr}
                aria-busy={runningMtr}
                onClick={() => void handleRunMtr(zoomProbeFilter || undefined, true)}
                title="Run live hop-by-hop MTR diagnostic and scroll to MTR table"
                className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-cyan-500/50 bg-cyan-500/15 px-2.5 py-1.5 text-xs font-mono font-semibold text-cyan-300 hover:bg-cyan-500/25 disabled:opacity-60 transition-colors whitespace-nowrap"
              >
                <Route className="h-3.5 w-3.5" aria-hidden="true" />
                <Play className="h-3 w-3" aria-hidden="true" />
                <span>{runningMtr ? "Running MTR..." : "Run MTR"}</span>
              </button>
            )}

            {canShareLink && (
              <button
                type="button"
                data-testid="zoom-share-link-btn"
                disabled={shareState === "copying"}
                onClick={() => void handleCopyShareLink()}
                title="Generate and copy an isolated read-only share link for this target"
                className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-emerald-500/45 bg-emerald-500/10 px-2.5 py-1.5 text-xs font-mono font-semibold text-emerald-300 hover:bg-emerald-500/20 disabled:opacity-60 transition-colors whitespace-nowrap"
              >
                {shareState === "copied" ? (
                  <Check className="h-3.5 w-3.5" aria-hidden="true" />
                ) : (
                  <Link2 className="h-3.5 w-3.5" aria-hidden="true" />
                )}
                <span>
                  {shareState === "copied"
                    ? "Link Copied"
                    : shareState === "error"
                    ? "Share Failed"
                    : shareState === "copying"
                    ? "Sharing..."
                    : "Share Link"}
                </span>
              </button>
            )}

            {mode === "dashboard" && (
              <Link
                href={
                  customWindow
                    ? `/targets/${target.id}?from=${customWindow.fromSec}&to=${customWindow.toSec}`
                    : `/targets/${target.id}?range=${zoomRange}`
                }
                className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-emerald-400 hover:border-emerald-500/60 whitespace-nowrap"
              >
                <span>Full Detail</span>
                <ArrowUpRight className="h-3.5 w-3.5" aria-hidden="true" />
              </Link>
            )}

            {!isMobile && (
              <button
                type="button"
                data-testid="tv-zoom-close-btn"
                aria-label="Close zoom modal"
                onClick={onClose}
                className="inline-flex items-center gap-1 rounded-md border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-zinc-200 hover:border-zinc-500 hover:text-white"
              >
                <X className="h-4 w-4" aria-hidden="true" />
                <span>Close</span>
              </button>
            )}
          </div>
        </div>

        {mergedList.length > 1 && (
          <div className="flex shrink-0 items-center gap-1.5 overflow-x-auto sm:flex-wrap border-b border-border bg-canvas/50 px-3 sm:px-4 py-1.5 sm:py-2">
            <button
              type="button"
              aria-pressed={zoomProbeFilter === ""}
              onClick={() => setZoomProbeFilter("")}
              className={`rounded border px-2.5 py-1 text-xs font-mono ${
                zoomProbeFilter === ""
                  ? "border-emerald-500/60 bg-emerald-500/15 font-semibold text-emerald-200"
                  : "border-border bg-elevated text-zinc-300"
              }`}
            >
              All Probes ({mergedList.length})
            </button>
            {mergedList.map(({ cell }) => {
              const pName = probeMap.get(cell.probe_id) ?? "Probe";
              const cVis = statusVisuals((cell.status as CellStatus) || "unknown");
              const active = zoomProbeFilter === cell.probe_id;
              return (
                <button
                  key={cell.probe_id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setZoomProbeFilter(cell.probe_id)}
                  className={`inline-flex items-center gap-1.5 rounded border px-2.5 py-1 text-xs font-mono ${
                    active
                      ? "border-emerald-500/60 bg-emerald-500/15 font-semibold text-emerald-200"
                      : "border-border bg-elevated text-zinc-300"
                  }`}
                >
                  <span className={`h-2 w-2 rounded-full ${cVis.dotClass}`} />
                  <span>{pName}</span>
                  <span className="text-zinc-400">
                    {cell.status === "down" ? "DOWN" : formatMs(cell.p50_ms)}
                  </span>
                </button>
              );
            })}
          </div>
        )}

        <div className="min-h-0 flex-1 overflow-y-auto p-2 sm:p-4 space-y-3 sm:space-y-4">
          {zoomLoading && !hasLoadedSeries && zoomSeries.length === 0 ? (
            <div className="flex h-48 items-center justify-center rounded-lg border border-dashed border-border bg-canvas/40 text-xs font-mono text-zinc-400">
              Loading high-resolution telemetry for {target.name}...
            </div>
          ) : visibleProbes.length === 0 ? (
            <div className="flex h-48 items-center justify-center rounded-lg border border-dashed border-border bg-canvas/40 text-xs font-mono text-zinc-400">
              No probes reporting telemetry for this target yet.
            </div>
          ) : (
            visibleProbes.map(({ cell, series }) => (
              <SmokeChartPanel
                key={cell.probe_id}
                series={series}
                syncKey={`zoom-modal-${target.id}`}
                targetName={target.name}
                targetHost={target.host}
                rangeLabel={customWindow ? "CUSTOM" : zoomRange}
                windowSec={customWindow ? null : rangeKeyToSeconds(zoomRange)}
                fixedBounds={
                  customWindow
                    ? [customWindow.fromSec, customWindow.toSec]
                    : null
                }
                rangeVersion={rangeVersion}
                loading={zoomLoading}
                bucketSec={zoomBucketSec}
                intervalSec={target.interval_sec}
                baselineMs={cell.baseline_ms ?? series.baseline_ms ?? null}
                warnMs={resolveEffectiveWarnMs({
                  cellWarnMs: cell.warn_ms,
                  seriesWarnMs: series.warn_ms,
                  target,
                  probeId: cell.probe_id,
                  series,
                })}
                showThresholdMeta
              />
            ))
          )}

          <div ref={mtrSectionRef}>
            <MtrSnapshotsPanel
              snapshots={zoomMtrSnaps}
              probes={mtrProbes}
              running={runningMtr}
              errorMessage={mtrErr}
              selectedProbeId={zoomProbeFilter}
              onChangeSelectedProbeId={setZoomProbeFilter}
              onRunNow={
                canRunMtr
                  ? (probeId) => void handleRunMtr(probeId, false)
                  : undefined
              }
            />
          </div>
        </div>
      </div>
    </div>
  );
}
