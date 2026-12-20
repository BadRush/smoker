"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  Bell,
  BellOff,
  FolderKanban,
  Globe,
  Hash,
  Pencil,
  Plus,
  Power,
  Radio,
  Save,
  Send,
  Trash2,
  X,
} from "lucide-react";
import {
  ApiError,
  apiRequest,
  type AlertChannel,
  type AlertRule,
  type DeleteAlertChannelResponse,
  type NotificationRoute,
  type SystemSettings,
  type Target,
  type TargetGroup,
} from "@/lib/api";
import { NumberInput, useSelectOnFocus } from "@/components/ui/NumberInput";

function parseTelegramHint(hint: string): { chatId: string; threadId: string } {
  const parts = hint.split("·").map((s) => s.trim());
  let chatId = "";
  let threadId = "";
  for (const p of parts) {
    if (p.startsWith("chat:")) {
      chatId = p.slice(5).trim();
    } else if (p.startsWith("thread:")) {
      threadId = p.slice(7).trim();
    }
  }
  return { chatId, threadId };
}

type RouteScopeFilter = "all" | "target" | "group" | "default";

interface GroupedScopeRoutes {
  key: string;
  scopeType: "target" | "group" | "default";
  scopeName: string;
  scopeSub?: string;
  routes: NotificationRoute[];
}

export interface SettingsNotificationsTabProps {
  settings: SystemSettings | null;
  channels: AlertChannel[];
  routes: NotificationRoute[];
  rules: AlertRule[];
  groups: TargetGroup[];
  targets: Target[];
  onSettingsUpdated: (next: SystemSettings) => void;
  onReloadAll: () => Promise<void>;
  onStatus: (msg: string | null) => void;
  onError: (msg: string | null) => void;
}

