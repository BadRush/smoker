"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  BellOff,
  Pencil,
  Plus,
  Power,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import {
  ApiError,
  apiRequest,
  type AlertChannel,
  type AlertRule,
  type MatrixCell,
  type Probe,
  type SystemSettings,
  type Target,
  type TargetGroup,
} from "@/lib/api";
import { formatMs, resolveTargetBestPathSummary } from "@/lib/smoke-math";
import { NumberInput } from "@/components/ui/NumberInput";

export type RuleScope = "global" | "group" | "target";
export type RuleMetric =
  | "loss_pct"
  | "latency_p95"
  | "jitter"
  | "probe_offline"
  | "baseline_spike_pct";

interface RuleMetricMeta {
  label: string;
  shortLabel: string;
  unit: string;
  thresholdLabel: string;
  defaultThreshold: number;
  severityHint: string;
  warnOnly: boolean;
  usesThreshold: boolean;
}

const RULE_METRIC_META: Record<RuleMetric, RuleMetricMeta> = {
  loss_pct: {
    label: "Packet Loss (%)",
    shortLabel: "Packet Loss",
    unit: "%",
    thresholdLabel: "Loss Threshold (%)",
    defaultThreshold: 20,
    severityHint: "< 50% triggers WARN · >= 50% triggers CRITICAL (DOWN)",
    warnOnly: false,
    usesThreshold: true,
  },
  latency_p95: {
    label: "High Latency (P95)",
    shortLabel: "Latency (P95)",
    unit: "ms",
    thresholdLabel: "Threshold (ms · 0 = Auto)",
    defaultThreshold: 50,
    severityHint: "WARN severity · 0 = Auto Best-Path per probe/target",
    warnOnly: true,
    usesThreshold: true,
  },
  baseline_spike_pct: {
    label: "Baseline Spike % (Auto Best-Path)",
    shortLabel: "Baseline Spike",
    unit: "%",
    thresholdLabel: "Spike Above Baseline (%)",
    defaultThreshold: 100,
    severityHint: "WARN when latency jumps % above learned P25 best-path",
    warnOnly: true,
    usesThreshold: true,
  },
  jitter: {
    label: "Avg Jitter (ms)",
    shortLabel: "Avg Jitter",
    unit: "ms",
    thresholdLabel: "Jitter Threshold (ms)",
    defaultThreshold: 20,
    severityHint: "WARN when average delay variation hits threshold",
    warnOnly: true,
    usesThreshold: true,
  },
  probe_offline: {
    label: "Probe Offline (sec)",
    shortLabel: "Probe Offline",
    unit: "s",
    thresholdLabel: "Threshold (Uses Window)",
    defaultThreshold: 0,
    severityHint: "CRITICAL (DOWN) when probe stays offline >= Window (s)",
    warnOnly: false,
    usesThreshold: false,
  },
};

function formatRuleConditionSummary(
  metric: RuleMetric,
  thresholdValue: number,
  durationSec: number
): string {
  const meta = RULE_METRIC_META[metric];
  if (metric === "probe_offline") {
    return `${meta.shortLabel} >= ${durationSec}s`;
  }
  if (metric === "latency_p95" && thresholdValue <= 0) {
    return `${meta.shortLabel} >= Auto Best-Path`;
  }
  if (meta.unit === "%") {
    return `${meta.shortLabel} >= ${thresholdValue}%`;
  }
  return `${meta.shortLabel} >= ${thresholdValue} ${meta.unit}`;
}

export interface AlertRulePrefill {
  targetId?: string | null;
  metric?: string | null;
  threshold?: string | null;
}

export interface SettingsAlertRulesTabProps {
  settings: SystemSettings | null;
  rules: AlertRule[];
  channels: AlertChannel[];
  targets: Target[];
  groups: TargetGroup[];
  probes: Probe[];
  matrixCells: MatrixCell[];
  initialPrefill?: AlertRulePrefill | null;
  onReloadAll: () => Promise<void>;
  onStatus: (msg: string | null) => void;
  onError: (msg: string | null) => void;
}

