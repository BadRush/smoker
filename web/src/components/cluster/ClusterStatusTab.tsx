"use client";

import React from "react";
import {
  Activity,
  Cpu,
  Database,
  Globe,
  Radio,
  ShieldCheck,
} from "lucide-react";
import type { ClusterStatus } from "@/lib/api";

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let val = bytes;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val >= 100 || idx === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
}

export function formatUptime(totalSec: number): string {
  if (!Number.isFinite(totalSec) || totalSec <= 0) return "0m";
  const days = Math.floor(totalSec / 86400);
  const hours = Math.floor((totalSec % 86400) / 3600);
  const mins = Math.floor((totalSec % 3600) / 60);
  if (days > 0) return `${days}d ${hours}h ${mins}m`;
  if (hours > 0) return `${hours}h ${mins}m`;
  return `${Math.max(1, mins)}m`;
}

function formatIngressMode(mode: string): string {
  switch (mode) {
    case "embedded_tls":
    case "domain":
      return "Embedded Domain TLS";
    case "external_proxy":
    case "nginx":
      return "External Proxy / LB";
    case "tunnel":
      return "Cloudflared Tunnel";
    default:
      return "Direct / LAN / VPN";
  }
}

function formatTLSMode(tlsMode: string, ingressMode: string): string {
  if (ingressMode === "direct") return "Plain HTTP";
  if (ingressMode === "tunnel") return "Cloudflare Edge";
  switch (tlsMode) {
    case "custom_pem":
      return "Custom PEM (DB Synced)";
    case "acme_dns_cloudflare":
      return "ACME DNS-01";
    case "acme_http":
      return "ACME HTTP-01";
    case "internal_ca":
      return "Internal CA";
    default:
      return tlsMode || "Upstream / Auto";
  }
}

interface ClusterStatusTabProps {
  status: ClusterStatus;
  onSelectTab: (tab: "status" | "probes" | "ha") => void;
}

