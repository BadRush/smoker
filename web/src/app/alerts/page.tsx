"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  Bell,
  BellOff,
  Check,
  CheckCircle2,
  FolderKanban,
  Settings,
  ShieldAlert,
  Trash2,
  X,
  XCircle,
} from "lucide-react";
import { NocShell } from "@/components/layout/NocShell";
import { formatDateTime24 } from "@/lib/date-format";
import {
  ApiError,
  apiRequest,
  type AlertChannel,
  type AlertRule,
  type Incident,
  type SystemSettings,
  type Target,
  type TargetGroup,
} from "@/lib/api";
import { useSession } from "@/lib/useSession";

function formatDurationSeconds(startIso: string, endIso?: string | null): string {
  if (!endIso) return "Ongoing";
  const ms = new Date(endIso).getTime() - new Date(startIso).getTime();
  if (!Number.isFinite(ms) || ms < 0) return "-";
  const sec = Math.floor(ms / 1000);
  const h = Math.floor(sec / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  if (h > 0) return `${h}h ${String(m).padStart(2, "0")}m ${String(s).padStart(2, "0")}s`;
  if (m > 0) return `${m}m ${String(s).padStart(2, "0")}s (${sec}s)`;
  return `${s}s`;
}

export default function AlertsPage() {
  const router = useRouter();
  const session = useSession();
  const isAdmin = session.role === "admin";
  const canOperate = isAdmin || session.role === "operator";
  const [incidents, setIncidents] = useState<Incident[]>([]);
  const [rules, setRules] = useState<AlertRule[]>([]);
  const [channels, setChannels] = useState<AlertChannel[]>([]);
  const [targets, setTargets] = useState<Target[]>([]);
  const [groups, setGroups] = useState<TargetGroup[]>([]);
  const [alertingEnabled, setAlertingEnabled] = useState(true);
  const [togglingAlerting, setTogglingAlerting] = useState(false);
  const [clearingIncidents, setClearingIncidents] = useState(false);
  const [loading, setLoading] = useState(true);
  const [feedback, setFeedback] = useState<string | null>(null);
  const [statusFilter, setStatusFilter] = useState<"all" | "open" | "resolved">("all");

  // Unified Maintenance Mute (Target or Group)
  const [muteScope, setMuteScope] = useState<"target" | "group">("target");
  const [muteEntityId, setMuteEntityId] = useState("");
  const [muteDuration, setMuteDuration] = useState("1h");

  // Backward-compat redirect for legacy deep links (/alerts?target_id=... -> /settings?tab=rules&...)
  useEffect(() => {
    if (typeof window === "undefined" || !isAdmin) return;
    const params = new URLSearchParams(window.location.search);
    if (params.has("target_id") || params.has("metric") || params.has("threshold")) {
      const next = new URLSearchParams(params);
      next.set("tab", "rules");
      router.replace(`/settings?${next.toString()}`);
    }
  }, [router, isAdmin]);

  const loadAlerts = useCallback(async () => {
    try {
      const [incRes, tRes, gRes, settingsRes, ruleRes, chanRes] = await Promise.all([
        apiRequest<Incident[]>("/api/alerts/incidents"),
        apiRequest<Target[]>("/api/targets"),
        apiRequest<TargetGroup[]>("/api/groups").catch(() => [] as TargetGroup[]),
        session.loaded && !isAdmin
          ? Promise.resolve(null as SystemSettings | null)
          : apiRequest<SystemSettings>("/api/settings").catch(() => null as SystemSettings | null),
        apiRequest<AlertRule[]>("/api/alerts/rules").catch(() => [] as AlertRule[]),
        apiRequest<AlertChannel[]>("/api/alerts/channels").catch(() => [] as AlertChannel[]),
      ]);
      setIncidents(Array.isArray(incRes) ? incRes : []);
      setTargets(Array.isArray(tRes) ? tRes : []);
      setGroups(Array.isArray(gRes) ? gRes : []);
      setAlertingEnabled(settingsRes?.alerting_enabled ?? true);
      setRules(Array.isArray(ruleRes) ? ruleRes : []);
      setChannels(Array.isArray(chanRes) ? chanRes : []);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        router.replace("/login");
      }
    } finally {
      setLoading(false);
    }
  }, [router, session.loaded, isAdmin]);

  useEffect(() => {
    void loadAlerts();
  }, [loadAlerts]);

  const groupMap = useMemo(() => new Map(groups.map((g) => [g.id, g.name])), [groups]);
  const groupTargetCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const t of targets) {
      if (t.group_id) {
        counts.set(t.group_id, (counts.get(t.group_id) ?? 0) + 1);
      }
    }
    return counts;
  }, [targets]);

  const mutedTargets = useMemo(() => {
    const nowMs = Date.now();
    return targets.filter(
      (t) => t.muted_until && new Date(t.muted_until).getTime() > nowMs
    );
  }, [targets]);

  const openCount = incidents.filter((i) => i.status === "open").length;
  const resolvedCount = incidents.length - openCount;
  const enabledRulesCount = rules.filter((r) => r.enabled).length;
  const enabledChannelsCount = channels.filter((c) => c.enabled).length;

  const visibleIncidents = useMemo(() => {
    if (statusFilter === "all") return incidents;
    return incidents.filter((i) => i.status === statusFilter);
  }, [incidents, statusFilter]);

  async function handleToggleAlertingMaster() {
    setFeedback(null);
    setTogglingAlerting(true);
    const nextEnabled = !alertingEnabled;
    try {
      const updated = await apiRequest<SystemSettings>("/api/alerts/status", {
        method: "PUT",
        body: JSON.stringify({ alerting_enabled: nextEnabled }),
      });
      setAlertingEnabled(updated?.alerting_enabled ?? nextEnabled);
      setFeedback(
        nextEnabled
          ? "Alerting & Incident History enabled — alert rules are actively evaluated."
          : "Alerting & Incident History turned OFF — no new incidents or notifications will be triggered while monitoring continues."
      );
    } catch (err) {
      setFeedback(err instanceof ApiError ? err.detail : "Failed to update alerting status");
    } finally {
      setTogglingAlerting(false);
    }
  }

  async function handleAcknowledgeIncident(inc: Incident) {
    setFeedback(null);
    try {
      await apiRequest(`/api/alerts/incidents/${inc.id}/ack`, {
        method: "POST",
      });
      setFeedback("Incident acknowledged — repeat reminders silenced.");
      await loadAlerts();
    } catch (err) {
      setFeedback(err instanceof ApiError ? err.detail : "Failed to acknowledge incident");
    }
  }

  async function handleCloseIncident(inc: Incident) {
    setFeedback(null);
    try {
      await apiRequest(`/api/alerts/incidents/${inc.id}/close`, {
        method: "POST",
      });
      setFeedback(
        "Incident manually closed and hold-down state reset. If the target is still impaired and the rule remains enabled, it may reopen after the confirm delay unless muted or set to Monitoring Only."
      );
      await loadAlerts();
    } catch (err) {
      setFeedback(err instanceof ApiError ? err.detail : "Failed to close incident");
    }
  }

  async function handleClearIncidents(scope: "resolved" | "all") {
    setFeedback(null);
    setClearingIncidents(true);
    try {
      const res = await apiRequest<{ deleted: number; scope: string }>(
        `/api/alerts/incidents?scope=${scope}`,
        { method: "DELETE" }
      );
      setFeedback(
        scope === "all"
          ? `Cleared all incident history (${res?.deleted ?? 0} removed).`
          : `Cleared resolved incident history (${res?.deleted ?? 0} removed).`
      );
      await loadAlerts();
    } catch (err) {
      setFeedback(err instanceof ApiError ? err.detail : "Failed to clear incident history");
    } finally {
      setClearingIncidents(false);
    }
  }

  async function handleMuteTarget(targetId: string, duration: string) {
    if (!targetId) return;
    setFeedback(null);
    try {
      await apiRequest(`/api/targets/${targetId}/mute`, {
        method: "POST",
        body: JSON.stringify({ duration }),
      });
      setFeedback(
        duration === "off"
          ? "Target maintenance mute cleared."
          : `Target alerts muted for ${duration}.`
      );
      await loadAlerts();
    } catch (err) {
      setFeedback(err instanceof ApiError ? err.detail : "Failed to update target mute");
    }
  }

  async function handleMuteGroup(groupId: string, duration: string) {
    if (!groupId) return;
    setFeedback(null);
    try {
      const res = await apiRequest<{ updated_count: number }>(
        `/api/groups/${groupId}/mute`,
        {
          method: "POST",
          body: JSON.stringify({ duration }),
        }
      );
      const count = res?.updated_count ?? 0;
      const gName = groupMap.get(groupId) ?? "group";
      setFeedback(
        duration === "off"
          ? `Maintenance mute cleared for "${gName}" (${count} target(s)).`
          : `Muted group "${gName}" for ${duration} (${count} target(s)).`
      );
      await loadAlerts();
    } catch (err) {
      setFeedback(err instanceof ApiError ? err.detail : "Failed to update group mute");
    }
  }

  async function handleApplyMute() {
    if (!muteEntityId) return;
    if (muteScope === "group") {
      await handleMuteGroup(muteEntityId, muteDuration);
    } else {
      await handleMuteTarget(muteEntityId, muteDuration);
    }
  }

  return (
    <NocShell activeIncidents={openCount}>
      <div className="space-y-6">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div>
            <h1 className="text-xl font-bold text-zinc-50">
              Incidents &amp; Maintenance Mute
            </h1>
            <p className="text-xs text-zinc-400">
              Acknowledge, close, or clear quorum incidents and silence maintenance windows by target or group.
            </p>
          </div>
          {isAdmin && (
            <div className="flex flex-wrap items-center gap-2">
              <Link
                href="/settings?tab=rules"
                data-testid="alerts-link-rules"
                className="inline-flex items-center gap-1.5 rounded-md border border-border bg-elevated px-3 py-1.5 text-xs font-medium text-zinc-200 hover:border-emerald-500/50 hover:text-emerald-200"
              >
                <ShieldAlert className="h-3.5 w-3.5 text-emerald-400" aria-hidden="true" />
                <span>Alert Rules ({enabledRulesCount}/{rules.length})</span>
              </Link>
              <Link
                href="/settings?tab=notifications"
                data-testid="alerts-link-notifications"
                className="inline-flex items-center gap-1.5 rounded-md border border-border bg-elevated px-3 py-1.5 text-xs font-medium text-zinc-200 hover:border-cyan-500/50 hover:text-cyan-200"
              >
                <Settings className="h-3.5 w-3.5 text-cyan-400" aria-hidden="true" />
                <span>Channels ({enabledChannelsCount}/{channels.length})</span>
              </Link>
              <Link
                href="/settings?tab=groups"
                data-testid="alerts-link-groups"
                className="inline-flex items-center gap-1.5 rounded-md border border-border bg-surface px-3 py-1.5 text-xs font-medium text-zinc-300 hover:border-zinc-500 hover:text-zinc-100"
              >
                <FolderKanban className="h-3.5 w-3.5 text-zinc-400" aria-hidden="true" />
                <span>Groups ({groups.length})</span>
              </Link>
            </div>
          )}
        </div>

        {feedback && (
          <div
            role="status"
            className="rounded-md border border-cyan-500/40 bg-cyan-500/10 px-4 py-2 text-xs text-cyan-200"
          >
            {feedback}
          </div>
        )}

        {/* Incidents Log & Maintenance Mute */}
        <section className="rounded-lg border border-border bg-surface p-4 space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2.5">
              <Bell className="h-4 w-4 text-rose-400" aria-hidden="true" />
              <h2 className="text-sm font-semibold text-zinc-100">Incident History</h2>
              {isAdmin && (
                <button
                  type="button"
                  role="switch"
                  aria-checked={alertingEnabled}
                  aria-label="Toggle alerting and incident history"
                  data-testid="alerting-master-toggle"
                  disabled={togglingAlerting}
                  onClick={() => void handleToggleAlertingMaster()}
                  className={`inline-flex items-center gap-2 rounded-full border px-2.5 py-0.5 text-[11px] font-mono font-semibold transition-colors disabled:opacity-50 ${
                    alertingEnabled
                      ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-300 hover:bg-emerald-500/25"
                      : "border-amber-500/50 bg-amber-500/15 text-amber-200 hover:bg-amber-500/25"
                  }`}
                >
                  <span
                    className={`inline-block h-2 w-2 rounded-full ${
                      alertingEnabled ? "bg-emerald-400" : "bg-amber-400"
                    }`}
                  />
                  <span>{alertingEnabled ? "Alerting: ON" : "Alerting: OFF"}</span>
                </button>
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2 text-xs">
              <div className="inline-flex rounded border border-border bg-canvas p-0.5 font-mono text-[11px]">
                {(
                  [
                    { key: "all", label: `All (${incidents.length})` },
                    { key: "open", label: `Open (${openCount})` },
                    { key: "resolved", label: `Resolved (${resolvedCount})` },
                  ] as const
                ).map((f) => (
                  <button
                    key={f.key}
                    type="button"
                    onClick={() => setStatusFilter(f.key)}
                    className={`rounded px-2 py-0.5 transition-colors ${
                      statusFilter === f.key
                        ? "bg-elevated text-zinc-100 font-semibold"
                        : "text-zinc-400 hover:text-zinc-200"
                    }`}
                  >
                    {f.label}
                  </button>
                ))}
              </div>

              {isAdmin && incidents.length > 0 && (
                <div className="flex items-center gap-1.5">
                  {resolvedCount > 0 && (
                    <button
                      type="button"
                      disabled={clearingIncidents}
                      aria-label="Clear resolved incident history"
                      onClick={() => void handleClearIncidents("resolved")}
                      className="inline-flex items-center gap-1 rounded border border-border bg-canvas px-2 py-1 text-xs text-zinc-300 hover:border-zinc-500 hover:text-zinc-100 disabled:opacity-50"
                    >
                      <Trash2 className="h-3 w-3" aria-hidden="true" />
                      <span>Clear Resolved</span>
                    </button>
                  )}
                  <button
                    type="button"
                    disabled={clearingIncidents}
                    aria-label="Clear all incident history"
                    onClick={() => void handleClearIncidents("all")}
                    className="inline-flex items-center gap-1 rounded border border-rose-500/40 bg-rose-500/10 px-2 py-1 text-xs text-rose-200 hover:bg-rose-500/20 disabled:opacity-50"
                  >
                    <Trash2 className="h-3 w-3" aria-hidden="true" />
                    <span>Clear All</span>
                  </button>
                </div>
              )}
            </div>
          </div>

          {!alertingEnabled && (
            <div
              data-testid="alerting-paused-banner"
              className="flex flex-wrap items-center justify-between gap-2 rounded border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-200"
            >
              <div className="flex items-center gap-2">
                <BellOff className="h-4 w-4 shrink-0 text-amber-300" aria-hidden="true" />
                <span>
                  <strong>Alerting &amp; Incident History is OFF.</strong> Probes, live graphs, and NOC TV continue monitoring normally, but no new incidents will be recorded and no Telegram/Webhook alerts will be sent.
                </span>
              </div>
            </div>
          )}

          {/* Unified Target / Group Maintenance Mute Controls */}
          {canOperate && (targets.length > 0 || groups.length > 0) && (
            <div className="flex flex-wrap items-center gap-2 rounded border border-border/80 bg-canvas/60 px-3 py-2.5 text-xs">
              <BellOff className="h-3.5 w-3.5 shrink-0 text-amber-400" aria-hidden="true" />
              <span className="font-medium text-zinc-300">Maintenance Mute:</span>
              <select
                aria-label="Mute scope"
                value={muteScope}
                onChange={(e) => {
                  setMuteScope(e.target.value as "target" | "group");
                  setMuteEntityId("");
                }}
                className="rounded border border-border bg-canvas px-2 py-1 text-xs text-zinc-200"
              >
                <option value="target">Single Target</option>
                <option value="group">Target Group</option>
              </select>

              {muteScope === "target" ? (
                <select
                  aria-label="Mute target"
                  value={muteEntityId}
                  onChange={(e) => setMuteEntityId(e.target.value)}
                  className="rounded border border-border bg-canvas px-2 py-1 text-xs text-zinc-200"
                >
                  <option value="">Select Target...</option>
                  {targets.map((t) => (
                    <option key={t.id} value={t.id}>
                      {t.name}
                    </option>
                  ))}
                </select>
              ) : (
                <select
                  aria-label="Mute group"
                  value={muteEntityId}
                  onChange={(e) => setMuteEntityId(e.target.value)}
                  className="rounded border border-border bg-canvas px-2 py-1 text-xs text-zinc-200"
                >
                  <option value="">Select Group...</option>
                  {groups.map((g) => (
                    <option key={g.id} value={g.id}>
                      {g.name} ({groupTargetCounts.get(g.id) ?? 0} targets)
                    </option>
                  ))}
                </select>
              )}

              <select
                aria-label="Mute duration"
                value={muteDuration}
                onChange={(e) => setMuteDuration(e.target.value)}
                className="rounded border border-border bg-canvas px-2 py-1 text-xs text-zinc-200"
              >
                <option value="15m">15 min</option>
                <option value="1h">1 hour</option>
                <option value="4h">4 hours</option>
                <option value="24h">24 hours</option>
                <option value="off">Unmute</option>
              </select>

              <button
                type="button"
                disabled={!muteEntityId}
                onClick={() => void handleApplyMute()}
                className="inline-flex items-center gap-1 rounded border border-amber-500/40 bg-amber-500/15 px-2.5 py-1 text-xs font-medium text-amber-200 hover:bg-amber-500/25 disabled:opacity-50"
              >
                <span>Apply Mute</span>
              </button>
            </div>
          )}

          {mutedTargets.length > 0 && (
            <div className="flex flex-wrap items-center gap-2 rounded border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
              <span className="font-semibold">Muted Targets ({mutedTargets.length}):</span>
              {mutedTargets.map((t) => (
                <span
                  key={t.id}
                  className="inline-flex items-center gap-1.5 rounded border border-amber-500/40 bg-canvas/70 px-2 py-0.5 font-mono text-[11px]"
                >
                  <span>
                    {t.name}
                    {t.group_id && groupMap.get(t.group_id)
                      ? ` [${groupMap.get(t.group_id)}]`
                      : ""}{" "}
                    (until {formatDateTime24(t.muted_until!)})
                  </span>
                  {canOperate && (
                    <button
                      type="button"
                      aria-label={`Unmute target ${t.name}`}
                      onClick={() => void handleMuteTarget(t.id, "off")}
                      className="text-amber-300 hover:text-white"
                    >
                      <X className="h-3 w-3" />
                    </button>
                  )}
                </span>
              ))}
            </div>
          )}

          {loading ? (
            <div className="h-24 animate-pulse rounded bg-elevated" />
          ) : visibleIncidents.length === 0 ? (
            <div className="flex items-center gap-2 rounded border border-dashed border-border p-4 text-xs text-zinc-400">
              <CheckCircle2 className="h-4 w-4 text-emerald-400" aria-hidden="true" />
              <span>
                {incidents.length === 0
                  ? "All clear — no quorum incidents triggered."
                  : `No ${statusFilter} incidents found.`}
              </span>
            </div>
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-left font-mono text-xs">
                <thead className="border-b border-border text-zinc-400">
                  <tr>
                    <th className="py-2 pr-4">STATUS</th>
                    <th className="py-2 pr-4">RULE / TARGET</th>
                    <th className="py-2 pr-4">LOCATIONS</th>
                    <th className="py-2 pr-4">SUMMARY</th>
                    <th className="py-2 pr-4">START</th>
                    <th className="py-2 pr-4">SLA DURATION</th>
                    <th className="py-2 text-right">ACTIONS</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border/60">
                  {visibleIncidents.map((inc) => (
                    <tr key={inc.id}>
                      <td className="py-2 pr-4">
                        <div className="flex items-center gap-1.5">
                          <span
                            className={`rounded px-2 py-0.5 text-[10px] font-bold uppercase ${
                              inc.status === "open"
                                ? "bg-rose-500/20 text-rose-300"
                                : "bg-emerald-500/15 text-emerald-400"
                            }`}
                          >
                            {inc.status === "open" ? inc.severity || "open" : "ok"}
                          </span>
                          {inc.acknowledged_at && (
                            <span
                              title={`Acknowledged${inc.acknowledged_by ? ` by ${inc.acknowledged_by}` : ""}`}
                              className="rounded border border-cyan-500/40 bg-cyan-500/15 px-1.5 py-0.5 font-mono text-[10px] text-cyan-200"
                            >
                              ACK
                            </span>
                          )}
                        </div>
                      </td>
                      <td className="py-2 pr-4 font-sans text-zinc-100">
                        {inc.rule_name} ·{" "}
                        <span className="text-zinc-400">{inc.target_name}</span>
                      </td>
                      <td className="py-2 pr-4 text-zinc-300">
                        {inc.affected_probes.join(", ")}
                      </td>
                      <td className="py-2 pr-4 font-sans text-zinc-300">{inc.summary}</td>
                      <td className="py-2 pr-4 text-zinc-400">
                        {formatDateTime24(inc.started_at)}
                      </td>
                      <td className="py-2 pr-4 text-zinc-300">
                        {formatDurationSeconds(inc.started_at, inc.resolved_at)}
                      </td>
                      <td className="py-2 text-right">
                        {canOperate && inc.status === "open" && (
                          <div className="inline-flex items-center justify-end gap-1.5">
                            {!inc.acknowledged_at && (
                              <button
                                type="button"
                                aria-label={`Acknowledge incident ${inc.id}`}
                                onClick={() => void handleAcknowledgeIncident(inc)}
                                className="inline-flex items-center gap-1 rounded border border-cyan-500/40 bg-cyan-500/10 px-2 py-0.5 font-sans text-[11px] text-cyan-200 hover:bg-cyan-500/20"
                              >
                                <Check className="h-3 w-3" aria-hidden="true" />
                                <span>Acknowledge</span>
                              </button>
                            )}
                            <button
                              type="button"
                              aria-label={`Close incident ${inc.id}`}
                              onClick={() => void handleCloseIncident(inc)}
                              className="inline-flex items-center gap-1 rounded border border-rose-500/40 bg-rose-500/10 px-2 py-0.5 font-sans text-[11px] text-rose-200 hover:bg-rose-500/20"
                            >
                              <XCircle className="h-3 w-3" aria-hidden="true" />
                              <span>Close</span>
                            </button>
                          </div>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      </div>
    </NocShell>
  );
}