export function SettingsAlertRulesTab({
  settings,
  rules,
  channels,
  targets,
  groups,
  probes,
  matrixCells,
  initialPrefill,
  onReloadAll,
  onStatus,
  onError,
}: SettingsAlertRulesTabProps) {
  const defaultConfirmCrit = settings?.default_confirm_critical_sec ?? 25;
  const defaultConfirmWarn = settings?.default_confirm_warn_sec ?? 60;
  const defaultRecoverSec = settings?.default_recover_sec ?? 45;
  const configuredDefaultQuorum = Math.max(1, settings?.default_quorum_min ?? 2);

  const activeProbeCount = useMemo(() => {
    const online = probes.filter((p) => p.status !== "offline").length;
    return online > 0 ? online : probes.length;
  }, [probes]);

  const effectiveDefaultQuorum = useMemo(() => {
    if (activeProbeCount > 0 && activeProbeCount < configuredDefaultQuorum) {
      return activeProbeCount;
    }
    return configuredDefaultQuorum;
  }, [activeProbeCount, configuredDefaultQuorum]);

  const [editingRuleId, setEditingRuleId] = useState<string | null>(null);
  const [rName, setRName] = useState("");
  const [rScope, setRScope] = useState<RuleScope>("target");
  const [rTargetId, setRTargetId] = useState("");
  const [rGroupId, setRGroupId] = useState("");
  const [rMetric, setRMetric] = useState<RuleMetric>("loss_pct");
  const [rThreshold, setRThreshold] = useState(20);
  const [rDuration, setRDuration] = useState(30);
  const [rQuorum, setRQuorum] = useState(effectiveDefaultQuorum);
  const [rCooldownSec, setRCooldownSec] = useState(0);
  const [rConfirmSec, setRConfirmSec] = useState(0);
  const [rRecoverSec, setRRecoverSec] = useState(defaultRecoverSec);
  const [rChannelIds, setRChannelIds] = useState<string[]>([]);
  const [rEnabled, setREnabled] = useState(true);

  const syncedDefaultsRef = useRef(false);
  const handledPrefillRef = useRef(false);

  const targetMap = useMemo(() => new Map(targets.map((t) => [t.id, t])), [targets]);
  const groupMap = useMemo(() => new Map(groups.map((g) => [g.id, g])), [groups]);
  const channelMap = useMemo(() => new Map(channels.map((c) => [c.id, c])), [channels]);

  const getEffectiveProbeCount = useCallback(
    (target: Target): number => {
      return target.assign_all_probes ? probes.length : target.probe_ids.length;
    },
    [probes.length]
  );

  // Sync live settings defaults into blank form once settings/probes finish loading
  useEffect(() => {
    if (!settings || editingRuleId || syncedDefaultsRef.current) return;
    syncedDefaultsRef.current = true;
    setRQuorum(effectiveDefaultQuorum);
    setRRecoverSec(defaultRecoverSec);
  }, [settings, editingRuleId, effectiveDefaultQuorum, defaultRecoverSec]);

  // Apply URL query prefill (?tab=rules&target_id=...&metric=...&threshold=...)
  useEffect(() => {
    if (!initialPrefill || handledPrefillRef.current || targets.length === 0) return;
    const { targetId, metric, threshold } = initialPrefill;
    if (!targetId && !metric && !threshold) return;
    handledPrefillRef.current = true;

    const validMetric: RuleMetric =
      metric && metric in RULE_METRIC_META ? (metric as RuleMetric) : "latency_p95";
    setRMetric(validMetric);
    if (targetId && targetMap.has(targetId)) {
      const tgt = targetMap.get(targetId)!;
      setRScope("target");
      setRTargetId(targetId);
      setRGroupId("");
      setRName(`${tgt.name} RTT Alert`);
      const pCount = getEffectiveProbeCount(tgt);
      if (pCount > 0 && pCount < effectiveDefaultQuorum) {
        setRQuorum(pCount);
      }
      if (threshold !== null && threshold !== undefined && threshold !== "" && Number.isFinite(Number(threshold))) {
        setRThreshold(Number(threshold));
      } else {
        setRThreshold(
          resolveTargetBestPathSummary(tgt, matrixCells, probes).recommendedRuleThresholdMs
        );
      }
    } else if (
      threshold !== null &&
      threshold !== undefined &&
      threshold !== "" &&
      Number.isFinite(Number(threshold))
    ) {
      setRThreshold(Number(threshold));
    }
  }, [
    initialPrefill,
    targets,
    targetMap,
    matrixCells,
    probes,
    getEffectiveProbeCount,
    effectiveDefaultQuorum,
  ]);

  const resetRuleForm = useCallback(() => {
    setEditingRuleId(null);
    setRName("");
    setRScope("target");
    setRTargetId("");
    setRGroupId("");
    setRMetric("loss_pct");
    setRThreshold(20);
    setRDuration(30);
    setRQuorum(effectiveDefaultQuorum);
    setRCooldownSec(0);
    setRConfirmSec(0);
    setRRecoverSec(defaultRecoverSec);
    setRChannelIds([]);
    setREnabled(true);
  }, [effectiveDefaultQuorum, defaultRecoverSec]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape" && editingRuleId) {
        e.preventDefault();
        resetRuleForm();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [editingRuleId, resetRuleForm]);

  const selectedTarget =
    rScope === "target" && rTargetId ? targetMap.get(rTargetId) : undefined;
  const selectedGroup =
    rScope === "group" && rGroupId
      ? groupMap.get(rGroupId)
      : selectedTarget?.group_id
      ? groupMap.get(selectedTarget.group_id)
      : undefined;

  const inheritedGroupChannels = useMemo(() => {
    if (rMetric === "probe_offline" || !selectedGroup) return [];
    const ids = selectedGroup.default_channel_ids ?? [];
    return ids
      .map((id) => channelMap.get(id))
      .filter((c): c is AlertChannel => Boolean(c && c.enabled));
  }, [rMetric, selectedGroup, channelMap]);

  const selectedTargetProbeCount = selectedTarget
    ? getEffectiveProbeCount(selectedTarget)
    : null;
  const formQuorumTooHigh =
    rMetric !== "probe_offline" &&
    rScope === "target" &&
    selectedTargetProbeCount !== null &&
    selectedTargetProbeCount > 0 &&
    Number(rQuorum) > selectedTargetProbeCount;

  const selectedBestPath = useMemo(() => {
    if (!selectedTarget) return null;
    return resolveTargetBestPathSummary(selectedTarget, matrixCells, probes);
  }, [selectedTarget, matrixCells, probes]);

  const computeRecommendedThreshold = useCallback(
    (metric: RuleMetric, scope: RuleScope, targetId: string): number => {
      if (metric === "latency_p95") {
        if (scope === "target" && targetId) {
          const tgt = targetMap.get(targetId);
          if (tgt) {
            return resolveTargetBestPathSummary(tgt, matrixCells, probes)
              .recommendedRuleThresholdMs;
          }
        }
        return 0;
      }
      return RULE_METRIC_META[metric].defaultThreshold;
    },
    [targetMap, matrixCells, probes]
  );

  function startEditRule(rule: AlertRule) {
    setEditingRuleId(rule.id);
    setRName(rule.name);
    setRMetric(rule.metric);
    if (rule.metric === "probe_offline" || (!rule.target_id && !rule.group_id)) {
      setRScope("global");
      setRTargetId("");
      setRGroupId("");
    } else if (rule.target_id) {
      setRScope("target");
      setRTargetId(rule.target_id);
      setRGroupId("");
    } else if (rule.group_id) {
      setRScope("group");
      setRGroupId(rule.group_id);
      setRTargetId("");
    }
    setRThreshold(rule.threshold_value);
    setRDuration(rule.duration_sec);
    setRQuorum(rule.quorum_min_probes);
    setRCooldownSec(rule.cooldown_sec ?? 0);
    setRConfirmSec(rule.confirm_sec ?? 0);
    setRRecoverSec(rule.recover_sec ?? defaultRecoverSec);
    setRChannelIds(rule.channel_ids ?? []);
    setREnabled(rule.enabled);
  }

  async function handleSaveRule(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    if (rMetric !== "probe_offline") {
      if (rScope === "target" && !rTargetId) {
        onError("Please select a target or change rule scope to Group / Global.");
        return;
      }
      if (rScope === "group" && !rGroupId) {
        onError("Please select a target group or change rule scope.");
        return;
      }
    }
    const payload = {
      name: rName.trim(),
      target_id:
        rMetric === "probe_offline" || rScope !== "target" ? null : rTargetId || null,
      group_id:
        rMetric === "probe_offline" || rScope !== "group" ? null : rGroupId || null,
      metric: rMetric,
      threshold_value: Number(rThreshold),
      duration_sec: Number(rDuration),
      quorum_min_probes: Number(rQuorum),
      cooldown_sec: Number(rCooldownSec),
      confirm_sec: Number(rConfirmSec),
      recover_sec: Number(rRecoverSec),
      channel_ids: rChannelIds,
      enabled: editingRuleId ? rEnabled : true,
    };

    try {
      if (editingRuleId) {
        await apiRequest(`/api/alerts/rules/${editingRuleId}`, {
          method: "PUT",
          body: JSON.stringify(payload),
        });
        onStatus("Alert rule updated.");
      } else {
        await apiRequest("/api/alerts/rules", {
          method: "POST",
          body: JSON.stringify(payload),
        });
        onStatus("Alert rule created.");
      }
      resetRuleForm();
      await onReloadAll();
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Failed to save rule");
    }
  }

  async function handleToggleRule(rule: AlertRule) {
    onStatus(null);
    onError(null);
    try {
      await apiRequest(`/api/alerts/rules/${rule.id}`, {
        method: "PUT",
        body: JSON.stringify({
          name: rule.name,
          target_id: rule.target_id ?? null,
          group_id: rule.group_id ?? null,
          metric: rule.metric,
          threshold_value: rule.threshold_value,
          duration_sec: rule.duration_sec,
          quorum_min_probes: rule.quorum_min_probes,
          cooldown_sec: rule.cooldown_sec,
          confirm_sec: rule.confirm_sec ?? 0,
          recover_sec: rule.recover_sec ?? defaultRecoverSec,
          channel_ids: rule.channel_ids ?? [],
          enabled: !rule.enabled,
        }),
      });
      await onReloadAll();
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Failed to toggle rule");
    }
  }

  const effectiveTargetChannelsForWarning = useMemo(() => {
    if (rChannelIds.length > 0) {
      return channels.filter((c) => rChannelIds.includes(c.id));
    }
    if (inheritedGroupChannels.length > 0) {
      return inheritedGroupChannels;
    }
    return channels.filter((c) => c.enabled);
  }, [rChannelIds, inheritedGroupChannels, channels]);

  return (
    <section className="rounded-lg border border-border bg-surface p-5 space-y-5">
      <div className="flex items-center justify-between gap-2">
        <div>
          <h2 className="text-sm font-semibold text-zinc-100">
            {editingRuleId ? "Edit Alert Rule" : "Quorum Alert Rules"}
          </h2>
          <p className="text-[11px] text-zinc-400">
            Require quorum across N independent probes before dispatching alerts. Defaults inherit from Notifications &rarr; Default Alert Policy.
          </p>
        </div>
        {editingRuleId && (
          <button
            type="button"
            onClick={resetRuleForm}
            className="inline-flex items-center gap-1 rounded border border-border px-2 py-1 text-[11px] text-zinc-300 hover:bg-elevated"
          >
            <X className="h-3 w-3" />
            <span>Cancel</span>
          </button>
        )}
      </div>

      <form onSubmit={handleSaveRule} className="space-y-3.5 border-b border-border pb-5">
        {!editingRuleId && (
          <div className="flex flex-wrap items-center gap-1.5 rounded border border-border/70 bg-canvas/60 px-2.5 py-2 text-[11px]">
            <span className="inline-flex items-center gap-1 font-mono font-semibold text-zinc-400">
              <Sparkles className="h-3 w-3 text-emerald-400" aria-hidden="true" />
              Presets:
            </span>
            <button
              type="button"
              onClick={() => {
                setRMetric("loss_pct");
                setRThreshold(50);
                setRConfirmSec(defaultConfirmCrit);
              }}
              className="rounded border border-rose-500/40 bg-rose-500/10 px-2 py-0.5 font-mono text-rose-200 hover:bg-rose-500/20"
            >
              Down (Loss &ge; 50%)
            </button>
            <button
              type="button"
              onClick={() => {
                setRMetric("loss_pct");
                setRThreshold(20);
                setRConfirmSec(0);
              }}
              className="rounded border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 font-mono text-amber-200 hover:bg-amber-500/20"
            >
              Loss Warn (&ge; 20%)
            </button>
            <button
              type="button"
              onClick={() => {
                setRMetric("latency_p95");
                setRConfirmSec(0);
                setRThreshold(computeRecommendedThreshold("latency_p95", rScope, rTargetId));
              }}
              className="rounded border border-cyan-500/40 bg-cyan-500/10 px-2 py-0.5 font-mono text-cyan-200 hover:bg-cyan-500/20"
            >
              RTT Best-Path (P95)
            </button>
            <button
              type="button"
              onClick={() => {
                setRConfirmSec(10);
                setRRecoverSec(0);
              }}
              className="rounded border border-emerald-500/40 bg-emerald-500/10 px-2 py-0.5 font-mono text-emerald-200 hover:bg-emerald-500/20"
            >
              Fast 10s Test
            </button>
          </div>
        )}

        <div className="grid gap-3 sm:grid-cols-2">
          <label className="block space-y-1 text-xs">
            <span className="block font-medium text-zinc-300">Rule Name</span>
            <input
              type="text"
              placeholder="Rule name (e.g. Global Connection Check)"
              aria-label="Rule name"
              value={rName}
              onChange={(e) => setRName(e.target.value)}
              className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
            />
          </label>
          <div className="space-y-1 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="font-medium text-zinc-300">Condition Metric</span>
              <span className="font-mono text-[10px] text-zinc-400">
                {RULE_METRIC_META[rMetric].severityHint}
              </span>
            </div>
            <select
              aria-label="Alert metric"
              value={rMetric}
              onChange={(e) => {
                const nextMetric = e.target.value as RuleMetric;
                setRMetric(nextMetric);
                if (!editingRuleId) {
                  setRThreshold(
                    computeRecommendedThreshold(nextMetric, rScope, rTargetId)
                  );
                }
              }}
              className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
            >
              <option value="loss_pct">Packet Loss (%)</option>
              <option value="baseline_spike_pct">
                Baseline Spike % (Auto Best-Path)
              </option>
              <option value="latency_p95">High Latency (P95)</option>
              <option value="jitter">Avg Jitter (ms)</option>
              <option value="probe_offline">Probe Offline (sec)</option>
            </select>
          </div>
        </div>

        <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
          {rMetric !== "probe_offline" && (
            <label className="block space-y-1 text-xs">
              <span className="block font-medium text-zinc-300">Rule Scope</span>
              <select
                aria-label="Rule scope"
                value={rScope}
                onChange={(e) => {
                  const nextScope = e.target.value as RuleScope;
                  setRScope(nextScope);
                  if (nextScope !== "target") setRTargetId("");
                  if (nextScope !== "group") setRGroupId("");
                  if (activeProbeCount <= 1 && rQuorum > 1) {
                    setRQuorum(1);
                  }
                  if (!editingRuleId && rMetric === "latency_p95") {
                    setRThreshold(
                      computeRecommendedThreshold(
                        "latency_p95",
                        nextScope,
                        nextScope === "target" ? rTargetId : ""
                      )
                    );
                  }
                }}
                className="w-full rounded border border-border bg-canvas px-2 py-1.5 text-xs text-zinc-100"
              >
                <option value="target">Single Target</option>
                <option value="group">Target Group</option>
                <option value="global">All Targets (Global)</option>
              </select>
            </label>
          )}

          {rMetric !== "probe_offline" && rScope === "target" && (
            <label className="block space-y-1 text-xs">
              <span className="block font-medium text-zinc-300">Target</span>
              <select
                aria-label="Target"
                value={rTargetId}
                onChange={(e) => {
                  const nextId = e.target.value;
                  setRTargetId(nextId);
                  const t = targetMap.get(nextId);
                  if (t) {
                    const cnt = getEffectiveProbeCount(t);
                    if (cnt > 0 && cnt < rQuorum) {
                      setRQuorum(cnt);
                    }
                  }
                  if (!editingRuleId && rMetric === "latency_p95") {
                    setRThreshold(
                      computeRecommendedThreshold("latency_p95", "target", nextId)
                    );
                  }
                }}
                className="w-full rounded border border-border bg-canvas px-2 py-1.5 text-xs text-zinc-100"
              >
                <option value="">Select Target...</option>
                {targets.map((t) => (
                  <option key={t.id} value={t.id}>
                    {t.name}
                    {t.alerts_enabled === false ? " (Monitor Only)" : ""}
                  </option>
                ))}
              </select>
            </label>
          )}

          {rMetric !== "probe_offline" && rScope === "group" && (
            <label className="block space-y-1 text-xs">
              <span className="block font-medium text-zinc-300">Target Group</span>
              <select
                aria-label="Target group"
                value={rGroupId}
                onChange={(e) => setRGroupId(e.target.value)}
                className="w-full rounded border border-border bg-canvas px-2 py-1.5 text-xs text-zinc-100"
              >
                <option value="">Select Group...</option>
                {groups.map((g) => (
                  <option key={g.id} value={g.id}>
                    {g.name}
                  </option>
                ))}
              </select>
            </label>
          )}

          {rMetric !== "probe_offline" && rScope === "global" && (
            <div className="space-y-1 text-xs">
              <span className="block font-medium text-zinc-300">Target Scope</span>
              <div className="flex items-center rounded border border-dashed border-border bg-canvas/50 px-2 py-1.5 text-[11px] text-zinc-400">
                All active targets
              </div>
            </div>
          )}

          <div className="space-y-1 text-xs">
            <div className="flex items-center justify-between gap-1">
              <span className="font-medium text-zinc-300">
                {RULE_METRIC_META[rMetric].thresholdLabel}
              </span>
              {rMetric === "latency_p95" && Number(rThreshold) === 0 && (
                <span
                  data-testid="alert-auto-bestpath-badge"
                  className="rounded bg-cyan-500/15 px-1.5 py-0 font-mono text-[10px] text-cyan-300"
                >
                  AUTO
                </span>
              )}
            </div>
            <div className="relative">
              <NumberInput
                min={0}
                allowDecimal
                emptyFallback={0}
                disabled={!RULE_METRIC_META[rMetric].usesThreshold}
                aria-label="Threshold"
                value={rThreshold}
                onValueChange={setRThreshold}
                placeholder="Threshold"
                className="w-full rounded border border-border bg-canvas px-2 py-1.5 pr-10 text-xs font-mono text-zinc-100 disabled:opacity-50"
              />
              <span className="pointer-events-none absolute right-2 top-1/2 -translate-y-1/2 font-mono text-[10px] text-zinc-400">
                {RULE_METRIC_META[rMetric].usesThreshold
                  ? RULE_METRIC_META[rMetric].unit
                  : "Win"}
              </span>
            </div>
          </div>

          <div className="space-y-1 text-xs">
            <div className="flex items-center justify-between gap-1">
              <span className="font-medium text-zinc-300">Min. Probes</span>
              <span className="font-mono text-[10px] text-zinc-400">
                of {selectedTargetProbeCount ?? activeProbeCount}
              </span>
            </div>
            <div className="relative">
              <NumberInput
                min={1}
                emptyFallback={1}
                aria-label="Quorum min probes"
                value={rQuorum}
                onValueChange={setRQuorum}
                placeholder="Quorum N"
                className="w-full rounded border border-border bg-canvas px-2 py-1.5 pr-12 text-xs font-mono text-zinc-100"
              />
              <span className="pointer-events-none absolute right-2 top-1/2 -translate-y-1/2 font-mono text-[10px] text-zinc-500">
                probes
              </span>
            </div>
          </div>
        </div>

        {rMetric === "latency_p95" && (
          <div
            data-testid="alert-bestpath-helper"
            className="flex flex-wrap items-center justify-between gap-2 rounded border border-cyan-500/35 bg-cyan-500/10 px-2.5 py-2 text-[11px]"
          >
            {rScope === "target" && selectedTarget && selectedBestPath ? (
              <>
                <div className="space-y-0.5 font-mono text-cyan-200">
                  <div>
                    Best-Path:{" "}
                    {selectedBestPath.probeEntries.length > 0
                      ? selectedBestPath.probeEntries
                          .map(
                            (e) =>
                              `${e.probeName} (${
                                e.baselineMs !== null
                                  ? `P25 ${formatMs(e.baselineMs)}`
                                  : "no P25 yet"
                              } → ~${Math.round(e.effectiveWarnMs)} ms)`
                          )
                          .join(" · ")
                      : "No probe assigned"}
                  </div>
                  {selectedTarget.latency_warn_ms > 0 && (
                    <div className="text-[10px] text-amber-200">
                      Target Warn RTT set to {selectedTarget.latency_warn_ms} ms
                    </div>
                  )}
                </div>
                <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                  {selectedBestPath.concreteFillMs !== null && (
                    <button
                      type="button"
                      data-testid="alert-use-bestpath-btn"
                      onClick={() =>
                        setRThreshold(selectedBestPath.concreteFillMs!)
                      }
                      className="rounded border border-cyan-400/50 bg-canvas px-2 py-0.5 font-mono text-cyan-200 hover:bg-cyan-500/20"
                    >
                      Use {selectedBestPath.concreteFillMs} ms
                    </button>
                  )}
                  <button
                    type="button"
                    data-testid="alert-use-auto-btn"
                    onClick={() => setRThreshold(0)}
                    className="rounded border border-border bg-canvas px-2 py-0.5 font-mono text-zinc-200 hover:border-cyan-400/50"
                  >
                    Use 0 (Auto)
                  </button>
                </div>
              </>
            ) : (
              <span className="font-mono text-cyan-200">
                Scope Group / Global (atau pilih target): nilai 0 otomatis memakai Best-Path Warn RTT masing-masing jalur (target + probe).
              </span>
            )}
          </div>
        )}

        {formQuorumTooHigh && (
          <p
            role="status"
            data-testid="alert-quorum-warning"
            className="flex items-center gap-1.5 rounded border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-300"
          >
            <AlertTriangle className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>
              Target &ldquo;{selectedTarget?.name}&rdquo; is only assigned to{" "}
              {selectedTargetProbeCount} probe(s); quorum {rQuorum} will never trigger.
            </span>
          </p>
        )}

        {selectedTarget?.alerts_enabled === false && (
          <p
            role="status"
            data-testid="alert-target-monitor-only-warning"
            className="flex items-center gap-1.5 rounded border border-amber-500/40 bg-amber-500/10 px-2.5 py-1.5 text-[11px] text-amber-300"
          >
            <BellOff className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>
              Target &ldquo;{selectedTarget.name}&rdquo; is set to{" "}
              <strong>Monitoring Only</strong> — alert rules will skip it until &ldquo;Include in Alerting&rdquo; is checked in /targets.
            </span>
          </p>
        )}

        <div className="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
          <label className="flex items-center justify-between gap-2 text-xs text-zinc-400">
            <span>
              {rMetric === "probe_offline" ? "Offline (s):" : "Window (s):"}
            </span>
            <NumberInput
              min={5}
              max={3600}
              emptyFallback={30}
              aria-label="Evaluation window seconds"
              value={rDuration}
              onValueChange={setRDuration}
              className="w-20 rounded border border-border bg-canvas px-2 py-1 font-mono text-zinc-100"
            />
          </label>

          <label className="flex items-center justify-between gap-2 text-xs text-zinc-400">
            <span>Repeat:</span>
            <select
              aria-label="Repeat reminder"
              value={rCooldownSec}
              onChange={(e) => setRCooldownSec(Number(e.target.value))}
              className="rounded border border-border bg-canvas px-2 py-1 text-xs text-zinc-100"
            >
              <option value={0}>Off (Once + OK)</option>
              <option value={300}>Every 5 min</option>
              <option value={900}>Every 15 min</option>
              <option value={1800}>Every 30 min</option>
              <option value={3600}>Every 1 hour</option>
              {![0, 300, 900, 1800, 3600].includes(rCooldownSec) && (
                <option value={rCooldownSec}>Every {rCooldownSec}s</option>
              )}
            </select>
          </label>

          <label className="flex items-center justify-between gap-2 text-xs text-zinc-400">
            <span>Confirm:</span>
            <select
              aria-label="Confirm delay"
              value={rConfirmSec}
              onChange={(e) => setRConfirmSec(Number(e.target.value))}
              className="rounded border border-border bg-canvas px-2 py-1 text-xs text-zinc-100"
            >
              <option value={0}>
                Auto ({defaultConfirmCrit}s Down / {defaultConfirmWarn}s Warn)
              </option>
              <option value={10}>10s (Fast)</option>
              <option value={25}>25s</option>
              <option value={60}>60s</option>
              <option value={120}>2 min</option>
              <option value={300}>5 min</option>
              {![0, 10, 25, 60, 120, 300].includes(rConfirmSec) && (
                <option value={rConfirmSec}>{rConfirmSec}s (custom)</option>
              )}
            </select>
          </label>

          <label className="flex items-center justify-between gap-2 text-xs text-zinc-400">
            <span>Recover:</span>
            <select
              aria-label="Recovery delay"
              value={rRecoverSec}
              onChange={(e) => setRRecoverSec(Number(e.target.value))}
              className="rounded border border-border bg-canvas px-2 py-1 text-xs text-zinc-100"
            >
              <option value={0}>Instant (0s)</option>
              <option value={30}>30s stable</option>
              <option value={45}>45s stable</option>
              <option value={60}>60s stable</option>
              <option value={120}>2 min stable</option>
              {![0, 30, 45, 60, 120].includes(rRecoverSec) && (
                <option value={rRecoverSec}>{rRecoverSec}s (custom)</option>
              )}
            </select>
          </label>
        </div>

        {channels.length > 0 && (
          <div className="space-y-1.5 rounded border border-border/70 bg-canvas/50 p-2.5">
            <p className="text-[11px] text-zinc-400">
              Channel Routing Override (optional — empty inherits{" "}
              <span className="text-zinc-200">Group Default Channels</span> &rarr;{" "}
              <span className="text-zinc-200">All Enabled Channels</span>):
            </p>
            <div className="flex flex-wrap gap-2">
              {channels.map((ch) => {
                const checked = rChannelIds.includes(ch.id);
                return (
                  <label
                    key={ch.id}
                    className={`inline-flex cursor-pointer items-center gap-1.5 rounded border px-2 py-1 text-[11px] ${
                      checked
                        ? "border-cyan-500/60 bg-cyan-500/15 text-cyan-200"
                        : "border-border bg-elevated/40 text-zinc-300"
                    }`}
                  >
                    <input
                      type="checkbox"
                      aria-label={`Route to channel ${ch.name}`}
                      checked={checked}
                      onChange={(e) => {
                        setRChannelIds((prev) =>
                          e.target.checked
                            ? [...prev, ch.id]
                            : prev.filter((id) => id !== ch.id)
                        );
                      }}
                    />
                    <span>{ch.name}</span>
                    <span className="rounded bg-canvas/80 px-1 py-0 font-mono text-[9px] uppercase text-zinc-400">
                      {ch.severity_filter === "critical" ? "CRIT" : "ALL"}
                    </span>
                  </label>
                );
              })}
            </div>
            {RULE_METRIC_META[rMetric].warnOnly &&
              (() => {
                const critChannels = effectiveTargetChannelsForWarning.filter(
                  (c) => c.severity_filter === "critical"
                );
                if (critChannels.length === 0) return null;
                return (
                  <p
                    role="status"
                    data-testid="alert-critical-only-warning"
                    className="flex items-center gap-1.5 rounded border border-amber-500/40 bg-amber-500/10 px-2 py-1 text-[11px] text-amber-200"
                  >
                    <AlertTriangle
                      className="h-3.5 w-3.5 shrink-0"
                      aria-hidden="true"
                    />
                    <span>
                      Channel {critChannels.map((c) => c.name).join(", ")} uses
                      Critical Only (DOWN + OK) and will ignore WARN alerts from{" "}
                      {RULE_METRIC_META[rMetric].shortLabel}.
                    </span>
                  </p>
                );
              })()}
          </div>
        )}

        <div
          data-testid="alert-rule-preview"
          className="rounded border border-emerald-500/35 bg-emerald-500/10 px-2.5 py-2 text-[11px] text-zinc-200"
        >
          <span className="font-mono font-semibold text-emerald-300">
            Trigger Preview:{" "}
          </span>
          <span>
            {(() => {
              const sevLabel =
                rMetric === "probe_offline" ||
                (rMetric === "loss_pct" && Number(rThreshold) >= 50)
                  ? "[DOWN]"
                  : rMetric === "loss_pct"
                  ? "[WARN / DOWN >= 50%]"
                  : "[WARN]";
              const scopeDesc =
                rMetric === "probe_offline"
                  ? "Fleet Probes"
                  : rScope === "target"
                  ? selectedTarget?.name ?? "Selected Target"
                  : rScope === "group"
                  ? groups.find((g) => g.id === rGroupId)?.name ?? "Selected Group"
                  : "All Active Targets";
              const destDesc =
                rChannelIds.length > 0
                  ? rChannelIds
                      .map((cid) => channelMap.get(cid)?.name)
                      .filter(Boolean)
                      .join(", ")
                  : inheritedGroupChannels.length > 0
                  ? `${inheritedGroupChannels.map((c) => c.name).join(", ")} (via Group Default)`
                  : "Group Default → All enabled channels";
              const confirmDesc =
                rConfirmSec === 0
                  ? rMetric === "probe_offline" ||
                    (rMetric === "loss_pct" && Number(rThreshold) >= 50)
                    ? `${defaultConfirmCrit}s (Auto Down)`
                    : `${defaultConfirmWarn}s (Auto Warn)`
                  : `${rConfirmSec}s`;
              return `Send ${sevLabel} to ${destDesc || "All enabled channels"} when ${scopeDesc} hits ${formatRuleConditionSummary(
                rMetric,
                Number(rThreshold) || 0,
                Number(rDuration) || 30
              )} on >= ${rQuorum} probe(s) (confirm ${confirmDesc}, recover ${rRecoverSec}s).`;
            })()}
          </span>
        </div>

        <div className="flex justify-end">
          <button
            type="submit"
            className="inline-flex items-center gap-1 rounded bg-emerald-500 px-3.5 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-emerald-400"
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{editingRuleId ? "Update Rule" : "Add Rule"}</span>
          </button>
        </div>
      </form>

      {rules.length === 0 ? (
        <div className="rounded border border-dashed border-border p-4 text-xs text-zinc-400">
          No alert rules configured yet.
        </div>
      ) : (
        <div className="space-y-2">
          {rules.map((r) => {
            const ruleTarget = r.target_id ? targetMap.get(r.target_id) : undefined;
            const ruleGroup = r.group_id
              ? groupMap.get(r.group_id)
              : ruleTarget?.group_id
              ? groupMap.get(ruleTarget.group_id)
              : undefined;
            const ruleProbeCnt = ruleTarget
              ? getEffectiveProbeCount(ruleTarget)
              : null;
            const quorumUnreachable =
              r.metric !== "probe_offline" &&
              ruleProbeCnt !== null &&
              ruleProbeCnt > 0 &&
              r.quorum_min_probes > ruleProbeCnt;
            const scopeLabel =
              r.metric === "probe_offline"
                ? "FLEET PROBES"
                : r.target_id
                ? `TARGET: ${ruleTarget?.name ?? r.target_id}`
                : r.group_id
                ? `GROUP: ${ruleGroup?.name ?? r.group_id}`
                : "GLOBAL (ALL TARGETS)";
            const routedNames = (r.channel_ids ?? [])
              .map((cid) => channelMap.get(cid)?.name)
              .filter(Boolean);
            const groupDefaultNames =
              routedNames.length === 0 && ruleGroup
                ? (ruleGroup.default_channel_ids ?? [])
                    .map((cid) => channelMap.get(cid)?.name)
                    .filter(Boolean)
                : [];

            return (
              <div
                key={r.id}
                className={`flex items-center justify-between gap-2 rounded border border-border bg-elevated/40 px-3 py-2.5 text-xs ${
                  !r.enabled ? "opacity-60" : ""
                }`}
              >
                <div className="min-w-0 space-y-0.5">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <p className="font-semibold text-zinc-100">{r.name}</p>
                    <span className="rounded border border-border bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
                      {scopeLabel}
                    </span>
                    {!r.enabled && (
                      <span className="rounded bg-zinc-700 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
                        DISABLED
                      </span>
                    )}
                    {quorumUnreachable && (
                      <span className="inline-flex items-center gap-1 rounded border border-amber-500/40 bg-amber-500/10 px-1.5 py-0.5 font-mono text-[10px] text-amber-300">
                        <AlertTriangle className="h-3 w-3" aria-hidden="true" />
                        <span>
                          Quorum {r.quorum_min_probes} &gt; {ruleProbeCnt} probe(s)
                        </span>
                      </span>
                    )}
                  </div>
                  <p className="font-mono text-[11px] text-zinc-400">
                    {formatRuleConditionSummary(
                      r.metric,
                      r.threshold_value,
                      r.duration_sec
                    )}{" "}
                    · {r.duration_sec}s window · quorum {r.quorum_min_probes} · confirm{" "}
                    {(r.confirm_sec ?? 0) === 0
                      ? `auto (${defaultConfirmCrit}s/${defaultConfirmWarn}s)`
                      : `${r.confirm_sec}s`}{" "}
                    · recover {r.recover_sec ?? defaultRecoverSec}s ·{" "}
                    {r.cooldown_sec === 0
                      ? "once + restored"
                      : `repeat ${r.cooldown_sec}s`}
                    {routedNames.length > 0
                      ? ` · to: ${routedNames.join(", ")}`
                      : groupDefaultNames.length > 0
                      ? ` · via group: ${groupDefaultNames.join(", ")}`
                      : ""}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <button
                    type="button"
                    aria-label={`${r.enabled ? "Disable" : "Enable"} rule ${r.name}`}
                    onClick={() => void handleToggleRule(r)}
                    title={r.enabled ? "Disable rule" : "Enable rule"}
                    className={`rounded p-1 ${
                      r.enabled
                        ? "text-emerald-400 hover:bg-emerald-500/10"
                        : "text-zinc-500 hover:bg-zinc-800"
                    }`}
                  >
                    <Power className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    aria-label={`Edit rule ${r.name}`}
                    onClick={() => startEditRule(r)}
                    className="rounded p-1 text-zinc-400 hover:text-cyan-300"
                  >
                    <Pencil className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    aria-label={`Delete rule ${r.name}`}
                    onClick={async () => {
                      await apiRequest(`/api/alerts/rules/${r.id}`, {
                        method: "DELETE",
                      });
                      if (editingRuleId === r.id) resetRuleForm();
                      onStatus(`Deleted alert rule "${r.name}".`);
                      await onReloadAll();
                    }}
                    className="rounded p-1 text-zinc-500 hover:text-rose-400"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
