"use client";

import React, { useEffect, useState } from "react";
import { Check, Copy, HardDrive, Lock, Server, Terminal } from "lucide-react";
import type { ClusterStatus } from "@/lib/api";
import { formatBytes } from "./ClusterStatusTab";

interface ClusterHaTabProps {
  status: ClusterStatus;
}

function isUsableNonLoopbackHost(raw: string | undefined): boolean {
  const s = (raw ?? "").trim().toLowerCase();
  if (!s) return false;
  if (s === "127.0.0.1" || s === "0.0.0.0" || s === "::1" || s === "::" || s === "localhost") {
    return false;
  }
  return true;
}

function extractPeerIP(cidr: string | undefined): string {
  const s = (cidr ?? "").trim();
  if (!s) return "";
  const slash = s.indexOf("/");
  const ip = (slash >= 0 ? s.slice(0, slash) : s).trim();
  return isUsableNonLoopbackHost(ip) ? ip : "";
}

function resolveDefaultPrimaryIP(status: ClusterStatus): string {
  if (isUsableNonLoopbackHost(status.ha.db_bind_addr)) {
    return (status.ha.db_bind_addr ?? "").trim();
  }
  if (typeof window !== "undefined" && isUsableNonLoopbackHost(window.location.hostname)) {
    return window.location.hostname;
  }
  return "";
}

function resolveDefaultStandbyIP(status: ClusterStatus): string {
  const activeReplicaIP = (status.ha.replicas[0]?.client_addr ?? "").trim();
  if (isUsableNonLoopbackHost(activeReplicaIP)) {
    return activeReplicaIP;
  }
  return extractPeerIP(status.ha.peer_cidr);
}

function formatPeerCIDR(ip: string): string {
  const trimmed = ip.trim();
  if (!trimmed) return "<STANDBY_PRIVATE_IP>/32";
  if (trimmed.includes("/")) return trimmed;
  return trimmed.includes(":") ? `${trimmed}/128` : `${trimmed}/32`;
}

function formatReplicaStateLabel(rawState: string): string {
  const s = rawState.trim().toLowerCase();
  if (s === "streaming") return "synced";
  return s || "connected";
}

