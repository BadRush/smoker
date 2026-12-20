"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  AlertTriangle,
  Bell,
  BellOff,
  FolderKanban,
  Layers,
  Pencil,
  Plus,
  Search,
  Trash2,
  X,
} from "lucide-react";
import {
  ApiError,
  apiRequest,
  type AlertChannel,
  type AlertRule,
  type Target,
  type TargetGroup,
} from "@/lib/api";
import { NumberInput } from "@/components/ui/NumberInput";

export interface SettingsTargetGroupsTabProps {
  groups: TargetGroup[];
  targets: Target[];
  channels: AlertChannel[];
  rules: AlertRule[];
  onReloadAll: () => Promise<void>;
  onStatus: (msg: string | null) => void;
  onError: (msg: string | null) => void;
}

export function SettingsTargetGroupsTab({
  groups,
  targets,
  channels,
  rules,
  onReloadAll,
  onStatus,
  onError,
}: SettingsTargetGroupsTabProps) {
  // Group CRUD form
  const [editingGroupId, setEditingGroupId] = useState<string | null>(null);
  const [gName, setGName] = useState("");
  const [gDesc, setGDesc] = useState("");
  const [gSortOrder, setGSortOrder] = useState(0);
  const [gDefaultChannelIds, setGDefaultChannelIds] = useState<string[]>([]);
  const [savingGroup, setSavingGroup] = useState(false);

  // Per-group mute duration selector
  const [muteDurationByGroup, setMuteDurationByGroup] = useState<
    Record<string, string>
  >({});

  // Bulk Target Assignment modal
  const [assignGroup, setAssignGroup] = useState<TargetGroup | null>(null);
  const [assignSearch, setAssignSearch] = useState("");
  const [selectedTargetIds, setSelectedTargetIds] = useState<Set<string>>(
    new Set()
  );
  const [savingAssign, setSavingAssign] = useState(false);

  // Safe Delete Group modal
  const [deleteGroup, setDeleteGroup] = useState<TargetGroup | null>(null);
  const [reassignToId, setReassignToId] = useState<string>("");
  const [deletingGroup, setDeletingGroup] = useState(false);

  const channelMap = useMemo(
    () => new Map(channels.map((c) => [c.id, c])),
    [channels]
  );
  const groupNameMap = useMemo(
    () => new Map(groups.map((g) => [g.id, g.name])),
    [groups]
  );

  const sortedGroups = useMemo(() => {
    return [...groups].sort(
      (a, b) => a.sort_order - b.sort_order || a.name.localeCompare(b.name)
    );
  }, [groups]);

  const targetsByGroup = useMemo(() => {
    const map = new Map<string, Target[]>();
    for (const t of targets) {
      if (!t.group_id) continue;
      const list = map.get(t.group_id) ?? [];
      list.push(t);
      map.set(t.group_id, list);
    }
    return map;
  }, [targets]);

  const ungroupedCount = useMemo(
    () => targets.filter((t) => !t.group_id).length,
    [targets]
  );

  const rulesByGroup = useMemo(() => {
    const map = new Map<string, AlertRule[]>();
    for (const r of rules) {
      if (!r.group_id) continue;
      const list = map.get(r.group_id) ?? [];
      list.push(r);
      map.set(r.group_id, list);
    }
    return map;
  }, [rules]);

  const resetGroupForm = useCallback(() => {
    setEditingGroupId(null);
    setGName("");
    setGDesc("");
    setGSortOrder(groups.length);
    setGDefaultChannelIds([]);
  }, [groups.length]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      if (deleteGroup) {
        e.preventDefault();
        setDeleteGroup(null);
      } else if (assignGroup) {
        e.preventDefault();
        setAssignGroup(null);
      } else if (editingGroupId) {
        e.preventDefault();
        resetGroupForm();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [deleteGroup, assignGroup, editingGroupId, resetGroupForm]);

  function startEditGroup(g: TargetGroup) {
    setEditingGroupId(g.id);
    setGName(g.name);
    setGDesc(g.description ?? "");
    setGSortOrder(g.sort_order ?? 0);
    setGDefaultChannelIds(g.default_channel_ids ?? []);
  }

  async function handleSaveGroup(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    const cleanName = gName.trim();
    if (!cleanName) {
      onError("Group name is required.");
      return;
    }
    setSavingGroup(true);
    try {
      const payload = {
        name: cleanName,
        description: gDesc.trim(),
        sort_order: Number(gSortOrder) || 0,
        default_channel_ids: gDefaultChannelIds,
      };
      if (editingGroupId) {
        await apiRequest(`/api/groups/${editingGroupId}`, {
          method: "PUT",
          body: JSON.stringify(payload),
        });
        onStatus(`Group "${cleanName}" updated.`);
      } else {
        await apiRequest("/api/groups", {
          method: "POST",
          body: JSON.stringify(payload),
        });
        onStatus(`Group "${cleanName}" created.`);
      }
      resetGroupForm();
      await onReloadAll();
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Failed to save group");
    } finally {
      setSavingGroup(false);
    }
  }

  function openAssignModal(g: TargetGroup) {
    const memberIds = new Set(
      (targetsByGroup.get(g.id) ?? []).map((t) => t.id)
    );
    setSelectedTargetIds(memberIds);
    setAssignSearch("");
    setAssignGroup(g);
  }

  const filteredModalTargets = useMemo(() => {
    const q = assignSearch.trim().toLowerCase();
    if (!q) return targets;
    return targets.filter(
      (t) =>
        t.name.toLowerCase().includes(q) ||
        t.host.toLowerCase().includes(q) ||
        (t.group_id &&
          (groupNameMap.get(t.group_id) ?? "").toLowerCase().includes(q))
    );
  }, [targets, assignSearch, groupNameMap]);

  async function handleSaveAssignTargets() {
    if (!assignGroup) return;
    onStatus(null);
    onError(null);
    setSavingAssign(true);
    try {
      const res = await apiRequest<{ group_id: string; assigned_count: number }>(
        `/api/groups/${assignGroup.id}/targets`,
        {
          method: "PUT",
          body: JSON.stringify({ target_ids: Array.from(selectedTargetIds) }),
        }
      );
      const grpName = assignGroup.name;
      setAssignGroup(null);
      onStatus(
        `Updated "${grpName}" membership (${res?.assigned_count ?? selectedTargetIds.size} target(s) assigned).`
      );
      await onReloadAll();
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to assign group targets"
      );
    } finally {
      setSavingAssign(false);
    }
  }

  async function handleMuteGroup(g: TargetGroup, duration: string) {
    onStatus(null);
    onError(null);
    try {
      const res = await apiRequest<{ updated_count: number }>(
        `/api/groups/${g.id}/mute`,
        {
          method: "POST",
          body: JSON.stringify({ duration }),
        }
      );
      const count = res?.updated_count ?? 0;
      onStatus(
        duration === "off"
          ? `Cleared maintenance mute for "${g.name}" (${count} target(s)).`
          : `Muted group "${g.name}" for ${duration} (${count} target(s)).`
      );
      await onReloadAll();
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Failed to mute group");
    }
  }

  async function handleGroupAlerting(g: TargetGroup, enabled: boolean) {
    onStatus(null);
    onError(null);
    try {
      const res = await apiRequest<{ updated_count: number }>(
        `/api/groups/${g.id}/alerting`,
        {
          method: "PUT",
          body: JSON.stringify({ alerts_enabled: enabled }),
        }
      );
      const count = res?.updated_count ?? 0;
      onStatus(
        enabled
          ? `Enabled alerting for all ${count} target(s) in "${g.name}".`
          : `Set all ${count} target(s) in "${g.name}" to Monitoring Only (open incidents auto-closed).`
      );
      await onReloadAll();
    } catch (err) {
      onError(
        err instanceof ApiError
          ? err.detail
          : "Failed to update group alerting mode"
      );
    }
  }

  function openDeleteGroupModal(g: TargetGroup) {
    setDeleteGroup(g);
    setReassignToId("");
  }

  async function handleConfirmDeleteGroup() {
    if (!deleteGroup) return;
    onStatus(null);
    onError(null);
    setDeletingGroup(true);
    try {
      const qs = reassignToId
        ? `?reassign_to=${encodeURIComponent(reassignToId)}`
        : "";
      await apiRequest(`/api/groups/${deleteGroup.id}${qs}`, {
        method: "DELETE",
      });
      if (editingGroupId === deleteGroup.id) {
        resetGroupForm();
      }
      const movedLabel = reassignToId
        ? ` Targets reassigned to "${groupNameMap.get(reassignToId) ?? "selected group"}".`
        : "";
      onStatus(`Deleted group "${deleteGroup.name}".${movedLabel}`);
      setDeleteGroup(null);
      await onReloadAll();
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "Failed to delete group");
    } finally {
      setDeletingGroup(false);
    }
  }

  const deleteGroupTargets = deleteGroup
    ? targetsByGroup.get(deleteGroup.id) ?? []
    : [];
  const deleteGroupRules = deleteGroup
    ? rulesByGroup.get(deleteGroup.id) ?? []
    : [];
  const otherGroups = deleteGroup
    ? sortedGroups.filter((g) => g.id !== deleteGroup.id)
    : [];

  return (
    <div className="space-y-6">
      {/* Create / Edit Group Form */}
      <form
        onSubmit={handleSaveGroup}
        className="rounded-lg border border-border bg-surface p-5 space-y-4"
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <FolderKanban className="h-4 w-4 text-emerald-400" aria-hidden="true" />
            <div>
              <h2 className="text-sm font-semibold text-zinc-100">
                {editingGroupId ? "Edit Target Group" : "Create Target Group"}
              </h2>
              <p className="text-[11px] text-zinc-400">
                Organize monitors, set display sort order, and configure default notification channels inherited by targets in this group.
              </p>
            </div>
          </div>
          {editingGroupId && (
            <button
              type="button"
              onClick={resetGroupForm}
              className="inline-flex items-center gap-1 rounded border border-border px-2 py-1 text-[11px] text-zinc-300 hover:bg-elevated"
            >
              <X className="h-3 w-3" />
              <span>Cancel</span>
            </button>
          )}
        </div>

        <div className="grid gap-3 sm:grid-cols-6">
          <label className="block space-y-1 text-xs sm:col-span-2">
            <span className="font-medium text-zinc-300">Group Name *</span>
            <input
              type="text"
              maxLength={80}
              aria-label="Group name"
              placeholder="e.g. Core BGP Transit"
              value={gName}
              onChange={(e) => setGName(e.target.value)}
              className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
            />
          </label>
          <label className="block space-y-1 text-xs sm:col-span-3">
            <span className="font-medium text-zinc-300">Description</span>
            <input
              type="text"
              maxLength={200}
              aria-label="Group description"
              placeholder="Optional description or SLA owner"
              value={gDesc}
              onChange={(e) => setGDesc(e.target.value)}
              className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs text-zinc-100"
            />
          </label>
          <label className="block space-y-1 text-xs sm:col-span-1">
            <span className="font-medium text-zinc-300">Sort Order</span>
            <NumberInput
              emptyFallback={0}
              aria-label="Group sort order"
              value={gSortOrder}
              onValueChange={setGSortOrder}
              className="w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs font-mono text-zinc-100"
            />
          </label>
        </div>

        {channels.length > 0 && (
          <div className="space-y-1.5 rounded border border-border/70 bg-canvas/50 p-2.5">
            <p className="text-[11px] text-zinc-400">
              Default Notification Channels (optional — used whenever a matching Alert Rule has no explicit channels):
            </p>
            <div className="flex flex-wrap gap-2">
              {channels.map((ch) => {
                const checked = gDefaultChannelIds.includes(ch.id);
                return (
                  <label
                    key={ch.id}
                    className={`inline-flex cursor-pointer items-center gap-1.5 rounded border px-2 py-1 text-[11px] ${
                      checked
                        ? "border-emerald-500/60 bg-emerald-500/15 text-emerald-200"
                        : "border-border bg-elevated/40 text-zinc-300"
                    }`}
                  >
                    <input
                      type="checkbox"
                      aria-label={`Group default channel ${ch.name}`}
                      checked={checked}
                      onChange={(e) => {
                        setGDefaultChannelIds((prev) =>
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
          </div>
        )}

        <div className="flex justify-end">
          <button
            type="submit"
            disabled={savingGroup}
            className="inline-flex items-center gap-1.5 rounded bg-emerald-500 px-3.5 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
          >
            <Plus className="h-3.5 w-3.5" aria-hidden="true" />
            <span>
              {savingGroup
                ? "Saving..."
                : editingGroupId
                ? "Update Group"
                : "Create Group"}
            </span>
          </button>
        </div>
      </form>

      {/* Group Directory & Operations */}
      <section className="rounded-lg border border-border bg-surface p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-zinc-100">
            Configured Target Groups ({sortedGroups.length})
          </h2>
          {ungroupedCount > 0 && (
            <span className="rounded border border-border bg-canvas px-2.5 py-0.5 font-mono text-[11px] text-zinc-400">
              Ungrouped targets: {ungroupedCount}
            </span>
          )}
        </div>

        {sortedGroups.length === 0 ? (
          <div className="rounded border border-dashed border-border p-4 text-xs text-zinc-400">
            No target groups created yet. Use the form above to group your targets by site, ISP, or SLA tier.
          </div>
        ) : (
          <div className="space-y-3">
            {sortedGroups.map((g) => {
              const members = targetsByGroup.get(g.id) ?? [];
              const grpRules = rulesByGroup.get(g.id) ?? [];
              const nowMs = Date.now();
              const mutedMembers = members.filter(
                (t) => t.muted_until && new Date(t.muted_until).getTime() > nowMs
              );
              const alertEnabledCount = members.filter(
                (t) => t.alerts_enabled !== false
              ).length;
              const defChannelNames = (g.default_channel_ids ?? [])
                .map((cid) => channelMap.get(cid)?.name)
                .filter(Boolean);
              const muteVal = muteDurationByGroup[g.id] ?? "1h";

              return (
                <div
                  key={g.id}
                  data-testid={`settings-group-card-${g.id}`}
                  className="rounded-lg border border-border bg-elevated/35 p-4 space-y-3"
                >
                  <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="rounded border border-border bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
                          #{g.sort_order}
                        </span>
                        <h3 className="text-sm font-semibold text-zinc-100">
                          {g.name}
                        </h3>
                        <span className="rounded-full border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 font-mono text-[10px] text-emerald-300">
                          {members.length} target(s)
                        </span>
                        {grpRules.length > 0 && (
                          <span className="rounded-full border border-cyan-500/35 bg-cyan-500/10 px-2 py-0.5 font-mono text-[10px] text-cyan-300">
                            {grpRules.length} group rule(s)
                          </span>
                        )}
                        {mutedMembers.length > 0 && (
                          <span className="rounded-full border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 font-mono text-[10px] text-amber-200">
                            MUTED ({mutedMembers.length}/{members.length})
                          </span>
                        )}
                      </div>
                      {g.description && (
                        <p className="text-xs text-zinc-400">{g.description}</p>
                      )}
                      <div className="flex flex-wrap items-center gap-2 pt-0.5 text-[11px] font-mono text-zinc-400">
                        <span>
                          Default Channels:{" "}
                          <span className="text-zinc-200">
                            {defChannelNames.length > 0
                              ? defChannelNames.join(", ")
                              : "All enabled (fallback)"}
                          </span>
                        </span>
                        {members.length > 0 && (
                          <span>
                            · Alerting: {alertEnabledCount}/{members.length} ON
                          </span>
                        )}
                      </div>
                    </div>

                    <div className="flex shrink-0 items-center gap-1.5">
                      <button
                        type="button"
                        aria-label={`Assign targets to ${g.name}`}
                        onClick={() => openAssignModal(g)}
                        className="inline-flex items-center gap-1 rounded border border-cyan-500/40 bg-cyan-500/10 px-2.5 py-1 text-[11px] font-medium text-cyan-200 hover:bg-cyan-500/20"
                      >
                        <Layers className="h-3 w-3" aria-hidden="true" />
                        <span>Assign Targets</span>
                      </button>
                      <button
                        type="button"
                        aria-label={`Edit group ${g.name}`}
                        onClick={() => startEditGroup(g)}
                        className="rounded border border-border bg-canvas p-1.5 text-zinc-400 hover:text-cyan-300"
                      >
                        <Pencil className="h-3.5 w-3.5" />
                      </button>
                      <button
                        type="button"
                        aria-label={`Delete group ${g.name}`}
                        onClick={() => openDeleteGroupModal(g)}
                        className="rounded border border-border bg-canvas p-1.5 text-zinc-400 hover:text-rose-400"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>

                  {/* Group Bulk Operations Bar */}
                  <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2.5 text-xs">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <BellOff
                        className="h-3.5 w-3.5 text-amber-400"
                        aria-hidden="true"
                      />
                      <span className="text-[11px] text-zinc-400">
                        Group Mute:
                      </span>
                      <select
                        aria-label={`Mute duration for ${g.name}`}
                        value={muteVal}
                        onChange={(e) =>
                          setMuteDurationByGroup((prev) => ({
                            ...prev,
                            [g.id]: e.target.value,
                          }))
                        }
                        className="rounded border border-border bg-canvas px-2 py-1 text-[11px] text-zinc-200"
                      >
                        <option value="15m">15 min</option>
                        <option value="1h">1 hour</option>
                        <option value="4h">4 hours</option>
                        <option value="24h">24 hours</option>
                        <option value="off">Unmute</option>
                      </select>
                      <button
                        type="button"
                        disabled={members.length === 0}
                        onClick={() => void handleMuteGroup(g, muteVal)}
                        className="rounded border border-amber-500/40 bg-amber-500/15 px-2.5 py-1 text-[11px] font-medium text-amber-200 hover:bg-amber-500/25 disabled:opacity-40"
                      >
                        Apply Mute
                      </button>
                    </div>

                    <div className="flex flex-wrap items-center gap-1.5">
                      <button
                        type="button"
                        disabled={members.length === 0}
                        aria-label={`Enable alerting for group ${g.name}`}
                        onClick={() => void handleGroupAlerting(g, true)}
                        className="inline-flex items-center gap-1 rounded border border-emerald-500/35 bg-emerald-500/10 px-2 py-1 text-[11px] text-emerald-300 hover:bg-emerald-500/20 disabled:opacity-40"
                      >
                        <Bell className="h-3 w-3" aria-hidden="true" />
                        <span>Alerts ON</span>
                      </button>
                      <button
                        type="button"
                        disabled={members.length === 0}
                        aria-label={`Disable alerting for group ${g.name}`}
                        onClick={() => void handleGroupAlerting(g, false)}
                        className="inline-flex items-center gap-1 rounded border border-border bg-canvas px-2 py-1 text-[11px] text-zinc-300 hover:border-zinc-500 disabled:opacity-40"
                      >
                        <BellOff className="h-3 w-3" aria-hidden="true" />
                        <span>Monitor Only</span>
                      </button>
                    </div>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </section>

      {/* Bulk Target Assignment Modal */}
      {assignGroup && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="bulk-assign-title"
          data-testid="bulk-assign-targets-dialog"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
        >
          <div className="flex max-h-[85vh] w-full max-w-lg flex-col rounded-xl border border-border bg-surface p-5 shadow-2xl space-y-4">
            <div className="flex items-start justify-between gap-2">
              <div>
                <h3
                  id="bulk-assign-title"
                  className="text-sm font-bold text-zinc-100"
                >
                  Assign Targets to &ldquo;{assignGroup.name}&rdquo;
                </h3>
                <p className="text-[11px] text-zinc-400">
                  Selected: {selectedTargetIds.size} of {targets.length} target(s). Unchecking a member moves it to Ungrouped; checking a target from another group moves it here.
                </p>
              </div>
              <button
                type="button"
                aria-label="Close assign targets dialog"
                onClick={() => setAssignGroup(null)}
                className="text-zinc-400 hover:text-zinc-200"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="flex items-center gap-2">
              <div className="relative flex-1">
                <Search
                  className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-zinc-500"
                  aria-hidden="true"
                />
                <input
                  type="search"
                  aria-label="Filter targets to assign"
                  placeholder="Search target name, host, or current group..."
                  value={assignSearch}
                  onChange={(e) => setAssignSearch(e.target.value)}
                  className="w-full rounded border border-border bg-canvas py-1.5 pl-8 pr-3 text-xs text-zinc-100"
                />
              </div>
              <button
                type="button"
                onClick={() =>
                  setSelectedTargetIds((prev) => {
                    const next = new Set(prev);
                    for (const t of filteredModalTargets) next.add(t.id);
                    return next;
                  })
                }
                className="rounded border border-border bg-elevated px-2 py-1.5 text-[11px] text-zinc-200 hover:border-zinc-500"
              >
                Select Visible
              </button>
              <button
                type="button"
                onClick={() => setSelectedTargetIds(new Set())}
                className="rounded border border-border bg-canvas px-2 py-1.5 text-[11px] text-zinc-400 hover:text-zinc-200"
              >
                Clear
              </button>
            </div>

            <div className="flex-1 overflow-y-auto rounded border border-border bg-canvas/60 divide-y divide-border/50">
              {filteredModalTargets.length === 0 ? (
                <p className="p-4 text-center text-xs text-zinc-500">
                  No targets match your search.
                </p>
              ) : (
                filteredModalTargets.map((t) => {
                  const checked = selectedTargetIds.has(t.id);
                  const otherGroupName =
                    t.group_id && t.group_id !== assignGroup.id
                      ? groupNameMap.get(t.group_id)
                      : null;
                  return (
                    <label
                      key={t.id}
                      className="flex cursor-pointer items-center justify-between gap-3 px-3 py-2 text-xs hover:bg-elevated/40"
                    >
                      <div className="flex min-w-0 items-center gap-2.5">
                        <input
                          type="checkbox"
                          checked={checked}
                          onChange={(e) => {
                            setSelectedTargetIds((prev) => {
                              const next = new Set(prev);
                              if (e.target.checked) next.add(t.id);
                              else next.delete(t.id);
                              return next;
                            });
                          }}
                        />
                        <div className="min-w-0">
                          <p className="truncate font-medium text-zinc-100">
                            {t.name}
                          </p>
                          <p className="truncate font-mono text-[10px] text-zinc-400">
                            {t.host} · {t.probe_type.toUpperCase()}
                          </p>
                        </div>
                      </div>
                      {otherGroupName && (
                        <span className="shrink-0 rounded border border-amber-500/35 bg-amber-500/10 px-1.5 py-0.5 font-mono text-[10px] text-amber-200">
                          from: {otherGroupName}
                        </span>
                      )}
                    </label>
                  );
                })
              )}
            </div>

            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setAssignGroup(null)}
                className="rounded-md border border-border bg-elevated px-3 py-1.5 text-xs text-zinc-300"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={savingAssign}
                onClick={() => void handleSaveAssignTargets()}
                className="rounded-md bg-emerald-500 px-4 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
              >
                {savingAssign ? "Saving..." : "Save Group Targets"}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Safe Delete Group Dialog */}
      {deleteGroup && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="safe-delete-group-title"
          data-testid="safe-delete-group-dialog"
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
                  id="safe-delete-group-title"
                  className="text-sm font-bold text-zinc-100"
                >
                  Delete Group &ldquo;{deleteGroup.name}&rdquo;?
                </h3>
              </div>
              <button
                type="button"
                aria-label="Close delete group dialog"
                onClick={() => setDeleteGroup(null)}
                className="text-zinc-400 hover:text-zinc-200"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <div className="space-y-3 text-xs text-zinc-300">
              <div className="rounded border border-border bg-canvas/70 p-3 space-y-1">
                <p className="font-semibold text-zinc-100">
                  Impacted Targets: {deleteGroupTargets.length}
                </p>
                {deleteGroupTargets.length > 0 ? (
                  <p className="font-mono text-[11px] text-zinc-400">
                    {deleteGroupTargets
                      .slice(0, 5)
                      .map((t) => t.name)
                      .join(", ")}
                    {deleteGroupTargets.length > 5
                      ? ` +${deleteGroupTargets.length - 5} more`
                      : ""}
                  </p>
                ) : (
                  <p className="text-[11px] text-zinc-400">
                    No targets are currently assigned to this group.
                  </p>
                )}
              </div>

              {deleteGroupRules.length > 0 && (
                <div className="rounded border border-rose-500/40 bg-rose-500/10 p-3 space-y-1 text-rose-200">
                  <p className="font-semibold">
                    {deleteGroupRules.length} Group-scoped Alert Rule(s) will be permanently deleted:
                  </p>
                  <ul className="list-disc pl-4 font-mono text-[11px]">
                    {deleteGroupRules.map((r) => (
                      <li key={r.id}>{r.name}</li>
                    ))}
                  </ul>
                </div>
              )}

              {deleteGroupTargets.length > 0 && (
                <label className="block space-y-1">
                  <span className="font-medium text-zinc-200">
                    Reassign targets before deleting (optional):
                  </span>
                  <select
                    aria-label="Reassign targets to group"
                    value={reassignToId}
                    onChange={(e) => setReassignToId(e.target.value)}
                    className="w-full rounded border border-border bg-canvas px-2.5 py-1.5 text-xs text-zinc-100"
                  >
                    <option value="">Leave targets Ungrouped</option>
                    {otherGroups.map((og) => (
                      <option key={og.id} value={og.id}>
                        Move to &ldquo;{og.name}&rdquo;
                      </option>
                    ))}
                  </select>
                </label>
              )}
            </div>

            <div className="flex justify-end gap-2 pt-1">
              <button
                type="button"
                onClick={() => setDeleteGroup(null)}
                className="rounded-md border border-border bg-elevated px-3 py-1.5 text-xs text-zinc-300"
              >
                Cancel
              </button>
              <button
                type="button"
                disabled={deletingGroup}
                onClick={() => void handleConfirmDeleteGroup()}
                className="rounded-md bg-rose-500 px-3.5 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-rose-400 disabled:opacity-50"
              >
                {deletingGroup ? "Deleting..." : "Confirm Delete Group"}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