export function ClusterStatusTab({
  status,
  onSelectTab,
}: ClusterStatusTabProps) {
  const isHA = status.ha.mode === "active_passive";
  const activeReplicas = status.ha.replicas.length;
  const isDegraded = isHA && activeReplicas === 0;
  const firstReplica = status.ha.replicas[0];
  const slotWalBytes = status.ha.slots.reduce(
    (acc, sl) => acc + Math.max(0, sl.wal_retained_bytes),
    0
  );

  const heroBorder = isDegraded
    ? "border-amber-500/40 bg-amber-500/5"
    : "border-emerald-500/35 bg-emerald-500/5";

  const heroTitle = !isHA
    ? "Standalone Primary · All Core Services Operational"
    : isDegraded
    ? "HA Primary · Standby Replica Disconnected"
    : "HA Primary · Warm Standby in Sync";

  const heroDescription = !isHA
    ? "Single-node TimescaleDB PG16 primary with local and remote probes connected."
    : isDegraded
    ? `Primary serving traffic normally, but no standby replica is currently connected.${
        status.ha.max_slot_wal_keep_mb > 0
          ? ` Retained WAL: ${formatBytes(slotWalBytes)} / ${status.ha.max_slot_wal_keep_mb} MB.`
          : ""
      }`
    : `PostgreSQL replication healthy (${firstReplica?.client_addr || "standby"} · lag ${formatBytes(
        firstReplica?.replay_lag_bytes ?? 0
      )} / ${firstReplica?.replay_lag_ms ?? 0} ms). Advisory lock ${
        status.ha.advisory_lock_held ? "held" : "pending"
      }.`;

  const pgShort = status.database.pg_version
    ? status.database.pg_version.split(" ")[0]
    : "PG16";

  const totalWs =
    status.central.ws_connected_probes + status.central.ws_connected_clients;

  return (
    <div className="space-y-5">
      {/* Architecture Health Banner */}
      <div
        data-testid="cluster-status-banner"
        className={`rounded-lg border ${heroBorder} p-4 flex flex-wrap items-center justify-between gap-4`}
      >
        <div className="space-y-1 min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <span
              className={`inline-flex h-2.5 w-2.5 rounded-full ${
                isDegraded ? "bg-amber-400" : "bg-emerald-400"
              }`}
              aria-hidden="true"
            />
            <h2 className="text-sm font-semibold text-zinc-100">{heroTitle}</h2>
          </div>
          <p className="text-xs text-zinc-400">{heroDescription}</p>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <button
            type="button"
            onClick={() => onSelectTab("ha")}
            className="rounded-md border border-border bg-elevated px-3 py-1.5 text-xs font-medium text-zinc-200 hover:border-emerald-500/50 transition-colors"
          >
            {isHA ? "Inspect HA & Lag" : "HA Setup Guide"}
          </button>
          <button
            type="button"
            onClick={() => onSelectTab("probes")}
            className="rounded-md border border-border bg-elevated px-3 py-1.5 text-xs font-medium text-zinc-200 hover:border-cyan-500/50 transition-colors"
          >
            Manage Probes
          </button>
        </div>
      </div>

      {/* 4 Core Summary Cards */}
      <div className="grid gap-4 grid-cols-1 sm:grid-cols-2 lg:grid-cols-4">
        <div className="rounded-lg border border-border bg-surface p-4">
          <div className="flex items-center justify-between text-xs text-zinc-400">
            <span className="inline-flex items-center gap-1.5">
              <Radio className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
              <span>Probes</span>
            </span>
            <span
              className={`font-mono ${
                status.probes.offline > 0 ? "text-rose-300" : "text-emerald-400"
              }`}
            >
              {status.probes.offline > 0
                ? `${status.probes.offline} OFFLINE`
                : "ALL ONLINE"}
            </span>
          </div>
          <div className="mt-2 text-2xl font-bold font-mono tabular-nums text-zinc-50">
            {status.probes.online}{" "}
            <span className="text-sm font-normal text-zinc-400">
              / {status.probes.total}
            </span>
          </div>
          <div className="mt-2 flex items-center justify-between text-xs font-mono text-zinc-400 tabular-nums border-t border-border pt-2">
            <span>
              Backlog:{" "}
              <strong
                className={
                  status.probes.backlog_rows > 0
                    ? "text-amber-300"
                    : "text-zinc-200"
                }
              >
                {status.probes.backlog_rows.toLocaleString()}
              </strong>
            </span>
            <span>
              Max Skew:{" "}
              <strong className="text-zinc-200">
                {status.probes.worst_clock_skew_ms.toFixed(1)} ms
              </strong>
            </span>
          </div>
        </div>

        <div className="rounded-lg border border-border bg-surface p-4">
          <div className="flex items-center justify-between text-xs text-zinc-400">
            <span className="inline-flex items-center gap-1.5">
              <ShieldCheck className="h-3.5 w-3.5 text-cyan-400" aria-hidden="true" />
              <span>Targets &amp; Alerts</span>
            </span>
            <span
              className={`font-mono ${
                status.targets.open_incidents > 0
                  ? "text-rose-300"
                  : "text-emerald-400"
              }`}
            >
              {status.targets.open_incidents} OPEN
            </span>
          </div>
          <div className="mt-2 text-2xl font-bold font-mono tabular-nums text-zinc-50">
            {status.targets.enabled}{" "}
            <span className="text-sm font-normal text-zinc-400">enabled</span>
          </div>
          <div className="mt-2 flex items-center justify-between text-xs font-mono text-zinc-400 tabular-nums border-t border-border pt-2">
            <span>
              Total: <strong className="text-zinc-200">{status.targets.total}</strong>
            </span>
            <span>
              Incidents:{" "}
              <strong
                className={
                  status.targets.open_incidents > 0
                    ? "text-rose-300"
                    : "text-zinc-200"
                }
              >
                {status.targets.open_incidents}
              </strong>
            </span>
          </div>
        </div>

        <div className="rounded-lg border border-border bg-surface p-4">
          <div className="flex items-center justify-between text-xs text-zinc-400">
            <span className="inline-flex items-center gap-1.5">
              <Database className="h-3.5 w-3.5 text-cyan-400" aria-hidden="true" />
              <span>TimescaleDB {pgShort}</span>
            </span>
            <span className="font-mono text-cyan-300">
              {status.ha.in_recovery ? "RO STANDBY" : "RW PRIMARY"}
            </span>
          </div>
          <div className="mt-2 text-2xl font-bold font-mono tabular-nums text-zinc-50">
            {formatBytes(status.database.db_size_bytes)}
          </div>
          <div className="mt-2 flex items-center justify-between text-xs font-mono text-zinc-400 tabular-nums border-t border-border pt-2">
            <span>
              Pool:{" "}
              <strong className="text-zinc-200">
                {status.database.pool_total} / {status.database.pool_max || 20}
              </strong>
            </span>
            <span>
              Samples:{" "}
              <strong className="text-zinc-200">
                {formatBytes(status.database.samples_table_bytes)}
              </strong>
            </span>
          </div>
        </div>

        <div className="rounded-lg border border-border bg-surface p-4">
          <div className="flex items-center justify-between text-xs text-zinc-400">
            <span className="inline-flex items-center gap-1.5">
              <Activity className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
              <span>Cache &amp; Realtime Hub</span>
            </span>
            <span className="font-mono uppercase text-zinc-300">
              {status.central.cache_backend === "redis"
                ? "REDIS"
                : "MEMORY LRU"}
            </span>
          </div>
          <div className="mt-2 text-2xl font-bold font-mono tabular-nums text-zinc-50">
            {totalWs}{" "}
            <span className="text-sm font-normal text-zinc-400">WS sockets</span>
          </div>
          <div className="mt-2 flex items-center justify-between text-xs font-mono text-zinc-400 tabular-nums border-t border-border pt-2">
            <span>
              Probes:{" "}
              <strong className="text-zinc-200">
                {status.central.ws_connected_probes}
              </strong>
            </span>
            <span>
              UI / TV:{" "}
              <strong className="text-zinc-200">
                {status.central.ws_connected_clients}
              </strong>
            </span>
          </div>
        </div>
      </div>

      {/* Central Runtime & Ingress Diagnostics */}
      <div className="grid gap-4 grid-cols-1 lg:grid-cols-2">
        <section className="rounded-lg border border-border bg-surface p-4 space-y-3">
          <div className="flex items-center justify-between gap-2">
            <h3 className="inline-flex items-center gap-2 text-sm font-semibold text-zinc-100">
              <Cpu className="h-4 w-4 text-zinc-400" aria-hidden="true" />
              <span>Central Runtime</span>
            </h3>
            <div className="flex items-center gap-1.5">
              {status.central.version && (
                <span
                  data-testid="central-version-badge"
                  className="rounded border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 text-xs font-mono text-emerald-300"
                >
                  {status.central.version}
                </span>
              )}
              <span className="rounded border border-border bg-elevated px-2 py-0.5 text-xs font-mono text-zinc-300">
                {status.central.go_version}
              </span>
            </div>
          </div>
          <dl className="grid grid-cols-2 gap-3 text-xs font-mono tabular-nums">
            <div className="rounded border border-border bg-canvas p-2.5">
              <dt className="text-zinc-400">UPTIME</dt>
              <dd className="mt-1 text-zinc-100 font-semibold">
                {formatUptime(status.central.uptime_sec)}
              </dd>
            </div>
            <div className="rounded border border-border bg-canvas p-2.5">
              <dt className="text-zinc-400">HEAP ALLOC</dt>
              <dd className="mt-1 text-zinc-100 font-semibold">
                {formatBytes(status.central.mem_alloc_bytes)}
              </dd>
            </div>
            <div className="rounded border border-border bg-canvas p-2.5">
              <dt className="text-zinc-400">GOROUTINES</dt>
              <dd className="mt-1 text-zinc-100 font-semibold">
                {status.central.goroutines}
              </dd>
            </div>
            <div className="rounded border border-border bg-canvas p-2.5">
              <dt className="text-zinc-400">RETENTION</dt>
              <dd className="mt-1 text-zinc-100 font-semibold">
                {status.database.raw_retention_days}d raw ·{" "}
                {status.database.agg_retention_days}d agg
              </dd>
            </div>
          </dl>
        </section>

        <section className="rounded-lg border border-border bg-surface p-4 space-y-3">
          <div className="flex items-center justify-between gap-2">
            <h3 className="inline-flex items-center gap-2 text-sm font-semibold text-zinc-100">
              <Globe className="h-4 w-4 text-cyan-400" aria-hidden="true" />
              <span>Ingress &amp; Architecture</span>
            </h3>
            {status.central.domain && (
              <span className="rounded border border-cyan-500/40 bg-cyan-500/10 px-2 py-0.5 text-xs font-mono text-cyan-300">
                {status.central.domain}
              </span>
            )}
          </div>
          <dl className="grid grid-cols-2 gap-3 text-xs font-mono">
            <div className="rounded border border-border bg-canvas p-2.5">
              <dt className="text-zinc-400">ACCESS MODE</dt>
              <dd className="mt-1 text-zinc-100 font-semibold">
                {formatIngressMode(status.central.ingress_mode)}
              </dd>
            </div>
            <div className="rounded border border-border bg-canvas p-2.5">
              <dt className="text-zinc-400">TLS CERT</dt>
              <dd className="mt-1 text-zinc-100 font-semibold">
                {formatTLSMode(
                  status.central.tls_mode,
                  status.central.ingress_mode
                )}
              </dd>
            </div>
            <div className="rounded border border-border bg-canvas p-2.5">
              <dt className="text-zinc-400">HA MODE</dt>
              <dd className="mt-1 text-zinc-100 font-semibold">
                {status.ha.mode}
              </dd>
            </div>
            <div className="rounded border border-border bg-canvas p-2.5">
              <dt className="text-zinc-400">READINESS</dt>
              <dd className="mt-1 text-emerald-400 font-semibold">
                /readyz 200 OK
              </dd>
            </div>
          </dl>
        </section>
      </div>
    </div>
  );
}