export function ClusterHaTab({ status }: ClusterHaTabProps) {
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const [primaryIP, setPrimaryIP] = useState<string>(() =>
    resolveDefaultPrimaryIP(status)
  );
  const [standbyIP, setStandbyIP] = useState<string>(() =>
    resolveDefaultStandbyIP(status)
  );
  const [primaryTouched, setPrimaryTouched] = useState(false);
  const [standbyTouched, setStandbyTouched] = useState(false);

  useEffect(() => {
    if (!primaryTouched) {
      const detected = resolveDefaultPrimaryIP(status);
      if (detected) setPrimaryIP(detected);
    }
    if (!standbyTouched) {
      const detected = resolveDefaultStandbyIP(status);
      if (detected) setStandbyIP(detected);
    }
  }, [status, primaryTouched, standbyTouched]);

  async function copyCommand(id: string, cmd: string) {
    try {
      await navigator.clipboard.writeText(cmd);
      setCopiedId(id);
      setTimeout(() => setCopiedId((prev) => (prev === id ? null : prev)), 1800);
    } catch {
      // Ignore clipboard permission errors in non-HTTPS environments
    }
  }

  const effectivePrimary = primaryIP.trim() || "<PRIMARY_PRIVATE_IP>";
  const effectiveStandby = standbyIP.trim() || "<STANDBY_PRIVATE_IP>";
  const effectiveStandbyCIDR = formatPeerCIDR(standbyIP);
  const dbPort = status.ha.db_port && status.ha.db_port > 0 ? status.ha.db_port : 5432;
  const appPort = status.central.app_port && status.central.app_port > 0 ? status.central.app_port : 8080;
  const portFlagPrimary = dbPort !== 5432 ? ` --ha-db-port ${dbPort}` : "";
  const portFlagStandby = dbPort !== 5432 ? ` --primary-port ${dbPort}` : "";
  const readyzHost = effectivePrimary.includes(":") && !effectivePrimary.startsWith("<")
    ? `[${effectivePrimary}]`
    : effectivePrimary;

  const standaloneUpgradeSteps = [
    {
      id: "ha-primary",
      label: "1. Convert this VM to HA Primary",
      cmd: `./scripts/setup.sh --role central --ha primary \\\n  --ha-bind-ip ${effectivePrimary}${portFlagPrimary} --ha-peer-cidr ${effectiveStandbyCIDR}`,
    },
    {
      id: "ha-standby",
      label: "2. Attach Warm Standby on VM B",
      cmd: `./scripts/ha-init-standby.sh \\\n  --primary-host ${effectivePrimary}${portFlagStandby} --bind-ip ${effectiveStandby}`,
    },
  ];

  const haRunbookCmds = [
    {
      id: "ha-status",
      label: "Check Replication Status",
      cmd: "./scripts/ha-status.sh",
    },
    {
      id: "ha-promote",
      label: "Promote Standby (Run on VM B)",
      cmd: `./scripts/ha-promote.sh --check-primary-url http://${readyzHost}:${appPort}/readyz`,
    },
    {
      id: "ha-resync",
      label: "Re-Sync Standby (Run on VM B)",
      cmd: `./scripts/ha-init-standby.sh --primary-host ${effectivePrimary}${portFlagStandby} --bind-ip ${effectiveStandby}`,
    },
  ];

  const ipInputsBar = (
    <div className="grid gap-3 grid-cols-1 sm:grid-cols-2 rounded-md border border-border bg-canvas/60 p-3">
      <div>
        <label
          htmlFor="ha-primary-ip-input"
          className="mb-1 block text-[11px] font-mono uppercase tracking-wide text-zinc-400"
        >
          Primary Private IP (VM A)
        </label>
        <input
          id="ha-primary-ip-input"
          type="text"
          value={primaryIP}
          onChange={(e) => {
            setPrimaryTouched(true);
            setPrimaryIP(e.target.value);
          }}
          placeholder="e.g. 10.10.0.10"
          className="w-full rounded border border-border bg-surface px-2.5 py-1.5 text-xs font-mono text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
        />
      </div>
      <div>
        <label
          htmlFor="ha-standby-ip-input"
          className="mb-1 block text-[11px] font-mono uppercase tracking-wide text-zinc-400"
        >
          Standby Private IP (VM B)
        </label>
        <input
          id="ha-standby-ip-input"
          type="text"
          value={standbyIP}
          onChange={(e) => {
            setStandbyTouched(true);
            setStandbyIP(e.target.value);
          }}
          placeholder="e.g. 10.10.0.11"
          className="w-full rounded border border-border bg-surface px-2.5 py-1.5 text-xs font-mono text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
        />
      </div>
    </div>
  );

  const isHA = status.ha.mode === "active_passive";

  if (!isHA) {
    return (
      <div className="space-y-5" data-testid="cluster-ha-standalone">
        <div className="rounded-lg border border-emerald-500/35 bg-emerald-500/5 p-5 flex flex-wrap items-start justify-between gap-4">
          <div className="space-y-1.5 max-w-2xl">
            <div className="flex flex-wrap items-center gap-2">
              <span className="rounded border border-emerald-500/40 bg-emerald-500/15 px-2 py-0.5 font-mono text-xs font-semibold text-emerald-300">
                STANDALONE MODE
              </span>
              <span className="text-xs font-mono text-zinc-400">
                HA_MODE=standalone
              </span>
            </div>
            <h2 className="text-base font-semibold text-zinc-100">
              Single-Node Primary Active &amp; Healthy
            </h2>
            <p className="text-xs text-zinc-400 leading-relaxed">
              This Smoker installation is operating in standard single-node mode
              with local TimescaleDB PG16. No standby replica is configured or
              expected.
            </p>
          </div>
          <div className="rounded-md border border-border bg-surface px-3.5 py-2.5 text-xs font-mono space-y-1 shrink-0">
            <div className="text-zinc-400">
              DB RECOVERY:{" "}
              <span className="text-emerald-400">
                {status.ha.in_recovery ? "true (RO)" : "false (RW)"}
              </span>
            </div>
            <div className="text-zinc-400">
              PROBES ONLINE:{" "}
              <span className="text-zinc-200 tabular-nums">
                {status.probes.online}/{status.probes.total}
              </span>
            </div>
          </div>
        </div>

        <section className="rounded-lg border border-border bg-surface p-5 space-y-4">
          <div>
            <h3 className="text-sm font-semibold text-zinc-100">
              Enable Active-Passive High Availability (Optional)
            </h3>
            <p className="mt-1 text-xs text-zinc-400">
              Enter your private routed/VPN IPs for Primary (VM A) and Warm
              Standby (VM B) to generate ready-to-run commands without wiping
              existing data.
            </p>
          </div>

          {ipInputsBar}

          <div className="grid gap-3 grid-cols-1 lg:grid-cols-2">
            {standaloneUpgradeSteps.map((step) => (
              <div
                key={step.id}
                className="rounded-md border border-border bg-canvas p-3 space-y-2"
              >
                <div className="flex items-center justify-between gap-2 text-xs">
                  <span className="font-semibold text-zinc-200">
                    {step.label}
                  </span>
                  <button
                    type="button"
                    onClick={() => void copyCommand(step.id, step.cmd)}
                    className="inline-flex items-center gap-1 font-mono text-cyan-400 hover:text-cyan-300"
                  >
                    {copiedId === step.id ? (
                      <Check className="h-3.5 w-3.5" aria-hidden="true" />
                    ) : (
                      <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                    )}
                    <span>{copiedId === step.id ? "Copied" : "Copy"}</span>
                  </button>
                </div>
                <pre className="overflow-x-auto text-xs font-mono text-zinc-300">
                  {step.cmd}
                </pre>
              </div>
            ))}
          </div>
        </section>
      </div>
    );
  }

  const replicas = status.ha.replicas;
  const slots = status.ha.slots;
  const isDegraded = replicas.length === 0;
  const capMB =
    status.ha.max_slot_wal_keep_mb > 0 ? status.ha.max_slot_wal_keep_mb : 4096;
  const capBytes = capMB * 1024 * 1024;
  const maxRetainedBytes = slots.reduce(
    (max, sl) => Math.max(max, sl.wal_retained_bytes),
    0
  );

  return (
    <div className="space-y-5" data-testid="cluster-ha-active-passive">
      {/* Node Role & Fencing Strip */}
      <div className="grid gap-3 grid-cols-2 lg:grid-cols-4">
        <div className="rounded-lg border border-border bg-surface p-3.5">
          <div className="inline-flex items-center gap-1.5 text-xs text-zinc-400">
            <Server className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
            <span>Node Role</span>
          </div>
          <div className="mt-1 font-mono text-sm font-bold text-emerald-400 uppercase">
            {status.ha.role} ({status.ha.in_recovery ? "RO" : "RW"})
          </div>
        </div>

        <div className="rounded-lg border border-border bg-surface p-3.5">
          <div className="inline-flex items-center gap-1.5 text-xs text-zinc-400">
            <Lock className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
            <span>Advisory Lease</span>
          </div>
          <div
            className={`mt-1 font-mono text-sm font-bold ${
              status.ha.advisory_lock_held
                ? "text-emerald-400"
                : "text-amber-300"
            }`}
          >
            {status.ha.advisory_lock_held ? "HELD" : "NOT HELD"}
          </div>
          <div className="mt-0.5 truncate font-mono text-[11px] text-zinc-500">
            {status.ha.advisory_lock_key}
          </div>
        </div>

        <div className="rounded-lg border border-border bg-surface p-3.5">
          <div className="text-xs text-zinc-400">Standby Replicas</div>
          <div
            className={`mt-1 font-mono text-sm font-bold tabular-nums ${
              isDegraded ? "text-amber-300" : "text-zinc-100"
            }`}
          >
            {replicas.length} Connected
          </div>
        </div>

        <div className="rounded-lg border border-border bg-surface p-3.5">
          <div className="inline-flex items-center gap-1.5 text-xs text-zinc-400">
            <HardDrive className="h-3.5 w-3.5 text-cyan-400" aria-hidden="true" />
            <span>Slot WAL Cap</span>
          </div>
          <div className="mt-1 font-mono text-sm font-bold text-zinc-100 tabular-nums">
            {formatBytes(maxRetainedBytes)} / {capMB} MB
          </div>
        </div>
      </div>

      {/* Standby Replicas Table */}
      <section className="rounded-lg border border-border bg-surface overflow-hidden">
        <div className="border-b border-border px-4 py-3 flex items-center justify-between gap-2">
          <h3 className="text-sm font-semibold text-zinc-100">
            Standby Replicas (pg_stat_replication)
          </h3>
          <span className="text-xs font-mono text-zinc-400">
            Auto-refresh 5s
          </span>
        </div>

        {isDegraded ? (
          <div className="p-5 bg-amber-500/5 space-y-1">
            <p className="text-xs font-semibold text-amber-200">
              No Standby Replica Currently Connected
            </p>
            <p className="text-xs text-zinc-400">
              Verify network connectivity to VM B and run{" "}
              <span className="font-mono text-zinc-200">
                ./scripts/ha-status.sh
              </span>{" "}
              on Standby. Primary continues operating normally within the{" "}
              {capMB} MB WAL retention cap.
            </p>
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs font-mono">
              <thead className="border-b border-border bg-canvas text-zinc-400">
                <tr>
                  <th className="px-4 py-2.5">Standby IP</th>
                  <th className="px-4 py-2.5">Application</th>
                  <th className="px-4 py-2.5">State</th>
                  <th className="px-4 py-2.5">Sync</th>
                  <th className="px-4 py-2.5 text-right">Replay Lag</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border text-zinc-200 tabular-nums">
                {replicas.map((rep, idx) => {
                  const highLag =
                    rep.replay_lag_bytes > 50 * 1024 * 1024 ||
                    rep.replay_lag_ms > 5000;
                  return (
                    <tr key={`${rep.client_addr}-${rep.application_name}-${idx}`}>
                      <td className="px-4 py-3 font-semibold text-zinc-100">
                        {rep.client_addr || "local"}
                      </td>
                      <td className="px-4 py-3">
                        {rep.application_name || "walreceiver"}
                      </td>
                      <td className="px-4 py-3">
                        <span
                          className={`rounded border px-2 py-0.5 ${
                            highLag
                              ? "border-amber-500/40 bg-amber-500/15 text-amber-200"
                              : "border-emerald-500/40 bg-emerald-500/15 text-emerald-300"
                          }`}
                        >
                          {formatReplicaStateLabel(rep.state)}
                        </span>
                      </td>
                      <td className="px-4 py-3 text-zinc-400">
                        {rep.sync_state || "async"}
                      </td>
                      <td
                        className={`px-4 py-3 text-right ${
                          highLag ? "text-amber-300" : "text-emerald-400"
                        }`}
                      >
                        {formatBytes(rep.replay_lag_bytes)} · {rep.replay_lag_ms}{" "}
                        ms
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Replication Slots & WAL Retention Guard */}
      <section className="rounded-lg border border-border bg-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-semibold text-zinc-100">
            Replication Slots &amp; Disk Protection
          </h3>
          <span className="text-xs font-mono text-zinc-400">
            max_slot_wal_keep_size ={" "}
            {status.ha.max_slot_wal_keep_mb > 0
              ? `${status.ha.max_slot_wal_keep_mb} MB`
              : "unbounded"}
          </span>
        </div>

        {slots.length === 0 ? (
          <div className="rounded-md border border-dashed border-border bg-canvas p-4 text-xs text-zinc-400">
            No physical replication slots provisioned yet. Run{" "}
            <span className="font-mono text-zinc-200">
              ./scripts/ha-init-primary.sh
            </span>{" "}
            to create slot{" "}
            <span className="font-mono text-zinc-200">smoker_standby_1</span>.
          </div>
        ) : (
          <div className="space-y-2.5">
            {slots.map((sl) => {
              const pct =
                capBytes > 0
                  ? Math.min(
                      100,
                      Math.round((sl.wal_retained_bytes / capBytes) * 100)
                    )
                  : 0;
              const barTone =
                pct >= 75
                  ? "bg-rose-500"
                  : !sl.active || pct >= 40
                  ? "bg-amber-400"
                  : "bg-emerald-500";
              return (
                <div
                  key={sl.slot_name}
                  className="rounded-md border border-border bg-canvas p-3.5 space-y-2.5"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2 text-xs font-mono">
                    <div className="flex items-center gap-2">
                      <span className="font-semibold text-zinc-100">
                        {sl.slot_name}
                      </span>
                      <span
                        className={`rounded border px-2 py-0.5 ${
                          sl.active
                            ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-300"
                            : "border-amber-500/40 bg-amber-500/15 text-amber-200"
                        }`}
                      >
                        {sl.active ? "active" : "inactive"}
                      </span>
                    </div>
                    <span className="text-zinc-400 tabular-nums">
                      LSN: {sl.restart_lsn || "—"} · Retained:{" "}
                      {formatBytes(sl.wal_retained_bytes)} ({pct}%)
                    </span>
                  </div>
                  <div className="h-2 w-full rounded-full bg-zinc-800 overflow-hidden">
                    <div
                      className={`h-full rounded-full transition-all ${barTone}`}
                      style={{ width: `${Math.max(pct, 2)}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Read-Only CLI Runbook (Dynamic Primary/Standby IPs) */}
      <section className="rounded-lg border border-border bg-surface p-4 space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="inline-flex items-center gap-2 text-sm font-semibold text-zinc-100">
            <Terminal className="h-4 w-4 text-zinc-400" aria-hidden="true" />
            <span>HA Operations CLI Runbook (Read-Only)</span>
          </h3>
          <span className="text-xs text-zinc-400">Run via SSH on target host</span>
        </div>

        {ipInputsBar}

        <div className="grid gap-3 grid-cols-1 lg:grid-cols-3">
          {haRunbookCmds.map((item) => (
            <div
              key={item.id}
              className="rounded-md border border-border bg-canvas p-3 space-y-1.5"
            >
              <div className="flex items-center justify-between gap-2 text-xs">
                <span className="text-zinc-300 font-medium">{item.label}</span>
                <button
                  type="button"
                  onClick={() => void copyCommand(item.id, item.cmd)}
                  className="inline-flex items-center gap-1 font-mono text-cyan-400 hover:text-cyan-300"
                >
                  {copiedId === item.id ? (
                    <Check className="h-3.5 w-3.5" aria-hidden="true" />
                  ) : (
                    <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                  )}
                  <span>{copiedId === item.id ? "Copied" : "Copy"}</span>
                </button>
              </div>
              <pre className="overflow-x-auto text-xs font-mono text-zinc-400">
                {item.cmd}
              </pre>
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}
