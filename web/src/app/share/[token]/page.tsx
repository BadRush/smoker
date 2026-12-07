"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import { useParams } from "next/navigation";
import { Activity, ArrowUpRight, Lock, RefreshCw, ServerCrash } from "lucide-react";
import { SmokeChartPanel } from "@/components/charts/SmokeChartPanel";
import { TimeRangePicker } from "@/components/charts/TimeRangePicker";
import { MtrSnapshotsPanel } from "@/components/mtr/MtrSnapshotsPanel";
import {
  ApiError,
  apiRequest,
  type MTRSnapshot,
  type ShareSeriesResponse,
} from "@/lib/api";
import { formatDateTime24 } from "@/lib/date-format";
import {
  DEFAULT_EVIDENCE_BRAND_NAME,
  saveEvidenceBrandName,
} from "@/lib/export-chart-png";
import {
  appendLiveTick,
  rangeKeyToSeconds,
  resolveEffectiveWarnMs,
} from "@/lib/smoke-math";
import type { CustomTimeWindow } from "@/lib/tv-config";
import { useLiveSocket, type LiveEventMessage } from "@/lib/useLiveSocket";

const SHARE_RANGES = [
  "5m",
  "15m",
  "1h",
  "3h",
  "6h",
  "12h",
  "24h",
  "3d",
  "7d",
  "30d",
  "1y",
] as const;

type ShareAuthFailure = "expired" | "invalid" | "not_found";

function formatExpiryLabel(iso?: string | null): string {
  if (!iso) return "No expiration";
  const ms = new Date(iso).getTime();
  if (!Number.isFinite(ms)) return "No expiration";
  const diffSec = Math.floor((ms - Date.now()) / 1000);
  if (diffSec <= 0) return "Expired";
  const days = Math.floor(diffSec / 86400);
  const hours = Math.floor((diffSec % 86400) / 3600);
  if (days > 0) return `Expires in ${days}d ${hours}h`;
  const mins = Math.max(1, Math.floor((diffSec % 3600) / 60));
  return hours > 0 ? `Expires in ${hours}h ${mins}m` : `Expires in ${mins}m`;
}

