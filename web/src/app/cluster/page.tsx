"use client";

import React, { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Activity, Radio, RefreshCw, ShieldCheck } from "lucide-react";
import { NocShell } from "@/components/layout/NocShell";
import { ClusterStatusTab } from "@/components/cluster/ClusterStatusTab";
import { ClusterProbesTab } from "@/components/cluster/ClusterProbesTab";
import { ClusterHaTab } from "@/components/cluster/ClusterHaTab";
import {
  ApiError,
  apiRequest,
  type ClusterStatus,
  type Probe,
} from "@/lib/api";

type ClusterTabKey = "status" | "probes" | "ha";

const VALID_TABS = new Set<ClusterTabKey>(["status", "probes", "ha"]);

function parseInitialTab(): ClusterTabKey {
  if (typeof window === "undefined") return "status";
  const params = new URLSearchParams(window.location.search);
  const raw = (params.get("tab") ?? "").toLowerCase() as ClusterTabKey;
  return VALID_TABS.has(raw) ? raw : "status";
}

export default function ClusterPage() {
  const router = useRouter();
  const [activeTab, setActiveTab] = useState<ClusterTabKey>("status");
  const [clusterStatus, setClusterStatus] = useState<ClusterStatus | null>(null);
  const [probes, setProbes] = useState<Probe[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setActiveTab(parseInitialTab());
  }, []);

  const selectTab = useCallback((tab: ClusterTabKey) => {
    setActiveTab(tab);
    if (typeof window !== "undefined") {
      const url = tab === "status" ? "/cluster" : `/cluster?tab=${tab}`;
      window.history.replaceState(null, "", url);
    }
  }, []);

  const loadAll = useCallback(
    async (manual = false) => {
      if (manual) setRefreshing(true);
      try {
        setError(null);
        const [st, pr] = await Promise.all([
          apiRequest<ClusterStatus>("/api/cluster/status"),
          apiRequest<Probe[]>("/api/probes"),
        ]);
        setClusterStatus(st);
        setProbes(pr);
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          router.replace("/login");
          return;
        }
        setError(
          err instanceof Error ? err.message : "Failed to load cluster status"
        );
      } finally {
        setLoading(false);
        if (manual) setRefreshing(false);
      }
    },
    [router]
  );

  useEffect(() => {
    void loadAll(false);
    const t = setInterval(() => void loadAll(false), 5000);
    return () => clearInterval(t);
  }, [loadAll]);

  const isHA = clusterStatus?.ha.mode === "active_passive";
  const isDegraded = isHA && (clusterStatus?.ha.replicas.length ?? 0) === 0;
  const onlineProbes = probes.filter((p) => p.status !== "offline").length;
  const offlineProbes = probes.length - onlineProbes;

  const standbyHintIP = (() => {
    const repIP = (clusterStatus?.ha.replicas[0]?.client_addr ?? "").trim();
    if (repIP && repIP !== "127.0.0.1" && repIP !== "::1") return repIP;
    const rawCidr = (clusterStatus?.ha.peer_cidr ?? "").trim();
    const ip = (rawCidr.includes("/") ? rawCidr.split("/")[0] : rawCidr).trim();
    return ip && ip !== "127.0.0.1" && ip !== "::1" ? ip : "";
  })();
  const appPort = clusterStatus?.central.app_port || 8080;
  const suggestedBackupUrl =
    isHA && standbyHintIP
      ? `ws://${
          standbyHintIP.includes(":") ? `[${standbyHintIP}]` : standbyHintIP
        }:${appPort}/ws/probe`
      : "";

  const tabs: Array<{
    key: ClusterTabKey;
    label: string;
    icon: React.ComponentType<{ className?: string }>;
    badge?: string;
    badgeTone?: "default" | "ok" | "warn" | "danger";
  }> = [
    {
      key: "status",
      label: "Status",
      icon: Activity,
      badge: isDegraded ? "Warn" : "OK",
      badgeTone: isDegraded ? "warn" : "ok",
    },
    {
      key: "probes",
      label: "Probes",
      icon: Radio,
      badge: `${onlineProbes}/${probes.length}`,
      badgeTone: offlineProbes > 0 ? "danger" : "default",
    },
    {
      key: "ha",
      label: "HA & Replication",
      icon: ShieldCheck,
      badge: !isHA ? "Standalone" : isDegraded ? "Degraded" : "Synced",
      badgeTone: !isHA ? "default" : isDegraded ? "warn" : "ok",
    },
  ];

  return (
    <NocShell activeIncidents={clusterStatus?.targets.open_incidents ?? 0}>
      <div className="space-y-5">
        {/* Header + Status Pills (Matches Settings Hub Pattern) */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-xl font-bold text-zinc-50">Cluster</h1>
            <p className="mt-1 text-xs text-zinc-400">
              Central health, probes, and Active-Passive HA replication.
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-2 text-xs">
            {clusterStatus && (
              <>
                {!isHA ? (
                  <span className="rounded-full border border-emerald-500/40 bg-emerald-500/10 px-2.5 py-0.5 font-mono text-emerald-300">
                    STANDALONE
                  </span>
                ) : isDegraded ? (
                  <span className="rounded-full border border-amber-500/50 bg-amber-500/15 px-2.5 py-0.5 font-mono text-amber-200">
                    HA PRIMARY · NO STANDBY
                  </span>
                ) : (
                  <span className="rounded-full border border-emerald-500/40 bg-emerald-500/10 px-2.5 py-0.5 font-mono text-emerald-300">
                    HA PRIMARY · SYNCED
                  </span>
                )}
                <span className="rounded-full border border-border bg-surface px-2.5 py-0.5 font-mono text-zinc-300 tabular-nums">
                  {onlineProbes}/{probes.length} Probes
                </span>
              </>
            )}
            <button
              type="button"
              onClick={() => void loadAll(true)}
              disabled={refreshing}
              className="inline-flex items-center gap-1.5 rounded-md border border-border bg-elevated px-2.5 py-1 text-xs text-zinc-200 hover:border-zinc-500 disabled:opacity-60 transition-colors"
            >
              <RefreshCw
                className={`h-3.5 w-3.5 ${refreshing ? "animate-spin" : ""}`}
                aria-hidden="true"
              />
              <span>Refresh</span>
            </button>
          </div>
        </div>

        {/* 3-Tab Bar */}
        <div
          role="tablist"
          aria-label="Cluster sections"
          className="flex flex-wrap gap-1.5 border-b border-border pb-3"
        >
          {tabs.map((t) => {
            const Icon = t.icon;
            const selected = activeTab === t.key;
            const badgeCls =
              t.badgeTone === "warn"
                ? "bg-amber-500/20 text-amber-200"
                : t.badgeTone === "danger"
                ? "bg-rose-500/20 text-rose-200"
                : t.badgeTone === "ok" && selected
                ? "bg-emerald-500/20 text-emerald-200"
                : t.badgeTone === "ok"
                ? "bg-emerald-500/15 text-emerald-300"
                : selected
                ? "bg-emerald-500/20 text-emerald-200"
                : "bg-canvas text-zinc-400";
            return (
              <button
                key={t.key}
                type="button"
                role="tab"
                id={`cluster-tab-${t.key}`}
                aria-selected={selected}
                aria-controls={`cluster-panel-${t.key}`}
                data-testid={`cluster-tab-${t.key}`}
                onClick={() => selectTab(t.key)}
                className={`inline-flex items-center gap-2 rounded-md border px-3 py-1.5 text-xs font-medium transition-colors ${
                  selected
                    ? "border-emerald-500/60 bg-emerald-500/15 text-emerald-200"
                    : "border-border bg-surface text-zinc-300 hover:border-zinc-600 hover:text-zinc-100"
                }`}
              >
                <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{t.label}</span>
                {t.badge && (
                  <span
                    className={`rounded px-1.5 py-0 font-mono text-[10px] ${badgeCls}`}
                  >
                    {t.badge}
                  </span>
                )}
              </button>
            );
          })}
        </div>

        {/* Active Tab Panel */}
        <div
          role="tabpanel"
          id={`cluster-panel-${activeTab}`}
          aria-labelledby={`cluster-tab-${activeTab}`}
        >
          {activeTab === "status" && (
            <>
              {loading && !clusterStatus ? (
                <div className="h-56 animate-pulse rounded-lg border border-border bg-surface" />
              ) : error && !clusterStatus ? (
                <div
                  role="alert"
                  className="rounded-lg border border-rose-500/40 bg-rose-500/10 p-6 text-center text-sm text-rose-200"
                >
                  {error}
                </div>
              ) : clusterStatus ? (
                <ClusterStatusTab
                  status={clusterStatus}
                  onSelectTab={selectTab}
                />
              ) : null}
            </>
          )}

          {activeTab === "probes" && (
            <ClusterProbesTab
              probes={probes}
              loading={loading}
              error={error}
              haActivePassive={Boolean(isHA)}
              suggestedBackupUrl={suggestedBackupUrl}
              onRefresh={() => loadAll(false)}
            />
          )}

          {activeTab === "ha" && (
            <>
              {loading && !clusterStatus ? (
                <div className="h-56 animate-pulse rounded-lg border border-border bg-surface" />
              ) : error && !clusterStatus ? (
                <div
                  role="alert"
                  className="rounded-lg border border-rose-500/40 bg-rose-500/10 p-6 text-center text-sm text-rose-200"
                >
                  {error}
                </div>
              ) : clusterStatus ? (
                <ClusterHaTab status={clusterStatus} />
              ) : null}
            </>
          )}
        </div>
      </div>
    </NocShell>
  );
}
