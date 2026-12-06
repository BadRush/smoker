"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  Bell,
  BellOff,
  Pencil,
  Plus,
  Power,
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
  type SystemSettings,
  type TargetGroup,
} from "@/lib/api";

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

export interface SettingsNotificationsTabProps {
  settings: SystemSettings | null;
  channels: AlertChannel[];
  rules: AlertRule[];
  groups: TargetGroup[];
  onSettingsUpdated: (next: SystemSettings) => void;
  onReloadAll: () => Promise<void>;
  onStatus: (msg: string | null) => void;
  onError: (msg: string | null) => void;
}

export function SettingsNotificationsTab({
  settings,
  channels,
  rules,
  groups,
  onSettingsUpdated,
  onReloadAll,
  onStatus,
  onError,
}: SettingsNotificationsTabProps) {
  const alertingEnabled = settings?.alerting_enabled ?? true;
  const [togglingMaster, setTogglingMaster] = useState(false);

  // Default Alert Policy
  const [defaultQuorum, setDefaultQuorum] = useState(2);
  const [defConfirmCrit, setDefConfirmCrit] = useState(25);
  const [defConfirmWarn, setDefConfirmWarn] = useState(60);
  const [defRecoverSec, setDefRecoverSec] = useState(45);
  const [savingPolicy, setSavingPolicy] = useState(false);

  // Channel form
  const [editingChannelId, setEditingChannelId] = useState<string | null>(null);
  const [cType, setCType] = useState<"telegram" | "webhook">("telegram");
  const [cName, setCName] = useState("");
  const [cBotToken, setCBotToken] = useState("");
  const [cChatId, setCChatId] = useState("");
  const [cThreadId, setCThreadId] = useState("");
  const [cWebhookUrl, setCWebhookUrl] = useState("");
  const [cSeverityFilter, setCSeverityFilter] = useState<"all" | "critical">("all");
  const [cEnabled, setCEnabled] = useState(true);
  const [testingChannelId, setTestingChannelId] = useState<string | null>(null);

  // Safe Delete Channel modal
  const [deleteTargetChannel, setDeleteTargetChannel] =
    useState<AlertChannel | null>(null);
  const [deletingChannel, setDeletingChannel] = useState(false);

  useEffect(() => {
    if (!settings) return;
    setDefaultQuorum(settings.default_quorum_min ?? 2);
    setDefConfirmCrit(settings.default_confirm_critical_sec ?? 25);
    setDefConfirmWarn(settings.default_confirm_warn_sec ?? 60);
    setDefRecoverSec(settings.default_recover_sec ?? 45);
  }, [settings]);

  const resetChannelForm = useCallback(() => {
    setEditingChannelId(null);
    setCType("telegram");
    setCName("");
    setCBotToken("");
    setCChatId("");
    setCThreadId("");
    setCWebhookUrl("");
    setCSeverityFilter("all");
    setCEnabled(true);
  }, []);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (deleteTargetChannel) {
        e.preventDefault();
        setDeleteTargetChannel(null);
      } else if (editingChannelId) {
        e.preventDefault();
        resetChannelForm();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [deleteTargetChannel, editingChannelId, resetChannelForm]);

  const channelImpactMap = useMemo(() => {
    const map = new Map<
      string,
      {
        groups: TargetGroup[];
        exclusiveRules: AlertRule[];
        sharedRules: AlertRule[];
      }
    >();
    for (const ch of channels) {
      const refGroups = groups.filter((g) =>
        (g.default_channel_ids ?? []).includes(ch.id)
      );
      const refRules = rules.filter((r) => (r.channel_ids ?? []).includes(ch.id));
      const exclusiveRules = refRules.filter((r) => (r.channel_ids ?? []).length === 1);
      const sharedRules = refRules.filter((r) => (r.channel_ids ?? []).length > 1);
      map.set(ch.id, { groups: refGroups, exclusiveRules, sharedRules });
    }
    return map;
  }, [channels, groups, rules]);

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
        nextEnabled
          ? "Master Alerting enabled — rules and notifications are active."
          : "Master Alerting paused — monitoring & graphs continue, no new incidents or notifications will be sent."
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
      onStatus(
        "Default alert policy saved live (applies immediately to Auto hold-down rules and new rule defaults)."
      );
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to save default alert policy"
      );
    } finally {
      setSavingPolicy(false);
    }
  }

  function startEditChannel(ch: AlertChannel) {
    setEditingChannelId(ch.id);
    setCType(ch.type);
    setCName(ch.name);
    setCBotToken("");
    setCWebhookUrl("");
    setCSeverityFilter(ch.severity_filter === "critical" ? "critical" : "all");
    setCEnabled(ch.enabled);
    if (ch.type === "telegram") {
      const parsed = parseTelegramHint(ch.config_hint);
      setCChatId(parsed.chatId);
      setCThreadId(parsed.threadId);
    } else {
      setCChatId("");
      setCThreadId("");
    }
  }

  async function handleSaveChannel(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    const trimmedThreadId = cThreadId.trim();
    if (
      cType === "telegram" &&
      trimmedThreadId !== "" &&
      !/^[1-9]\d*$/.test(trimmedThreadId)
    ) {
      onError("Telegram Thread ID must be a positive integer.");
      return;
    }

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
        onStatus("Notification channel encrypted and saved.");
      }
      resetChannelForm();
      await onReloadAll();
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Failed to save channel");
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
        resetChannelForm();
      }
      const parts = [`Deleted channel "${deleteTargetChannel.name}".`];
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

  const deleteImpact = deleteTargetChannel
    ? channelImpactMap.get(deleteTargetChannel.id)
    : undefined;

  return (
    <div className="space-y-6">
      {/* Master Switch & Default Policy */}
      <div className="grid gap-6 lg:grid-cols-5">
        <section className="rounded-lg border border-border bg-surface p-5 space-y-4 lg:col-span-2">
          <div className="flex items-start justify-between gap-3">
            <div className="flex items-center gap-2">
              {alertingEnabled ? (
                <Bell className="h-4 w-4 text-emerald-400" aria-hidden="true" />
              ) : (
                <BellOff className="h-4 w-4 text-amber-400" aria-hidden="true" />
              )}
              <h2 className="text-sm font-semibold text-zinc-100">
                Master Alerting
              </h2>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={alertingEnabled}
              aria-label="Toggle master alerting"
              data-testid="settings-alerting-master-toggle"
              disabled={togglingMaster}
              onClick={() => void handleToggleMasterAlerting()}
              className={`inline-flex items-center gap-2 rounded-full border px-3 py-1 text-xs font-mono font-semibold transition-colors disabled:opacity-50 ${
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
          </div>
          <p className="text-xs text-zinc-400">
            Global kill-switch for incident evaluation and Telegram/Webhook notifications. Probes, live charts, and NOC TV always continue polling.
          </p>
          {!alertingEnabled && (
            <div
              data-testid="settings-alerting-paused-banner"
              className="rounded border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-200"
            >
              Alerting is currently paused globally. No new incidents or messages will be dispatched until re-enabled.
            </div>
          )}
        </section>

        <form
          onSubmit={handleSavePolicy}
          className="rounded-lg border border-border bg-surface p-5 space-y-4 lg:col-span-3"
        >
          <div>
            <h2 className="text-sm font-semibold text-zinc-100">
              Default Alert Policy (Anti-Blip &amp; Anti-Flap)
            </h2>
            <p className="text-[11px] text-zinc-400">
              Used automatically by rules set to <span className="font-mono text-zinc-200">Auto (0s)</span> confirm delay and pre-filled when creating new rules.
            </p>
          </div>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <div>
              <label
                htmlFor="policy-def-quorum"
                className="mb-1 block text-xs text-zinc-300"
              >
                Default Quorum
              </label>
              <input
                id="policy-def-quorum"
                type="number"
                min={1}
                value={defaultQuorum}
                onChange={(e) => setDefaultQuorum(Number(e.target.value))}
                className="w-full rounded border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-zinc-100"
              />
            </div>
            <div>
              <label
                htmlFor="policy-confirm-crit"
                className="mb-1 block text-xs text-zinc-300"
              >
                Down Confirm (s)
              </label>
              <input
                id="policy-confirm-crit"
                type="number"
                min={0}
                max={3600}
                value={defConfirmCrit}
                onChange={(e) => setDefConfirmCrit(Number(e.target.value))}
                className="w-full rounded border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-zinc-100"
              />
            </div>
            <div>
              <label
                htmlFor="policy-confirm-warn"
                className="mb-1 block text-xs text-zinc-300"
              >
                Warn Confirm (s)
              </label>
              <input
                id="policy-confirm-warn"
                type="number"
                min={0}
                max={3600}
                value={defConfirmWarn}
                onChange={(e) => setDefConfirmWarn(Number(e.target.value))}
                className="w-full rounded border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-zinc-100"
              />
            </div>
            <div>
              <label
                htmlFor="policy-recover-sec"
                className="mb-1 block text-xs text-zinc-300"
              >
                Recover Hold (s)
              </label>
              <input
                id="policy-recover-sec"
                type="number"
                min={0}
                max={3600}
                value={defRecoverSec}
                onChange={(e) => setDefRecoverSec(Number(e.target.value))}
                className="w-full rounded border border-border bg-canvas px-2.5 py-1.5 text-xs font-mono text-zinc-100"
              />
            </div>
          </div>
          <div className="flex justify-end">
            <button
              type="submit"
              disabled={savingPolicy}
              className="inline-flex items-center gap-1.5 rounded-md bg-emerald-500 px-3.5 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
            >
              <Save className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{savingPolicy ? "Saving..." : "Save Default Policy"}</span>
            </button>
          </div>
        </form>
      </div>

      {/* Notification Channels */}
      <section className="rounded-lg border border-border bg-surface p-5 space-y-4">
        <div className="flex items-center justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold text-zinc-100">
              {editingChannelId
                ? "Edit Notification Channel"
                : "Notification Channels (Telegram & Webhook)"}
            </h2>
            <p className="text-[11px] text-zinc-400">
              Credentials are encrypted at rest with AES-256-GCM. Priority routing: Rule Channels &rarr; Group Default Channels &rarr; All Enabled Channels.
            </p>
          </div>
          {editingChannelId && (
            <button
              type="button"
              onClick={resetChannelForm}
              className="inline-flex items-center gap-1 rounded border border-border px-2 py-1 text-[11px] text-zinc-300 hover:bg-elevated"
            >
              <X className="h-3 w-3" />
              <span>Cancel</span>
            </button>
          )}
        </div>

        <form
          onSubmit={handleSaveChannel}
          className="space-y-3 border-b border-border pb-4"
        >
          <div className="grid gap-2 sm:grid-cols-3">
            <select
              aria-label="Channel type"
              disabled={Boolean(editingChannelId)}
              value={cType}
              onChange={(e) => setCType(e.target.value as "telegram" | "webhook")}
              className="rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100 disabled:opacity-60"
            >
              <option value="telegram">Telegram Bot</option>
              <option value="webhook">Discord / Webhook</option>
            </select>
            <input
              type="text"
              placeholder="Channel Name (e.g. NOC Core Telegram)"
              aria-label="Channel name"
              value={cName}
              onChange={(e) => setCName(e.target.value)}
              className="rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
            />
            <select
              aria-label="Channel severity filter"
              value={cSeverityFilter}
              onChange={(e) =>
                setCSeverityFilter(e.target.value as "all" | "critical")
              }
              className="rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
            >
              <option value="all">All Alerts (WARN + DOWN + OK)</option>
              <option value="critical">Critical Only (DOWN + OK)</option>
            </select>
          </div>

          {cType === "telegram" ? (
            <div className="grid gap-2 sm:grid-cols-3">
              <input
                type="password"
                placeholder={
                  editingChannelId ? "Bot Token (blank = keep)" : "Bot Token"
                }
                aria-label="Telegram bot token"
                value={cBotToken}
                onChange={(e) => setCBotToken(e.target.value)}
                className="rounded border border-border bg-canvas px-3 py-1.5 text-xs font-mono text-zinc-100"
              />
              <input
                type="text"
                placeholder="Chat ID (e.g. -100...)"
                aria-label="Telegram chat ID"
                value={cChatId}
                onChange={(e) => setCChatId(e.target.value)}
                className="rounded border border-border bg-canvas px-3 py-1.5 text-xs font-mono text-zinc-100"
              />
              <input
                type="text"
                inputMode="numeric"
                placeholder="Thread ID (optional)"
                aria-label="Telegram thread ID"
                value={cThreadId}
                onChange={(e) => setCThreadId(e.target.value)}
                className="rounded border border-border bg-canvas px-3 py-1.5 text-xs font-mono text-zinc-100"
              />
            </div>
          ) : (
            <input
              type="url"
              placeholder={
                editingChannelId
                  ? "Webhook URL (leave blank to keep existing)"
                  : "https://discord.com/api/webhooks/..."
              }
              aria-label="Webhook URL"
              value={cWebhookUrl}
              onChange={(e) => setCWebhookUrl(e.target.value)}
              className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs font-mono text-zinc-100"
            />
          )}

          <div className="flex justify-end">
            <button
              type="submit"
              className="inline-flex items-center gap-1 rounded bg-emerald-500 px-3 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-emerald-400"
            >
              <Plus className="h-3.5 w-3.5" aria-hidden="true" />
              <span>{editingChannelId ? "Update Channel" : "Save Channel"}</span>
            </button>
          </div>
        </form>

        {channels.length === 0 ? (
          <div className="rounded border border-dashed border-border p-4 text-xs text-zinc-400">
            No notification channels configured yet. Add a Telegram Bot or Webhook above.
          </div>
        ) : (
          <div className="space-y-2">
            {channels.map((c) => {
              const impact = channelImpactMap.get(c.id);
              const ruleCount =
                (impact?.exclusiveRules.length ?? 0) +
                (impact?.sharedRules.length ?? 0);
              const groupCount = impact?.groups.length ?? 0;
              return (
                <div
                  key={c.id}
                  className={`flex flex-wrap items-center justify-between gap-2 rounded border border-border bg-elevated/40 px-3 py-2.5 text-xs ${
                    !c.enabled ? "opacity-60" : ""
                  }`}
                >
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <p className="truncate font-semibold text-zinc-100">
                        {c.name}
                      </p>
                      <span className="font-mono text-[10px] uppercase text-cyan-400">
                        {c.type}
                      </span>
                      {c.severity_filter === "critical" && (
                        <span className="rounded border border-rose-500/40 bg-rose-500/15 px-1.5 py-0.5 font-mono text-[10px] text-rose-300">
                          CRITICAL ONLY
                        </span>
                      )}
                      {!c.enabled && (
                        <span className="rounded bg-zinc-700 px-1.5 py-0.5 font-mono text-[10px] text-zinc-300">
                          DISABLED
                        </span>
                      )}
                    </div>
                    <p className="truncate font-mono text-[11px] text-zinc-400">
                      {c.config_hint}
                      {(ruleCount > 0 || groupCount > 0) && (
                        <span className="text-zinc-500">
                          {" "}
                          · Linked: {ruleCount} rule(s), {groupCount} group(s)
                        </span>
                      )}
                    </p>
                  </div>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <button
                      type="button"
                      disabled={testingChannelId === c.id}
                      onClick={() => void handleTestChannel(c.id)}
                      className="inline-flex items-center gap-1 rounded border border-cyan-500/40 bg-cyan-500/10 px-2 py-1 text-[11px] text-cyan-300 hover:bg-cyan-500/20 disabled:opacity-50"
                    >
                      <Send className="h-3 w-3" aria-hidden="true" />
                      <span>{testingChannelId === c.id ? "Sending..." : "Test"}</span>
                    </button>
                    <button
                      type="button"
                      aria-label={`${c.enabled ? "Disable" : "Enable"} channel ${c.name}`}
                      onClick={() => void handleToggleChannel(c)}
                      title={c.enabled ? "Disable channel" : "Enable channel"}
                      className={`rounded p-1 ${
                        c.enabled
                          ? "text-emerald-400 hover:bg-emerald-500/10"
                          : "text-zinc-500 hover:bg-zinc-800"
                      }`}
                    >
                      <Power className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      aria-label={`Edit channel ${c.name}`}
                      onClick={() => startEditChannel(c)}
                      className="rounded p-1 text-zinc-400 hover:text-cyan-300"
                    >
                      <Pencil className="h-3.5 w-3.5" />
                    </button>
                    <button
                      type="button"
                      aria-label={`Delete channel ${c.name}`}
                      onClick={() => setDeleteTargetChannel(c)}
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

      {/* Safe Delete Channel Confirmation Modal */}
      {deleteTargetChannel && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="delete-channel-title"
          data-testid="safe-delete-channel-dialog"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
        >
          <div className="w-full max-w-md rounded-xl border border-border bg-surface p-5 shadow-2xl space-y-4">
            <div className="flex items-start justify-between gap-2">
              <div className="flex items-center gap-2">
                <AlertTriangle
                  className="h-4 w-4 shrink-0 text-rose-400"
                  aria-hidden="true"
                />
                <h3
                  id="delete-channel-title"
                  className="text-sm font-bold text-zinc-100"
                >
                  Delete Channel &ldquo;{deleteTargetChannel.name}&rdquo;?
                </h3>
              </div>
              <button
                type="button"
                aria-label="Close delete channel dialog"
                onClick={() => setDeleteTargetChannel(null)}
                className="text-zinc-400 hover:text-zinc-200"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="space-y-2.5 text-xs text-zinc-300">
              <p>
                Deleting this channel will cleanly remove its references from all alert rules and target groups inside a single database transaction.
              </p>

              {(deleteImpact?.exclusiveRules.length ?? 0) > 0 && (
                <div className="rounded border border-amber-500/40 bg-amber-500/10 p-3 space-y-1 text-amber-200">
                  <p className="font-semibold">
                    {deleteImpact!.exclusiveRules.length} exclusive alert rule(s) will be automatically DISABLED:
                  </p>
                  <ul className="list-disc pl-4 font-mono text-[11px]">
                    {deleteImpact!.exclusiveRules.map((r) => (
                      <li key={r.id}>{r.name}</li>
                    ))}
                  </ul>
                  <p className="text-[11px] text-amber-200/80">
                    Disabled automatically so alerts never silently leak to other channels.
                  </p>
                </div>
              )}

              {(deleteImpact?.sharedRules.length ?? 0) > 0 && (
                <div className="rounded border border-border bg-canvas/70 p-2.5 text-[11px] text-zinc-300">
                  <span className="font-semibold text-zinc-200">
                    {deleteImpact!.sharedRules.length} multi-channel rule(s)
                  </span>{" "}
                  will keep routing to their remaining assigned channels.
                </div>
              )}

              {(deleteImpact?.groups.length ?? 0) > 0 && (
                <div className="rounded border border-border bg-canvas/70 p-2.5 text-[11px] text-zinc-300">
                  Removed from default channels of{" "}
                  <span className="font-mono font-semibold text-zinc-100">
                    {deleteImpact!.groups.map((g) => g.name).join(", ")}
                  </span>
                  .
                </div>
              )}
            </div>

            <div className="flex justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={() => setDeleteTargetChannel(null)}
                className="rounded-md border border-border bg-elevated px-3 py-1.5 text-xs text-zinc-300 hover:border-zinc-500"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={deletingChannel}
                onClick={() => void handleConfirmDeleteChannel()}
                className="rounded-md bg-rose-500 px-3.5 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-rose-400 disabled:opacity-50"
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