export function SettingsNotificationsTab({
  settings,
  channels,
  routes,
  rules,
  groups,
  targets,
  onSettingsUpdated,
  onReloadAll,
  onStatus,
  onError,
}: SettingsNotificationsTabProps) {
  const alertingEnabled = settings?.alerting_enabled ?? true;
  const [togglingMaster, setTogglingMaster] = useState(false);
  const channelThreadSelect = useSelectOnFocus();
  const routeThreadSelect = useSelectOnFocus();

  // Default Alert Policy
  const [defaultQuorum, setDefaultQuorum] = useState(2);
  const [defConfirmCrit, setDefConfirmCrit] = useState(25);
  const [defConfirmWarn, setDefConfirmWarn] = useState(60);
  const [defRecoverSec, setDefRecoverSec] = useState(45);
  const [savingPolicy, setSavingPolicy] = useState(false);

  // Channel modal state
  const [channelModalOpen, setChannelModalOpen] = useState(false);
  const [editingChannelId, setEditingChannelId] = useState<string | null>(null);
  const [cType, setCType] = useState<"telegram" | "webhook">("telegram");
  const [cName, setCName] = useState("");
  const [cBotToken, setCBotToken] = useState("");
  const [cChatId, setCChatId] = useState("");
  const [cThreadId, setCThreadId] = useState("");
  const [cWebhookUrl, setCWebhookUrl] = useState("");
  const [cSeverityFilter, setCSeverityFilter] = useState<"all" | "critical">("all");
  const [cEnabled, setCEnabled] = useState(true);
  const [channelModalErr, setChannelModalErr] = useState<string | null>(null);
  const [savingChannel, setSavingChannel] = useState(false);
  const [testingChannelId, setTestingChannelId] = useState<string | null>(null);

  // Safe Delete Channel modal
  const [deleteTargetChannel, setDeleteTargetChannel] =
    useState<AlertChannel | null>(null);
  const [deletingChannel, setDeletingChannel] = useState(false);

  // Routing filter & modal state
  const [scopeFilter, setScopeFilter] = useState<RouteScopeFilter>("all");
  const [routeModalOpen, setRouteModalOpen] = useState(false);
  const [editingRouteId, setEditingRouteId] = useState<string | null>(null);
  const [rScopeType, setRScopeType] = useState<"target" | "group" | "default">("group");
  const [rTargetId, setRTargetId] = useState("");
  const [rGroupId, setRGroupId] = useState("");
  const [rChannelId, setRChannelId] = useState("");
  const [rThreadId, setRThreadId] = useState("");
  const [rTopicLabel, setRTopicLabel] = useState("");
  const [rSeverityFilter, setRSeverityFilter] = useState<"inherit" | "all" | "critical">("inherit");
  const [rEnabled, setREnabled] = useState(true);
  const [routeModalErr, setRouteModalErr] = useState<string | null>(null);
  const [savingRoute, setSavingRoute] = useState(false);
  const [testingRouteId, setTestingRouteId] = useState<string | null>(null);

  useEffect(() => {
    if (!settings) return;
    setDefaultQuorum(settings.default_quorum_min ?? 2);
    setDefConfirmCrit(settings.default_confirm_critical_sec ?? 25);
    setDefConfirmWarn(settings.default_confirm_warn_sec ?? 60);
    setDefRecoverSec(settings.default_recover_sec ?? 45);
  }, [settings]);

  const closeChannelModal = useCallback(() => {
    setChannelModalOpen(false);
    setEditingChannelId(null);
    setChannelModalErr(null);
    setCType("telegram");
    setCName("");
    setCBotToken("");
    setCChatId("");
    setCThreadId("");
    setCWebhookUrl("");
    setCSeverityFilter("all");
    setCEnabled(true);
  }, []);

  const closeRouteModal = useCallback(() => {
    setRouteModalOpen(false);
    setEditingRouteId(null);
    setRouteModalErr(null);
    setRScopeType("group");
    setRTargetId("");
    setRGroupId("");
    setRChannelId("");
    setRThreadId("");
    setRTopicLabel("");
    setRSeverityFilter("inherit");
    setREnabled(true);
  }, []);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (deleteTargetChannel) {
        e.preventDefault();
        setDeleteTargetChannel(null);
      } else if (routeModalOpen) {
        e.preventDefault();
        closeRouteModal();
      } else if (channelModalOpen) {
        e.preventDefault();
        closeChannelModal();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [
    deleteTargetChannel,
    routeModalOpen,
    channelModalOpen,
    closeRouteModal,
    closeChannelModal,
  ]);

  const channelById = useMemo(() => {
    const m = new Map<string, AlertChannel>();
    for (const ch of channels) m.set(ch.id, ch);
    return m;
  }, [channels]);

  const groupById = useMemo(() => {
    const m = new Map<string, TargetGroup>();
    for (const g of groups) m.set(g.id, g);
    return m;
  }, [groups]);

  const targetById = useMemo(() => {
    const m = new Map<string, Target>();
    for (const t of targets) m.set(t.id, t);
    return m;
  }, [targets]);

  const channelImpactMap = useMemo(() => {
    const map = new Map<
      string,
      {
        routes: NotificationRoute[];
        groups: TargetGroup[];
        exclusiveRules: AlertRule[];
        sharedRules: AlertRule[];
      }
    >();
    for (const ch of channels) {
      const refRoutes = routes.filter((r) => r.channel_id === ch.id);
      const refGroups = groups.filter((g) =>
        (g.default_channel_ids ?? []).includes(ch.id)
      );
      const refRules = rules.filter((r) => (r.channel_ids ?? []).includes(ch.id));
      const exclusiveRules = refRules.filter((r) => (r.channel_ids ?? []).length === 1);
      const sharedRules = refRules.filter((r) => (r.channel_ids ?? []).length > 1);
      map.set(ch.id, {
        routes: refRoutes,
        groups: refGroups,
        exclusiveRules,
        sharedRules,
      });
    }
    return map;
  }, [channels, routes, groups, rules]);

  const scopeCounts = useMemo(() => {
    let target = 0;
    let group = 0;
    let def = 0;
    for (const r of routes) {
      if (r.scope_type === "target") target++;
      else if (r.scope_type === "group") group++;
      else def++;
    }
    return { all: routes.length, target, group, default: def };
  }, [routes]);

  const groupedRoutes = useMemo<GroupedScopeRoutes[]>(() => {
    const filtered =
      scopeFilter === "all"
        ? routes
        : routes.filter((r) => r.scope_type === scopeFilter);

    const order: Record<string, number> = { target: 0, group: 1, default: 2 };
    const bucketMap = new Map<string, GroupedScopeRoutes>();

    for (const r of filtered) {
      const scopeId =
        r.scope_type === "target"
          ? r.target_id ?? "unknown"
          : r.scope_type === "group"
          ? r.group_id ?? "unknown"
          : "default";
      const key = `${r.scope_type}:${scopeId}`;
      let bucket = bucketMap.get(key);
      if (!bucket) {
        let scopeName = "Unmatched Fallback";
        let scopeSub: string | undefined;
        if (r.scope_type === "target") {
          const t = r.target_id ? targetById.get(r.target_id) : undefined;
          scopeName = t?.name ?? "Unknown Target";
          scopeSub = t?.host;
        } else if (r.scope_type === "group") {
          const g = r.group_id ? groupById.get(r.group_id) : undefined;
          scopeName = g?.name ?? "Unknown Group";
        }
        bucket = {
          key,
          scopeType: r.scope_type,
          scopeName,
          scopeSub,
          routes: [],
        };
        bucketMap.set(key, bucket);
      }
      bucket.routes.push(r);
    }

    return Array.from(bucketMap.values()).sort((a, b) => {
      const oa = order[a.scopeType] ?? 9;
      const ob = order[b.scopeType] ?? 9;
      if (oa !== ob) return oa - ob;
      return a.scopeName.localeCompare(b.scopeName);
    });
  }, [routes, scopeFilter, targetById, groupById]);

  const selectedRouteChannel = rChannelId ? channelById.get(rChannelId) : undefined;

  async function handleToggleMasterAlerting() {
    onStatus(null);
    onError(null);
    setTogglingMaster(true);
    const nextEnabled = !alertingEnabled;
    try {
      const updated = await apiRequest<SystemSettings>("/api/alerts/status", {
        method: "PUT",
        body: JSON.stringify({ alerting_enabled: nextEnabled }),
      });
      onSettingsUpdated(updated);
      onStatus(
        nextEnabled ? "Master Alerting enabled." : "Master Alerting paused."
      );
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to toggle alerting status"
      );
    } finally {
      setTogglingMaster(false);
    }
  }

  async function handleSavePolicy(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    setSavingPolicy(true);
    try {
      const updated = await apiRequest<SystemSettings>("/api/settings", {
        method: "PUT",
        body: JSON.stringify({
          default_quorum_min: Number(defaultQuorum),
          default_confirm_critical_sec: Number(defConfirmCrit),
          default_confirm_warn_sec: Number(defConfirmWarn),
          default_recover_sec: Number(defRecoverSec),
        }),
      });
      onSettingsUpdated(updated);
      onStatus("Default alert policy saved.");
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to save default alert policy"
      );
    } finally {
      setSavingPolicy(false);
    }
  }

  function openAddChannelModal() {
    closeChannelModal();
    setChannelModalOpen(true);
  }

  function openEditChannelModal(ch: AlertChannel) {
    setEditingChannelId(ch.id);
    setCType(ch.type);
    setCName(ch.name);
    setCBotToken("");
    setCWebhookUrl("");
    setCSeverityFilter(ch.severity_filter === "critical" ? "critical" : "all");
    setCEnabled(ch.enabled);
    setChannelModalErr(null);
    if (ch.type === "telegram") {
      const parsed = parseTelegramHint(ch.config_hint);
      setCChatId(parsed.chatId);
      setCThreadId(parsed.threadId);
    } else {
      setCChatId("");
      setCThreadId("");
    }
    setChannelModalOpen(true);
  }

  async function handleSaveChannel(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    setChannelModalErr(null);
    const trimmedThreadId = cThreadId.trim();
    if (
      cType === "telegram" &&
      trimmedThreadId !== "" &&
      !/^[1-9]\d*$/.test(trimmedThreadId)
    ) {
      const msg = "Telegram Thread ID must be a positive integer.";
      setChannelModalErr(msg);
      return;
    }

    setSavingChannel(true);
    try {
      if (editingChannelId) {
        const existingCh = channels.find((c) => c.id === editingChannelId);
        const includeSeverity =
          cSeverityFilter !== (existingCh?.severity_filter ?? "all") ||
          Boolean(existingCh?.severity_filter);
        await apiRequest(`/api/alerts/channels/${editingChannelId}`, {
          method: "PUT",
          body: JSON.stringify({
            name: cName.trim(),
            bot_token: cBotToken.trim() || undefined,
            chat_id:
              cType === "telegram" ? cChatId.trim() || undefined : undefined,
            thread_id:
              cType === "telegram"
                ? trimmedThreadId !== ""
                  ? Number(trimmedThreadId)
                  : null
                : undefined,
            webhook_url:
              cType === "webhook" ? cWebhookUrl.trim() || undefined : undefined,
            ...(includeSeverity ? { severity_filter: cSeverityFilter } : {}),
            enabled: cEnabled,
          }),
        });
        onStatus("Notification channel updated.");
      } else {
        await apiRequest("/api/alerts/channels", {
          method: "POST",
          body: JSON.stringify({
            type: cType,
            name: cName.trim(),
            bot_token: cBotToken.trim(),
            chat_id: cChatId.trim(),
            thread_id:
              cType === "telegram" && trimmedThreadId !== ""
                ? Number(trimmedThreadId)
                : undefined,
            webhook_url: cWebhookUrl.trim(),
            ...(cSeverityFilter !== "all"
              ? { severity_filter: cSeverityFilter }
              : {}),
            enabled: true,
          }),
        });
        onStatus("Notification channel saved.");
      }
      closeChannelModal();
      await onReloadAll();
    } catch (err) {
      setChannelModalErr(
        err instanceof ApiError ? err.detail : "Failed to save channel"
      );
    } finally {
      setSavingChannel(false);
    }
  }

  async function handleToggleChannel(ch: AlertChannel) {
    onStatus(null);
    onError(null);
    try {
      await apiRequest(`/api/alerts/channels/${ch.id}`, {
        method: "PUT",
        body: JSON.stringify({ enabled: !ch.enabled }),
      });
      await onReloadAll();
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to toggle channel"
      );
    }
  }

  async function handleTestChannel(id: string) {
    onStatus(null);
    onError(null);
    setTestingChannelId(id);
    try {
      const res = await apiRequest<{ ok: boolean; message: string }>(
        `/api/alerts/channels/${id}/test`,
        { method: "POST" }
      );
      onStatus(res.message);
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Test delivery failed");
    } finally {
      setTestingChannelId(null);
    }
  }

  async function handleConfirmDeleteChannel() {
    if (!deleteTargetChannel) return;
    onStatus(null);
    onError(null);
    setDeletingChannel(true);
    try {
      const res = await apiRequest<DeleteAlertChannelResponse>(
        `/api/alerts/channels/${deleteTargetChannel.id}`,
        { method: "DELETE" }
      );
      if (editingChannelId === deleteTargetChannel.id) {
        closeChannelModal();
      }
      const parts = [`Deleted channel "${deleteTargetChannel.name}".`];
      if ((res?.affected_routes_count ?? 0) > 0) {
        parts.push(`Removed ${res.affected_routes_count} routing rule(s).`);
      }
      if (res?.updated_group_count > 0) {
        parts.push(`Cleaned ${res.updated_group_count} group default(s).`);
      }
      if (res?.disabled_rule_names?.length > 0) {
        parts.push(
          `Auto-disabled exclusive rule(s): ${res.disabled_rule_names.join(", ")}.`
        );
      } else if (res?.updated_rule_count > 0) {
        parts.push(`Updated ${res.updated_rule_count} alert rule(s).`);
      }
      setDeleteTargetChannel(null);
      onStatus(parts.join(" "));
      await onReloadAll();
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to delete channel"
      );
    } finally {
      setDeletingChannel(false);
    }
  }

  function openAddRouteModal(presetScope?: "target" | "group" | "default") {
    closeRouteModal();
    const initialScope =
      presetScope ?? (groups.length > 0 ? "group" : targets.length > 0 ? "target" : "default");
    setRScopeType(initialScope);
    if (initialScope === "group" && groups.length > 0) {
      setRGroupId(groups[0].id);
    } else if (initialScope === "target" && targets.length > 0) {
      setRTargetId(targets[0].id);
    }
    if (channels.length > 0) {
      setRChannelId(channels[0].id);
    }
    setRouteModalOpen(true);
  }

  function openEditRouteModal(route: NotificationRoute) {
    setEditingRouteId(route.id);
    setRScopeType(route.scope_type);
    setRTargetId(route.target_id ?? "");
    setRGroupId(route.group_id ?? "");
    setRChannelId(route.channel_id);
    setRThreadId(route.telegram_thread_id ? String(route.telegram_thread_id) : "");
    setRTopicLabel(route.topic_label ?? "");
    setRSeverityFilter(route.severity_filter ?? "inherit");
    setREnabled(route.enabled);
    setRouteModalErr(null);
    setRouteModalOpen(true);
  }

  async function handleSaveRoute(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    setRouteModalErr(null);

    if (rScopeType === "group" && !rGroupId) {
      setRouteModalErr("Select a target group.");
      return;
    }
    if (rScopeType === "target" && !rTargetId) {
      setRouteModalErr("Select a target.");
      return;
    }
    if (!rChannelId) {
      setRouteModalErr("Select a notification channel.");
      return;
    }

    const ch = channelById.get(rChannelId);
    const trimmedThread = rThreadId.trim();
    if (
      ch?.type === "telegram" &&
      trimmedThread !== "" &&
      !/^[1-9]\d*$/.test(trimmedThread)
    ) {
      setRouteModalErr("Topic Thread ID must be a positive integer.");
      return;
    }

    setSavingRoute(true);
    try {
      const payload = {
        scope_type: rScopeType,
        target_id: rScopeType === "target" ? rTargetId : null,
        group_id: rScopeType === "group" ? rGroupId : null,
        channel_id: rChannelId,
        telegram_thread_id:
          ch?.type === "telegram" && trimmedThread !== ""
            ? Number(trimmedThread)
            : null,
        topic_label: rTopicLabel.trim(),
        severity_filter: rSeverityFilter,
        enabled: rEnabled,
      };
      if (editingRouteId) {
        await apiRequest(`/api/alerts/routes/${editingRouteId}`, {
          method: "PUT",
          body: JSON.stringify(payload),
        });
        onStatus("Alert route updated.");
      } else {
        await apiRequest("/api/alerts/routes", {
          method: "POST",
          body: JSON.stringify(payload),
        });
        onStatus("Alert route saved.");
      }
      closeRouteModal();
      await onReloadAll();
    } catch (err) {
      setRouteModalErr(
        err instanceof ApiError ? err.detail : "Failed to save alert route"
      );
    } finally {
      setSavingRoute(false);
    }
  }

  async function handleToggleRoute(route: NotificationRoute) {
    onStatus(null);
    onError(null);
    try {
      await apiRequest(`/api/alerts/routes/${route.id}`, {
        method: "PUT",
        body: JSON.stringify({ enabled: !route.enabled }),
      });
      await onReloadAll();
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Failed to toggle route");
    }
  }

  async function handleTestRoute(route: NotificationRoute) {
    onStatus(null);
    onError(null);
    setTestingRouteId(route.id);
    try {
      const res = await apiRequest<{ ok: boolean; message: string }>(
        `/api/alerts/routes/${route.id}/test`,
        { method: "POST" }
      );
      onStatus(res.message);
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Route test delivery failed");
    } finally {
      setTestingRouteId(null);
    }
  }

  async function handleDeleteRoute(route: NotificationRoute) {
    onStatus(null);
    onError(null);
    try {
      await apiRequest(`/api/alerts/routes/${route.id}`, { method: "DELETE" });
      onStatus("Alert route deleted.");
      await onReloadAll();
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Failed to delete route");
    }
  }

  const deleteImpact = deleteTargetChannel
    ? channelImpactMap.get(deleteTargetChannel.id)
    : undefined;

  return (
    <div className="space-y-4">
      {/* Compact Single-Row Top Control Bar */}
      <div className="rounded-lg border border-border bg-surface px-4 py-3">
        <div className="flex flex-wrap items-center justify-between gap-4">
          {/* Left: Master Alerting Switch */}
          <div className="flex items-center gap-3">
            <div className="flex items-center gap-2">
              {alertingEnabled ? (
                <Bell className="h-4 w-4 text-emerald-400" aria-hidden="true" />
              ) : (
                <BellOff className="h-4 w-4 text-amber-400" aria-hidden="true" />
              )}
              <span className="text-xs font-semibold text-zinc-100">
                Master Alerting
              </span>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={alertingEnabled}
              aria-label="Toggle master alerting"
              data-testid="settings-alerting-master-toggle"
              disabled={togglingMaster}
              onClick={() => void handleToggleMasterAlerting()}
              className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[11px] font-mono font-semibold transition-colors disabled:opacity-50 ${
                alertingEnabled
                  ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-300 hover:bg-emerald-500/25"
                  : "border-amber-500/50 bg-amber-500/15 text-amber-200 hover:bg-amber-500/25"
              }`}
            >
              <span
                className={`inline-block h-1.5 w-1.5 rounded-full ${
                  alertingEnabled ? "bg-emerald-400" : "bg-amber-400"
                }`}
              />
              <span>{alertingEnabled ? "Alerting: ON" : "Alerting: OFF"}</span>
            </button>
          </div>

          {/* Right: Inline Default Alert Policy */}
          <form
            onSubmit={handleSavePolicy}
            className="flex flex-wrap items-center gap-2.5"
          >
            <span className="hidden text-[11px] font-semibold uppercase tracking-wider text-zinc-500 2xl:inline">
              Default Policy
            </span>
            <label className="inline-flex items-center gap-1.5 text-[11px] text-zinc-400">
              <span>Default Quorum</span>
              <NumberInput
                id="policy-def-quorum"
                min={1}
                emptyFallback={2}
                value={defaultQuorum}
                onValueChange={setDefaultQuorum}
                className="w-14 rounded border border-border bg-canvas px-2 py-1 text-center font-mono text-xs text-zinc-100"
              />
            </label>
            <label className="inline-flex items-center gap-1.5 text-[11px] text-zinc-400">
              <span>Down Confirm (s)</span>
              <NumberInput
                id="policy-confirm-crit"
                min={0}
                max={3600}
                emptyFallback={25}
                value={defConfirmCrit}
                onValueChange={setDefConfirmCrit}
                className="w-16 rounded border border-border bg-canvas px-2 py-1 text-center font-mono text-xs text-zinc-100"
              />
            </label>
            <label className="inline-flex items-center gap-1.5 text-[11px] text-zinc-400">
              <span>Warn Confirm (s)</span>
              <NumberInput
                id="policy-confirm-warn"
                min={0}
                max={3600}
                emptyFallback={60}
                value={defConfirmWarn}
                onValueChange={setDefConfirmWarn}
                className="w-16 rounded border border-border bg-canvas px-2 py-1 text-center font-mono text-xs text-zinc-100"
              />
            </label>
            <label className="inline-flex items-center gap-1.5 text-[11px] text-zinc-400">
              <span>Recover Hold (s)</span>
              <NumberInput
                id="policy-recover-sec"
                min={0}
                max={3600}
                emptyFallback={45}
                value={defRecoverSec}
                onValueChange={setDefRecoverSec}
                className="w-16 rounded border border-border bg-canvas px-2 py-1 text-center font-mono text-xs text-zinc-100"
              />
            </label>
            <button
              type="submit"
              disabled={savingPolicy}
              className="inline-flex items-center gap-1.5 rounded-md bg-emerald-500 px-3 py-1 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
            >
              <Save className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{savingPolicy ? "Saving..." : "Save Default Policy"}</span>
            </button>
          </form>
        </div>

        {!alertingEnabled && (
          <div
            data-testid="settings-alerting-paused-banner"
            className="mt-3 rounded border border-amber-500/40 bg-amber-500/10 px-3 py-1.5 text-xs text-amber-200"
          >
            Alerting is paused globally. Probes and live graphs continue without sending notifications.
          </div>
        )}
      </div>

      {/* Wide 2-Column Main Workspace */}
      <div className="grid gap-5 xl:grid-cols-12">
        {/* LEFT COLUMN: Notification Channels */}
        <section className="rounded-lg border border-border bg-surface p-4 space-y-3 xl:col-span-5">
          <div className="flex items-center justify-between gap-2 border-b border-border pb-3">
            <div className="flex items-center gap-2">
              <h2 className="text-sm font-semibold text-zinc-100">
                Notification Channels
              </h2>
              <span className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
                {channels.length}
              </span>
            </div>
            <button
              type="button"
              data-testid="add-channel-btn"
              onClick={openAddChannelModal}
              className="inline-flex items-center gap-1.5 rounded-md bg-emerald-500 px-2.5 py-1 text-xs font-semibold text-zinc-950 hover:bg-emerald-400"
            >
              <Plus className="h-3.5 w-3.5" aria-hidden="true" />
              <span>Add Channel</span>
            </button>
          </div>

          <div className="space-y-2">
            {channels.map((ch) => {
              const impact = channelImpactMap.get(ch.id);
              const routeCount = impact?.routes.length ?? 0;
              return (
                <div
                  key={ch.id}
                  data-testid={`channel-card-${ch.id}`}
                  className="rounded-md border border-border bg-canvas/70 px-3 py-2.5"
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="truncate text-xs font-semibold text-zinc-100">
                          {ch.name}
                        </span>
                        <span className="rounded bg-elevated px-1.5 py-0.5 font-mono text-[10px] uppercase text-zinc-300">
                          {ch.type}
                        </span>
                        <span
                          className={`rounded px-1.5 py-0.5 font-mono text-[10px] ${
                            ch.severity_filter === "critical"
                              ? "bg-rose-500/15 text-rose-300"
                              : "bg-emerald-500/10 text-emerald-300"
                          }`}
                        >
                          {ch.severity_filter === "critical" ? "Critical" : "All"}
                        </span>
                        {!ch.enabled && (
                          <span className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[10px] text-zinc-500">
                            OFF
                          </span>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-2 font-mono text-[11px] text-zinc-400">
                        <span className="truncate">{ch.config_hint}</span>
                        {routeCount > 0 && (
                          <span className="rounded border border-border bg-surface px-1.5 py-0 text-[10px] text-cyan-300">
                            {routeCount} {routeCount === 1 ? "route" : "routes"}
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="flex shrink-0 items-center gap-1">
                      <button
                        type="button"
                        disabled={testingChannelId === ch.id}
                        aria-label={`Test channel ${ch.name}`}
                        onClick={() => void handleTestChannel(ch.id)}
                        className="inline-flex items-center gap-1 rounded border border-border px-2 py-1 text-[11px] text-zinc-200 hover:bg-elevated disabled:opacity-50"
                      >
                        <Send className="h-3 w-3" aria-hidden="true" />
                        <span>{testingChannelId === ch.id ? "..." : "Test"}</span>
                      </button>
                      <button
                        type="button"
                        aria-label={`Toggle channel ${ch.name}`}
                        onClick={() => void handleToggleChannel(ch)}
                        title={ch.enabled ? "Disable channel" : "Enable channel"}
                        className={`rounded border p-1 ${
                          ch.enabled
                            ? "border-emerald-500/40 text-emerald-300 hover:bg-emerald-500/10"
                            : "border-border text-zinc-500 hover:bg-elevated"
                        }`}
                      >
                        <Power className="h-3 w-3" aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        aria-label={`Edit channel ${ch.name}`}
                        onClick={() => openEditChannelModal(ch)}
                        title="Edit channel"
                        className="rounded border border-border p-1 text-zinc-300 hover:bg-elevated"
                      >
                        <Pencil className="h-3 w-3" aria-hidden="true" />
                      </button>
                      <button
                        type="button"
                        aria-label={`Delete channel ${ch.name}`}
                        onClick={() => setDeleteTargetChannel(ch)}
                        title="Delete channel"
                        className="rounded border border-rose-500/30 p-1 text-rose-400 hover:bg-rose-500/10"
                      >
                        <Trash2 className="h-3 w-3" aria-hidden="true" />
                      </button>
                    </div>
                  </div>
                </div>
              );
            })}

            {channels.length === 0 && (
              <div className="rounded-md border border-dashed border-border bg-canvas/40 px-4 py-8 text-center text-xs text-zinc-500">
                No channels configured. Click <span className="text-zinc-300">Add Channel</span> to connect Telegram or Webhook.
              </div>
            )}
          </div>
        </section>

        {/* RIGHT COLUMN: Alert Routing & Topics */}
        <section className="rounded-lg border border-border bg-surface p-4 space-y-3 xl:col-span-7">
          <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border pb-3">
            <div className="flex items-center gap-2">
              <h2 className="text-sm font-semibold text-zinc-100">
                Alert Routing &amp; Topics
              </h2>
              <span className="rounded bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
                {routes.length}
              </span>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <div
                role="group"
                aria-label="Filter routes by scope"
                className="inline-flex items-center rounded-md border border-border bg-canvas p-0.5 text-[11px]"
              >
                {(
                  [
                    { key: "all", label: `All (${scopeCounts.all})` },
                    { key: "target", label: `Target (${scopeCounts.target})` },
                    { key: "group", label: `Group (${scopeCounts.group})` },
                    { key: "default", label: `Default (${scopeCounts.default})` },
                  ] as const
                ).map((item) => (
                  <button
                    key={item.key}
                    type="button"
                    data-testid={`route-filter-${item.key}`}
                    onClick={() => setScopeFilter(item.key)}
                    className={`rounded px-2 py-0.5 font-medium transition-colors ${
                      scopeFilter === item.key
                        ? "bg-emerald-500/20 text-emerald-200"
                        : "text-zinc-400 hover:text-zinc-200"
                    }`}
                  >
                    {item.label}
                  </button>
                ))}
              </div>

              <button
                type="button"
                data-testid="add-route-btn"
                disabled={channels.length === 0}
                onClick={() => openAddRouteModal()}
                title={
                  channels.length === 0
                    ? "Create a notification channel first"
                    : "Add routing rule"
                }
                className="inline-flex items-center gap-1.5 rounded-md bg-cyan-500 px-2.5 py-1 text-xs font-semibold text-zinc-950 hover:bg-cyan-400 disabled:cursor-not-allowed disabled:opacity-45"
              >
                <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                <span>Add Route</span>
              </button>
            </div>
          </div>

          {/* Crisp 1-line Priority Strip */}
          <div className="flex flex-wrap items-center gap-1.5 font-mono text-[10px] text-zinc-400">
            <span className="uppercase tracking-wider text-zinc-500">Priority:</span>
            <span className="rounded border border-cyan-500/30 bg-cyan-500/10 px-1.5 py-0.5 text-cyan-300">
              Target
            </span>
            <span>&rarr;</span>
            <span className="rounded border border-indigo-500/30 bg-indigo-500/10 px-1.5 py-0.5 text-indigo-300">
              Group
            </span>
            <span>&rarr;</span>
            <span className="rounded border border-zinc-700 bg-canvas px-1.5 py-0.5 text-zinc-300">
              Default
            </span>
            <span>&rarr;</span>
            <span className="text-zinc-500">All Channels</span>
          </div>

          <div className="space-y-2.5" data-testid="routes-list">
            {groupedRoutes.map((bucket) => (
              <div
                key={bucket.key}
                className="rounded-md border border-border bg-canvas/60 overflow-hidden"
              >
                {/* Scope Group Header */}
                <div className="flex items-center justify-between gap-2 border-b border-border/70 bg-elevated/40 px-3 py-1.5">
                  <div className="flex min-w-0 items-center gap-2">
                    {bucket.scopeType === "target" ? (
                      <Radio className="h-3.5 w-3.5 shrink-0 text-cyan-400" aria-hidden="true" />
                    ) : bucket.scopeType === "group" ? (
                      <FolderKanban className="h-3.5 w-3.5 shrink-0 text-indigo-400" aria-hidden="true" />
                    ) : (
                      <Globe className="h-3.5 w-3.5 shrink-0 text-zinc-400" aria-hidden="true" />
                    )}
                    <span
                      className={`rounded px-1.5 py-0 font-mono text-[10px] font-semibold uppercase ${
                        bucket.scopeType === "target"
                          ? "bg-cyan-500/15 text-cyan-300"
                          : bucket.scopeType === "group"
                          ? "bg-indigo-500/15 text-indigo-300"
                          : "bg-zinc-800 text-zinc-300"
                      }`}
                    >
                      {bucket.scopeType}
                    </span>
                    <span className="truncate text-xs font-semibold text-zinc-100">
                      {bucket.scopeName}
                    </span>
                    {bucket.scopeSub && (
                      <span className="hidden truncate font-mono text-[11px] text-zinc-500 sm:inline">
                        {bucket.scopeSub}
                      </span>
                    )}
                  </div>
                  <span className="font-mono text-[10px] text-zinc-500">
                    {bucket.routes.length}{" "}
                    {bucket.routes.length === 1 ? "destination" : "destinations"}
                  </span>
                </div>

                {/* Destinations inside this scope */}
                <div className="divide-y divide-border/60">
                  {bucket.routes.map((rt) => {
                    const ch = channelById.get(rt.channel_id);
                    const chName = ch?.name ?? "Deleted Channel";
                    const effSev =
                      rt.severity_filter === "inherit"
                        ? ch?.severity_filter === "critical"
                          ? "Inherit (Critical)"
                          : "Inherit (All)"
                        : rt.severity_filter === "critical"
                        ? "Critical"
                        : "All";
                    const isCriticalOnly =
                      rt.severity_filter === "critical" ||
                      (rt.severity_filter === "inherit" &&
                        ch?.severity_filter === "critical");

                    return (
                      <div
                        key={rt.id}
                        data-testid={`route-row-${rt.id}`}
                        className={`flex flex-wrap items-center justify-between gap-2 px-3 py-2 ${
                          rt.enabled ? "" : "opacity-55"
                        }`}
                      >
                        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
                          <span className="text-xs font-medium text-zinc-100">
                            {chName}
                          </span>
                          {ch?.type === "telegram" && (
                            <span className="inline-flex items-center gap-1 rounded border border-cyan-500/30 bg-cyan-500/10 px-1.5 py-0.5 font-mono text-[10px] text-cyan-200">
                              <Hash className="h-2.5 w-2.5" aria-hidden="true" />
                              {rt.topic_label && rt.telegram_thread_id
                                ? `${rt.topic_label} · thread:${rt.telegram_thread_id}`
                                : rt.topic_label
                                ? rt.topic_label
                                : rt.telegram_thread_id
                                ? `thread:${rt.telegram_thread_id}`
                                : "default thread"}
                            </span>
                          )}
                          {ch?.type === "webhook" && rt.topic_label && (
                            <span className="rounded border border-border bg-surface px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
                              #{rt.topic_label}
                            </span>
                          )}
                          <span
                            className={`rounded px-1.5 py-0.5 font-mono text-[10px] ${
                              isCriticalOnly
                                ? "bg-rose-500/15 text-rose-300"
                                : "bg-emerald-500/10 text-emerald-300"
                            }`}
                          >
                            {effSev}
                          </span>
                          {!rt.enabled && (
                            <span className="rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[10px] text-zinc-500">
                              OFF
                            </span>
                          )}
                        </div>

                        <div className="flex shrink-0 items-center gap-1">
                          <button
                            type="button"
                            disabled={testingRouteId === rt.id}
                            aria-label={`Test route ${bucket.scopeName} to ${chName}`}
                            onClick={() => void handleTestRoute(rt)}
                            className="inline-flex items-center gap-1 rounded border border-border px-2 py-1 text-[11px] text-zinc-200 hover:bg-elevated disabled:opacity-50"
                          >
                            <Send className="h-3 w-3" aria-hidden="true" />
                            <span>{testingRouteId === rt.id ? "..." : "Test"}</span>
                          </button>
                          <button
                            type="button"
                            aria-label={`Toggle route ${rt.id}`}
                            onClick={() => void handleToggleRoute(rt)}
                            title={rt.enabled ? "Disable route" : "Enable route"}
                            className={`rounded border p-1 ${
                              rt.enabled
                                ? "border-emerald-500/40 text-emerald-300 hover:bg-emerald-500/10"
                                : "border-border text-zinc-500 hover:bg-elevated"
                            }`}
                          >
                            <Power className="h-3 w-3" aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            aria-label={`Edit route ${rt.id}`}
                            onClick={() => openEditRouteModal(rt)}
                            title="Edit route"
                            className="rounded border border-border p-1 text-zinc-300 hover:bg-elevated"
                          >
                            <Pencil className="h-3 w-3" aria-hidden="true" />
                          </button>
                          <button
                            type="button"
                            aria-label={`Delete route ${rt.id}`}
                            onClick={() => void handleDeleteRoute(rt)}
                            title="Delete route"
                            className="rounded border border-rose-500/30 p-1 text-rose-400 hover:bg-rose-500/10"
                          >
                            <Trash2 className="h-3 w-3" aria-hidden="true" />
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              </div>
            ))}

            {groupedRoutes.length === 0 && (
              <div className="rounded-md border border-dashed border-border bg-canvas/40 px-4 py-8 text-center text-xs text-zinc-500 space-y-2">
                <div>
                  {routes.length === 0
                    ? "No topic or scope routes configured — alerts broadcast to all enabled channels."
                    : "No routes match this scope filter."}
                </div>
                {routes.length === 0 && channels.length > 0 && (
                  <button
                    type="button"
                    onClick={() => openAddRouteModal()}
                    className="inline-flex items-center gap-1 rounded border border-cyan-500/40 bg-cyan-500/10 px-2.5 py-1 text-xs font-medium text-cyan-200 hover:bg-cyan-500/20"
                  >
                    <Plus className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>Add First Route</span>
                  </button>
                )}
              </div>
            )}
          </div>
        </section>
      </div>

      {/* Add / Edit Channel Modal */}
      {channelModalOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm"
          onClick={closeChannelModal}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="channel-modal-title"
            data-testid="channel-modal"
            className="w-full max-w-lg rounded-lg border border-border bg-surface p-5 shadow-2xl space-y-4"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-2 border-b border-border pb-3">
              <h3
                id="channel-modal-title"
                className="text-sm font-semibold text-zinc-100"
              >
                {editingChannelId ? "Edit Notification Channel" : "Add Notification Channel"}
              </h3>
              <button
                type="button"
                aria-label="Close channel modal"
                onClick={closeChannelModal}
                className="rounded p-1 text-zinc-400 hover:bg-elevated hover:text-zinc-100"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>

            {channelModalErr && (
              <div
                role="alert"
                className="rounded border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs text-rose-300"
              >
                {channelModalErr}
              </div>
            )}

            <form onSubmit={handleSaveChannel} className="space-y-3">
              <div className="grid gap-3 sm:grid-cols-2">
                <div>
                  <label className="mb-1 block text-xs text-zinc-300">Type</label>
                  <select
                    aria-label="Channel type"
                    disabled={Boolean(editingChannelId)}
                    value={cType}
                    onChange={(e) =>
                      setCType(e.target.value as "telegram" | "webhook")
                    }
                    className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100 disabled:opacity-60"
                  >
                    <option value="telegram">Telegram Bot</option>
                    <option value="webhook">Discord / Webhook</option>
                  </select>
                </div>
                <div>
                  <label className="mb-1 block text-xs text-zinc-300">
                    Default Severity
                  </label>
                  <select
                    aria-label="Channel severity filter"
                    value={cSeverityFilter}
                    onChange={(e) =>
                      setCSeverityFilter(e.target.value as "all" | "critical")
                    }
                    className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
                  >
                    <option value="all">All Alerts (WARN + DOWN + OK)</option>
                    <option value="critical">Critical Only (DOWN + OK)</option>
                  </select>
                </div>
              </div>

              <div>
                <label className="mb-1 block text-xs text-zinc-300">Name</label>
                <input
                  type="text"
                  required
                  placeholder="e.g. Internal NOC Bot or Client VIP Bot"
                  aria-label="Channel name"
                  value={cName}
                  onChange={(e) => setCName(e.target.value)}
                  className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
                />
              </div>

              {cType === "telegram" ? (
                <div className="space-y-3">
                  <div>
                    <label className="mb-1 block text-xs text-zinc-300">
                      Bot Token
                    </label>
                    <input
                      type="password"
                      required={!editingChannelId}
                      placeholder={
                        editingChannelId ? "Leave blank to keep existing" : "123456:ABC..."
                      }
                      aria-label="Telegram bot token"
                      value={cBotToken}
                      onChange={(e) => setCBotToken(e.target.value)}
                      className="w-full rounded border border-border bg-canvas px-3 py-1.5 font-mono text-xs text-zinc-100"
                    />
                  </div>
                  <div className="grid gap-3 sm:grid-cols-2">
                    <div>
                      <label className="mb-1 block text-xs text-zinc-300">
                        Chat ID
                      </label>
                      <input
                        type="text"
                        required={!editingChannelId}
                        placeholder="-1001234567890"
                        aria-label="Telegram chat ID"
                        value={cChatId}
                        onChange={(e) => setCChatId(e.target.value)}
                        className="w-full rounded border border-border bg-canvas px-3 py-1.5 font-mono text-xs text-zinc-100"
                      />
                    </div>
                    <div>
                      <label className="mb-1 block text-xs text-zinc-300">
                        Default Thread ID (optional)
                      </label>
                      <input
                        type="text"
                        inputMode="numeric"
                        placeholder="e.g. 42 (overridable per route)"
                        aria-label="Telegram thread ID"
                        value={cThreadId}
                        onChange={(e) => setCThreadId(e.target.value)}
                        {...channelThreadSelect}
                        className="w-full rounded border border-border bg-canvas px-3 py-1.5 font-mono text-xs text-zinc-100"
                      />
                    </div>
                  </div>
                </div>
              ) : (
                <div>
                  <label className="mb-1 block text-xs text-zinc-300">
                    Webhook URL
                  </label>
                  <input
                    type="url"
                    required={!editingChannelId}
                    placeholder={
                      editingChannelId
                        ? "Leave blank to keep existing"
                        : "https://discord.com/api/webhooks/..."
                    }
                    aria-label="Webhook URL"
                    value={cWebhookUrl}
                    onChange={(e) => setCWebhookUrl(e.target.value)}
                    className="w-full rounded border border-border bg-canvas px-3 py-1.5 font-mono text-xs text-zinc-100"
                  />
                </div>
              )}

              <div className="flex justify-end gap-2 border-t border-border pt-3">
                <button
                  type="button"
                  onClick={closeChannelModal}
                  className="rounded border border-border px-3 py-1.5 text-xs text-zinc-300 hover:bg-elevated"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={savingChannel}
                  className="inline-flex items-center gap-1.5 rounded bg-emerald-500 px-3.5 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>
                    {savingChannel
                      ? "Saving..."
                      : editingChannelId
                      ? "Update Channel"
                      : "Save Channel"}
                  </span>
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Add / Edit Route Modal */}
      {routeModalOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm"
          onClick={closeRouteModal}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="route-modal-title"
            data-testid="route-modal"
            className="w-full max-w-lg rounded-lg border border-border bg-surface p-5 shadow-2xl space-y-4"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-2 border-b border-border pb-3">
              <h3
                id="route-modal-title"
                className="text-sm font-semibold text-zinc-100"
              >
                {editingRouteId ? "Edit Alert Route" : "Add Alert Route"}
              </h3>
              <button
                type="button"
                aria-label="Close route modal"
                onClick={closeRouteModal}
                className="rounded p-1 text-zinc-400 hover:bg-elevated hover:text-zinc-100"
              >
                <X className="h-4 w-4" aria-hidden="true" />
              </button>
            </div>

            {routeModalErr && (
              <div
                role="alert"
                className="rounded border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs text-rose-300"
              >
                {routeModalErr}
              </div>
            )}

            <form onSubmit={handleSaveRoute} className="space-y-3">
              <div className="grid gap-3 sm:grid-cols-2">
                <div>
                  <label className="mb-1 block text-xs text-zinc-300">Scope</label>
                  <select
                    aria-label="Route scope type"
                    value={rScopeType}
                    onChange={(e) => {
                      const next = e.target.value as "target" | "group" | "default";
                      setRScopeType(next);
                      if (next === "group" && !rGroupId && groups.length > 0) {
                        setRGroupId(groups[0].id);
                      } else if (next === "target" && !rTargetId && targets.length > 0) {
                        setRTargetId(targets[0].id);
                      }
                    }}
                    className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
                  >
                    <option value="group">Target Group</option>
                    <option value="target">Specific Target</option>
                    <option value="default">Default Fallback</option>
                  </select>
                </div>

                <div>
                  <label className="mb-1 block text-xs text-zinc-300">
                    Severity Filter
                  </label>
                  <select
                    aria-label="Route severity filter"
                    value={rSeverityFilter}
                    onChange={(e) =>
                      setRSeverityFilter(
                        e.target.value as "inherit" | "all" | "critical"
                      )
                    }
                    className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
                  >
                    <option value="inherit">Inherit Channel</option>
                    <option value="all">All Alerts (WARN + DOWN + OK)</option>
                    <option value="critical">Critical Only (DOWN + OK)</option>
                  </select>
                </div>
              </div>

              {rScopeType === "group" && (
                <div>
                  <label className="mb-1 block text-xs text-zinc-300">
                    Target Group
                  </label>
                  <select
                    aria-label="Route target group"
                    value={rGroupId}
                    onChange={(e) => setRGroupId(e.target.value)}
                    className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
                  >
                    <option value="">-- Select Group --</option>
                    {groups.map((g) => (
                      <option key={g.id} value={g.id}>
                        {g.name}
                      </option>
                    ))}
                  </select>
                </div>
              )}

              {rScopeType === "target" && (
                <div>
                  <label className="mb-1 block text-xs text-zinc-300">Target</label>
                  <select
                    aria-label="Route target"
                    value={rTargetId}
                    onChange={(e) => setRTargetId(e.target.value)}
                    className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
                  >
                    <option value="">-- Select Target --</option>
                    {targets.map((t) => (
                      <option key={t.id} value={t.id}>
                        {t.name} ({t.host})
                      </option>
                    ))}
                  </select>
                </div>
              )}

              <div>
                <label className="mb-1 block text-xs text-zinc-300">
                  Destination Channel
                </label>
                <select
                  aria-label="Route destination channel"
                  value={rChannelId}
                  onChange={(e) => setRChannelId(e.target.value)}
                  className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
                >
                  <option value="">-- Select Channel --</option>
                  {channels.map((ch) => (
                    <option key={ch.id} value={ch.id}>
                      {ch.name} [{ch.type.toUpperCase()}]
                      {!ch.enabled ? " (Disabled)" : ""}
                    </option>
                  ))}
                </select>
              </div>

              {selectedRouteChannel?.type === "telegram" && (
                <div className="grid gap-3 sm:grid-cols-2">
                  <div>
                    <label className="mb-1 block text-xs text-zinc-300">
                      Topic Thread ID (optional)
                    </label>
                    <input
                      type="text"
                      inputMode="numeric"
                      placeholder="Blank = channel default"
                      aria-label="Route topic thread ID"
                      value={rThreadId}
                      onChange={(e) => setRThreadId(e.target.value)}
                      {...routeThreadSelect}
                      className="w-full rounded border border-border bg-canvas px-3 py-1.5 font-mono text-xs text-zinc-100"
                    />
                  </div>
                  <div>
                    <label className="mb-1 block text-xs text-zinc-300">
                      Topic Label (optional)
                    </label>
                    <input
                      type="text"
                      maxLength={60}
                      placeholder="e.g. Backbone, Customer, Server"
                      aria-label="Route topic label"
                      value={rTopicLabel}
                      onChange={(e) => setRTopicLabel(e.target.value)}
                      className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
                    />
                  </div>
                </div>
              )}

              <div className="flex justify-end gap-2 border-t border-border pt-3">
                <button
                  type="button"
                  onClick={closeRouteModal}
                  className="rounded border border-border px-3 py-1.5 text-xs text-zinc-300 hover:bg-elevated"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={savingRoute}
                  className="inline-flex items-center gap-1.5 rounded bg-cyan-500 px-3.5 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-cyan-400 disabled:opacity-50"
                >
                  <Save className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>
                    {savingRoute
                      ? "Saving..."
                      : editingRouteId
                      ? "Update Route"
                      : "Save Route"}
                  </span>
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Safe Delete Channel Confirmation Modal */}
      {deleteTargetChannel && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4 backdrop-blur-sm"
          onClick={() => setDeleteTargetChannel(null)}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="safe-delete-channel-title"
            data-testid="safe-delete-channel-dialog"
            className="w-full max-w-md rounded-lg border border-rose-500/40 bg-surface p-5 shadow-2xl space-y-4"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start gap-3">
              <AlertTriangle className="mt-0.5 h-5 w-5 shrink-0 text-rose-400" />
              <div className="space-y-1">
                <h3
                  id="safe-delete-channel-title"
                  className="text-sm font-semibold text-zinc-100"
                >
                  Delete channel &ldquo;{deleteTargetChannel.name}&rdquo;?
                </h3>
                <p className="text-xs text-zinc-400">
                  Credentials will be permanently removed and dependent references cleaned up automatically.
                </p>
              </div>
            </div>

            <div className="space-y-2 rounded border border-border bg-canvas/70 p-3 text-xs">
              {deleteImpact && deleteImpact.routes.length > 0 && (
                <div className="text-amber-300">
                  <span className="font-semibold">
                    {deleteImpact.routes.length} alert route(s)
                  </span>{" "}
                  using this channel will be removed.
                </div>
              )}
              {deleteImpact && deleteImpact.groups.length > 0 && (
                <div className="text-amber-300">
                  <span className="font-semibold">
                    Group default ({deleteImpact.groups.length}):
                  </span>{" "}
                  {deleteImpact.groups.map((g) => g.name).join(", ")}
                </div>
              )}
              {deleteImpact && deleteImpact.exclusiveRules.length > 0 && (
                <div className="text-rose-300">
                  <span className="font-semibold">
                    Auto-disabled exclusive rules ({deleteImpact.exclusiveRules.length}):
                  </span>{" "}
                  {deleteImpact.exclusiveRules.map((r) => r.name).join(", ")}
                </div>
              )}
              {deleteImpact && deleteImpact.sharedRules.length > 0 && (
                <div className="text-zinc-300">
                  <span className="font-semibold">
                    Shared rules ({deleteImpact.sharedRules.length}):
                  </span>{" "}
                  {deleteImpact.sharedRules.map((r) => r.name).join(", ")}
                </div>
              )}
              {(!deleteImpact ||
                (deleteImpact.routes.length === 0 &&
                  deleteImpact.groups.length === 0 &&
                  deleteImpact.exclusiveRules.length === 0 &&
                  deleteImpact.sharedRules.length === 0)) && (
                <div className="text-zinc-400">
                  No routes, groups, or rules reference this channel.
                </div>
              )}
            </div>

            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setDeleteTargetChannel(null)}
                className="rounded border border-border px-3 py-1.5 text-xs text-zinc-300 hover:bg-elevated"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={deletingChannel}
                onClick={() => void handleConfirmDeleteChannel()}
                className="rounded bg-rose-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-rose-500 disabled:opacity-50"
              >
                {deletingChannel ? "Deleting..." : "Confirm Delete Channel"}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