export default function SharedTargetGraphPage() {
  const params = useParams<{ token: string }>();
  const shareToken = useMemo(() => {
    const raw = params?.token ?? "";
    try {
      return decodeURIComponent(raw).trim();
    } catch {
      return raw.trim();
    }
  }, [params]);

  const [data, setData] = useState<ShareSeriesResponse | null>(null);
  const [mtrSnaps, setMtrSnaps] = useState<MTRSnapshot[]>([]);
  const [rangeKey, setRangeKey] = useState<string>("1h");
  const [customWindow, setCustomWindow] = useState<CustomTimeWindow | null>(null);
  const [incidentWindow, setIncidentWindow] = useState<CustomTimeWindow | null>(null);
  const [rangeVersion, setRangeVersion] = useState<number>(0);
  const [selectedProbeId, setSelectedProbeId] = useState<string>("");
  const [loading, setLoading] = useState(true);
  const [rangeLoading, setRangeLoading] = useState(false);
  const [authFailure, setAuthFailure] = useState<ShareAuthFailure | null>(null);
  const [error, setError] = useState<string | null>(null);

  const reqSeqRef = useRef(0);
  const hasLoadedInitialRef = useRef(false);

  const loadShareData = useCallback(
    async (opts?: {
      initial?: boolean;
      nextRange?: string;
      nextCustom?: CustomTimeWindow | null;
    }) => {
      if (!shareToken) {
        setAuthFailure("invalid");
        setLoading(false);
        return;
      }

      const reqId = ++reqSeqRef.current;
      const isInitial = Boolean(opts?.initial);
      if (hasLoadedInitialRef.current && !isInitial) {
        setRangeLoading(true);
      } else {
        setLoading(true);
      }

      try {
        setError(null);
        setAuthFailure(null);

        const headers = { "X-Share-Token": shareToken };
        let seriesPath = "/api/share/series";
        if (!isInitial) {
          const effCustom =
            opts?.nextCustom !== undefined ? opts.nextCustom : customWindow;
          const effRange = opts?.nextRange ?? rangeKey;
          const query = effCustom
            ? `from=${effCustom.fromSec}&to=${effCustom.toSec}`
            : `range=${encodeURIComponent(effRange)}`;
          seriesPath = `/api/share/series?${query}`;
        }

        const [seriesRes, mtrRes] = await Promise.all([
          apiRequest<ShareSeriesResponse>(seriesPath, { headers }),
          isInitial
            ? apiRequest<MTRSnapshot[]>("/api/share/mtr?limit=10", { headers })
            : Promise.resolve(null),
        ]);

        if (reqId !== reqSeqRef.current) return;

        hasLoadedInitialRef.current = true;
        saveEvidenceBrandName(seriesRes.brand_name ?? "");
        setData(seriesRes);
        if (mtrRes !== null) {
          setMtrSnaps(mtrRes);
        }

        if (isInitial) {
          if (
            seriesRes.default_window &&
            seriesRes.default_window.from_sec > 0 &&
            seriesRes.default_window.to_sec > seriesRes.default_window.from_sec
          ) {
            const win: CustomTimeWindow = {
              fromSec: seriesRes.default_window.from_sec,
              toSec: seriesRes.default_window.to_sec,
            };
            setIncidentWindow(win);
            setCustomWindow(win);
          } else {
            setIncidentWindow(null);
            setCustomWindow(null);
            setRangeKey(seriesRes.range || "1h");
          }
        }
      } catch (err) {
        if (reqId !== reqSeqRef.current) return;
        if (err instanceof ApiError) {
          if (err.status === 401) {
            setAuthFailure(
              err.code === "share_token_expired" ? "expired" : "invalid"
            );
            setData(null);
            return;
          }
          if (err.status === 404) {
            setAuthFailure("not_found");
            setData(null);
            return;
          }
          setError(err.detail);
        } else {
          setError(
            err instanceof Error
              ? err.message
              : "Failed to load shared target telemetry"
          );
        }
      } finally {
        if (reqId === reqSeqRef.current) {
          setLoading(false);
          setRangeLoading(false);
        }
      }
    },
    [shareToken, customWindow, rangeKey]
  );

  useEffect(() => {
    hasLoadedInitialRef.current = false;
    void loadShareData({ initial: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shareToken]);

  const handleSelectPreset = useCallback(
    (nextRange: string) => {
      setCustomWindow(null);
      setRangeKey(nextRange);
      setRangeVersion((v) => v + 1);
      void loadShareData({ initial: false, nextRange, nextCustom: null });
    },
    [loadShareData]
  );

  const handleApplyCustom = useCallback(
    (win: CustomTimeWindow) => {
      setCustomWindow(win);
      setRangeVersion((v) => v + 1);
      void loadShareData({ initial: false, nextCustom: win });
    },
    [loadShareData]
  );

  const handleLive = useCallback(
    (ev: LiveEventMessage) => {
      if (ev.type === "mtr_ready") {
        const raw = ev.data as
          | (MTRSnapshot & { error?: string })
          | { target_id?: string; hops?: unknown };
        if (raw && "hops" in raw && Array.isArray(raw.hops)) {
          const snap = raw as MTRSnapshot;
          setMtrSnaps((prev) =>
            [snap, ...prev.filter((s) => s.id !== snap.id)].slice(0, 15)
          );
        }
        return;
      }

      if (ev.type === "sample_tick" && !customWindow && rangeKey === "5m") {
        const payload = ev.data as {
          probe_id?: string;
          samples?: Array<{
            ts_ns: number;
            target_id: string;
            rtt_us?: number;
            jitter_us: number;
            is_loss: boolean;
          }>;
        };
        if (!payload.probe_id || !payload.samples) return;

        setData((prev) => {
          if (!prev) return prev;
          const recs = payload.samples!.filter(
            (s) => s.target_id === prev.target.id
          );
          if (recs.length === 0) return prev;
          const nextSeries = prev.series.map((ps) => {
            if (ps.probe_id !== payload.probe_id) return ps;
            let updated = ps;
            for (const rec of recs) {
              const tsSec = Math.floor(rec.ts_ns / 1e9);
              const rttMs =
                !rec.is_loss && rec.rtt_us !== undefined
                  ? rec.rtt_us / 1000
                  : null;
              const jitMs = !rec.is_loss ? rec.jitter_us / 1000 : null;
              updated = appendLiveTick(
                updated,
                tsSec,
                rttMs,
                jitMs,
                rec.is_loss,
                300
              );
            }
            return updated;
          });
          return { ...prev, series: nextSeries };
        });
      }
    },
    [customWindow, rangeKey]
  );

  useLiveSocket([], handleLive, {
    scope: "share",
    shareToken,
    enabled: Boolean(data && !authFailure && shareToken),
  });

  const visibleSeries = useMemo(() => {
    if (!data) return [];
    if (!selectedProbeId) return data.series;
    return data.series.filter((s) => s.probe_id === selectedProbeId);
  }, [data, selectedProbeId]);

  const mtrProbes = useMemo(
    () =>
      (data?.series ?? []).map((s) => ({
        id: s.probe_id,
        name: s.probe_name,
      })),
    [data]
  );

  const showingIncidentWindow = Boolean(
    incidentWindow &&
      customWindow &&
      incidentWindow.fromSec === customWindow.fromSec &&
      incidentWindow.toSec === customWindow.toSec
  );

  const displayBrand = (data?.brand_name ?? "").trim() || DEFAULT_EVIDENCE_BRAND_NAME;

  if (authFailure) {
    const title =
      authFailure === "expired"
        ? "Shared Graph Link Expired"
        : authFailure === "not_found"
        ? "Shared Target Unavailable"
        : "Invalid Shared Graph Link";
    const description =
      authFailure === "expired"
        ? "This read-only graph link has expired. Request a fresh share link from your NOC administrator."
        : authFailure === "not_found"
        ? "The target associated with this share link is no longer available."
        : "This read-only graph link is invalid or malformed.";

    return (
      <div
        data-testid="share-locked-state"
        className="min-h-screen bg-canvas text-zinc-100 flex items-center justify-center p-4"
      >
        <div className="w-full max-w-md rounded-xl border border-border bg-surface p-6 text-center shadow-2xl space-y-3">
          <div className="mx-auto flex h-11 w-11 items-center justify-center rounded-full border border-amber-500/40 bg-amber-500/15 text-amber-300">
            <Lock className="h-5 w-5" aria-hidden="true" />
          </div>
          <h1 className="text-base font-semibold text-zinc-100">{title}</h1>
          <p className="text-xs text-zinc-400">{description}</p>
        </div>
      </div>
    );
  }

  return (
    <div
      data-testid="share-graph-page"
      className="min-h-screen bg-canvas text-zinc-100 flex flex-col"
    >
      {/* Isolated Top Header — strictly no navigation links to other targets or admin menus */}
      <header className="sticky top-0 z-20 border-b border-border bg-surface/95 backdrop-blur px-3 sm:px-6 py-3">
        <div className="mx-auto max-w-7xl flex flex-col gap-3 sm:flex-row sm:flex-wrap sm:items-center sm:justify-between">
          <div className="flex items-center gap-3 min-w-0">
            <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-emerald-500/40 bg-emerald-500/15 text-emerald-400">
              <Activity className="h-4 w-4" aria-hidden="true" />
            </span>
            <div className="min-w-0">
              <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
                <h1 className="truncate text-sm sm:text-base font-bold text-zinc-50">
                  {data?.target.name ?? "Shared Target Telemetry"}
                </h1>
                {data?.target && (
                  <span className="rounded border border-cyan-500/40 bg-cyan-500/15 px-1.5 py-0.5 text-[11px] font-mono font-semibold uppercase text-cyan-300">
                    {data.target.probe_type}
                  </span>
                )}
                <span
                  data-testid="share-readonly-badge"
                  className="rounded border border-zinc-700 bg-elevated px-1.5 py-0.5 text-[11px] font-mono uppercase text-zinc-300"
                >
                  READ-ONLY
                </span>
              </div>
              {data?.target && (
                <div className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs font-mono text-zinc-400">
                  <span className="truncate">
                    {data.target.host}
                    {data.target.port_or_path ? ` (${data.target.port_or_path})` : ""}
                  </span>
                  <span>·</span>
                  <span>Every {data.target.interval_sec}s</span>
                  <span>·</span>
                  <span data-testid="share-expiry-meta">
                    {formatExpiryLabel(data.expires_at)}
                  </span>
                </div>
              )}
            </div>
          </div>

          <div className="flex items-center gap-1.5 sm:flex-wrap sm:gap-2 overflow-x-auto sm:overflow-visible pb-0.5 sm:pb-0">
            {data && (
              <TimeRangePicker
                value={rangeKey}
                customWindow={customWindow}
                allPresets={SHARE_RANGES}
                loading={rangeLoading}
                onSelectPreset={handleSelectPreset}
                onApplyCustom={handleApplyCustom}
                ariaLabel="Shared graph time range"
                testId="share-range-selector"
              />
            )}

            {data && (
              <button
                type="button"
                onClick={() => void loadShareData({ initial: false })}
                aria-label="Reload shared telemetry"
                className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-zinc-200 hover:border-zinc-600 whitespace-nowrap"
              >
                <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                <span className="hidden sm:inline">Reload</span>
              </button>
            )}

            {data?.is_admin && (
              <Link
                href={`/targets/${data.target.id}`}
                data-testid="share-open-dashboard-link"
                className="inline-flex shrink-0 items-center gap-1 rounded-md border border-emerald-500/45 bg-emerald-500/10 px-2.5 py-1.5 text-xs font-mono font-medium text-emerald-300 hover:bg-emerald-500/20 whitespace-nowrap"
              >
                <span>Open in Dashboard</span>
                <ArrowUpRight className="h-3.5 w-3.5" aria-hidden="true" />
              </Link>
            )}
          </div>
        </div>
      </header>

      <main className="mx-auto w-full max-w-7xl flex-1 px-3 sm:px-6 py-4 sm:py-6 space-y-4">
        {showingIncidentWindow && incidentWindow && (
          <div
            data-testid="share-incident-window-banner"
            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-amber-500/35 bg-amber-500/10 px-3 py-2 text-xs font-mono text-amber-200"
          >
            <span>
              Incident window:{" "}
              {formatDateTime24(new Date(incidentWindow.fromSec * 1000))} –{" "}
              {formatDateTime24(new Date(incidentWindow.toSec * 1000))}
            </span>
            <button
              type="button"
              onClick={() => handleSelectPreset("1h")}
              className="rounded border border-amber-400/40 bg-amber-500/15 px-2 py-0.5 text-xs font-semibold text-amber-200 hover:bg-amber-500/25"
            >
              Switch to Live 1h
            </button>
          </div>
        )}

        {data && data.series.length > 1 && (
          <div className="flex flex-wrap items-center gap-1.5 font-mono text-xs">
            <button
              type="button"
              aria-pressed={selectedProbeId === ""}
              onClick={() => setSelectedProbeId("")}
              className={`rounded-md border px-2.5 py-1 ${
                selectedProbeId === ""
                  ? "border-emerald-500/50 bg-emerald-500/15 font-semibold text-emerald-200"
                  : "border-border bg-surface text-zinc-300 hover:border-zinc-600"
              }`}
            >
              All Probes ({data.series.length})
            </button>
            {data.series.map((ps) => {
              const active = selectedProbeId === ps.probe_id;
              return (
                <button
                  key={ps.probe_id}
                  type="button"
                  aria-pressed={active}
                  onClick={() => setSelectedProbeId(ps.probe_id)}
                  className={`rounded-md border px-2.5 py-1 ${
                    active
                      ? "border-emerald-500/50 bg-emerald-500/15 font-semibold text-emerald-200"
                      : "border-border bg-surface text-zinc-300 hover:border-zinc-600"
                  }`}
                >
                  {ps.probe_name}
                </button>
              );
            })}
          </div>
        )}

        {loading ? (
          <div className="space-y-4">
            {[1, 2].map((i) => (
              <div
                key={i}
                className="h-[260px] animate-pulse rounded-lg border border-border bg-surface"
              />
            ))}
          </div>
        ) : error ? (
          <div
            role="alert"
            className="flex flex-col items-center gap-3 rounded-lg border border-rose-500/40 bg-rose-500/10 p-8 text-center"
          >
            <ServerCrash className="h-8 w-8 text-rose-400" aria-hidden="true" />
            <p className="text-sm text-rose-200">{error}</p>
            <button
              type="button"
              onClick={() => void loadShareData({ initial: !data })}
              className="rounded-md bg-rose-500/20 px-4 py-1.5 text-xs font-semibold text-rose-200"
            >
              Retry
            </button>
          </div>
        ) : data ? (
          <div className="space-y-4">
            {visibleSeries.length === 0 ? (
              <div className="rounded-lg border border-dashed border-border bg-surface/60 p-8 text-center text-xs font-mono text-zinc-400">
                No probes reporting telemetry for this target yet.
              </div>
            ) : (
              visibleSeries.map((s) => (
                <SmokeChartPanel
                  key={s.probe_id}
                  series={s}
                  syncKey={`share-target-${data.target.id}`}
                  targetName={data.target.name}
                  targetHost={data.target.host}
                  rangeLabel={
                    customWindow
                      ? "CUSTOM"
                      : rangeKey === "5m"
                      ? "Live 5m"
                      : rangeKey
                  }
                  windowSec={customWindow ? null : rangeKeyToSeconds(rangeKey)}
                  fixedBounds={
                    customWindow
                      ? [customWindow.fromSec, customWindow.toSec]
                      : null
                  }
                  rangeVersion={rangeVersion}
                  loading={rangeLoading}
                  bucketSec={data.bucket_sec}
                  intervalSec={data.target.interval_sec}
                  baselineMs={s.baseline_ms ?? null}
                  warnMs={resolveEffectiveWarnMs({
                    seriesWarnMs: s.warn_ms,
                    target: data.target,
                    probeId: s.probe_id,
                    series: s,
                  })}
                  showThresholdMeta
                />
              ))
            )}

            {/* Read-only historical Auto-MTR snapshots (strictly NO onRunNow trigger) */}
            <MtrSnapshotsPanel
              snapshots={mtrSnaps}
              probes={mtrProbes}
              selectedProbeId={selectedProbeId}
              onChangeSelectedProbeId={setSelectedProbeId}
            />
          </div>
        ) : null}
      </main>

      <footer className="border-t border-border/70 bg-surface/60 px-4 py-2.5 text-center font-mono text-[11px] text-zinc-500">
        {displayBrand} · Isolated Read-Only Telemetry Share
      </footer>
    </div>
  );
}
