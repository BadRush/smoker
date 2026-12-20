"use client";

import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  Check,
  Copy,
  KeyRound,
  Pencil,
  Plus,
  Radio,
  Search,
  ServerCrash,
  Trash2,
  X,
} from "lucide-react";
import { isEditableTarget } from "@/components/layout/KeyboardShortcutsModal";
import { formatDateTime24 } from "@/lib/date-format";
import {
  ApiError,
  apiRequest,
  type CreateProbeResponse,
  type DomainSettings,
  type Probe,
} from "@/lib/api";

interface ClusterProbesTabProps {
  probes: Probe[];
  loading: boolean;
  error: string | null;
  centralVersion?: string;
  haActivePassive: boolean;
  suggestedBackupUrl?: string;
  onRefresh: () => Promise<void>;
}

function normalizeVersionTag(raw?: string): string {
  const s = (raw ?? "").trim();
  if (!s) return "";
  if (/^\d+\.\d+/.test(s)) return `v${s}`;
  return s;
}

function isVersionOutdated(probeVer?: string, centralVer?: string): boolean {
  const pv = normalizeVersionTag(probeVer).toLowerCase();
  const cv = normalizeVersionTag(centralVer).toLowerCase();
  if (!pv || !cv) return false;
  return pv !== cv;
}

function formatCompactSeen(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const now = new Date();
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate();
  const hh = String(d.getHours()).padStart(2, "0");
  const mm = String(d.getMinutes()).padStart(2, "0");
  const ss = String(d.getSeconds()).padStart(2, "0");
  if (sameDay) {
    return `${hh}:${mm}:${ss}`;
  }
  const months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
  return `${String(d.getDate()).padStart(2, "0")} ${months[d.getMonth()]} · ${hh}:${mm}`;
}

function normalizeWsUrl(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  let out = trimmed;
  if (/^https:\/\//i.test(out)) {
    out = "wss://" + out.slice(8);
  } else if (/^http:\/\//i.test(out)) {
    out = "ws://" + out.slice(7);
  } else if (!/^wss?:\/\//i.test(out)) {
    out = "ws://" + out;
  }
  out = out.replace(/\/+$/, "");
  if (!out.endsWith("/ws/probe")) {
    out = `${out}/ws/probe`;
  }
  return out;
}

export function ClusterProbesTab({
  probes,
  loading,
  error,
  centralVersion,
  haActivePassive,
  suggestedBackupUrl = "",
  onRefresh,
}: ClusterProbesTabProps) {
  const [actionError, setActionError] = useState<string | null>(null);
  const [statusFilter, setStatusFilter] = useState<"all" | "online" | "offline">("all");
  const [searchQuery, setSearchQuery] = useState("");

  // Add / Edit modal
  const [showModal, setShowModal] = useState(false);
  const [editingProbe, setEditingProbe] = useState<Probe | null>(null);
  const [name, setName] = useState("");
  const [location, setLocation] = useState("");
  const [formErr, setFormErr] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  // Type-to-confirm Remove modal
  const [deletingProbe, setDeletingProbe] = useState<Probe | null>(null);
  const [deleteConfirmText, setDeleteConfirmText] = useState("");
  const [deleting, setDeleting] = useState(false);

  // One-time Enrollment Snippets
  const [provisioned, setProvisioned] = useState<CreateProbeResponse | null>(null);
  const [canonicalProbeWsUrl, setCanonicalProbeWsUrl] = useState("");
  const [canonicalDomain, setCanonicalDomain] = useState("");
  const [uplinkMode, setUplinkMode] = useState<"public" | "routed">("public");
  const [routedAddr, setRoutedAddr] = useState("");
  const [backupUrlInput, setBackupUrlInput] = useState("");
  const [backupUrlTouched, setBackupUrlTouched] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  useEffect(() => {
    if (haActivePassive && suggestedBackupUrl && !backupUrlTouched) {
      setBackupUrlInput(suggestedBackupUrl);
    }
  }, [haActivePassive, suggestedBackupUrl, backupUrlTouched]);

  useEffect(() => {
    void apiRequest<DomainSettings>("/api/settings/domain")
      .then((dom) => {
        if (dom?.effective_probe_ws_url) {
          setCanonicalProbeWsUrl(dom.effective_probe_ws_url);
          setCanonicalDomain(dom.domain ?? "");
        }
      })
      .catch(() => {
        // Optional sync: fall back to current browser host when unconfigured
      });
  }, []);

  const openCreateModal = useCallback(() => {
    setEditingProbe(null);
    setName("");
    setLocation("");
    setFormErr(null);
    setShowModal(true);
  }, []);

  function openEditModal(probe: Probe) {
    setEditingProbe(probe);
    setName(probe.name);
    setLocation(probe.location_label);
    setFormErr(null);
    setShowModal(true);
  }

  const closeModal = useCallback(() => {
    setShowModal(false);
    setEditingProbe(null);
    setFormErr(null);
  }, []);

  const closeDeleteModal = useCallback(() => {
    setDeletingProbe(null);
    setDeleteConfirmText("");
  }, []);

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        if (deletingProbe) {
          e.preventDefault();
          closeDeleteModal();
          return;
        }
        if (showModal) {
          e.preventDefault();
          closeModal();
          return;
        }
      }
      if (
        !showModal &&
        !deletingProbe &&
        !isEditableTarget(e.target) &&
        !e.ctrlKey &&
        !e.metaKey &&
        !e.altKey &&
        e.key.toLowerCase() === "n"
      ) {
        e.preventDefault();
        openCreateModal();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [showModal, deletingProbe, closeModal, closeDeleteModal, openCreateModal]);

  async function handleSubmitProbe(e: React.FormEvent) {
    e.preventDefault();
    setFormErr(null);
    const trimmedName = name.trim();
    const trimmedLoc = location.trim();
    if (trimmedName.length < 2 || trimmedName.length > 80) {
      setFormErr("Probe name must be 2 to 80 characters.");
      return;
    }
    if (trimmedLoc.length > 120) {
      setFormErr("Location label must be 120 characters or fewer.");
      return;
    }

    setSaving(true);
    try {
      if (editingProbe) {
        await apiRequest<Probe>(`/api/probes/${editingProbe.id}`, {
          method: "PUT",
          body: JSON.stringify({
            name: trimmedName,
            location_label: trimmedLoc,
            isp_asn: "",
          }),
        });
        closeModal();
      } else {
        const res = await apiRequest<CreateProbeResponse>("/api/probes", {
          method: "POST",
          body: JSON.stringify({
            name: trimmedName,
            location_label: trimmedLoc,
          }),
        });
        setProvisioned(res);
        closeModal();
        setName("");
        setLocation("");
      }
      await onRefresh();
    } catch (err) {
      setFormErr(
        err instanceof ApiError
          ? err.detail
          : editingProbe
          ? "Update probe failed"
          : "Create probe failed"
      );
    } finally {
      setSaving(false);
    }
  }

  async function handleRotate(id: string) {
    setActionError(null);
    try {
      const res = await apiRequest<CreateProbeResponse>(
        `/api/probes/${id}/rotate-token`,
        { method: "POST" }
      );
      setProvisioned(res);
    } catch (err) {
      setActionError(
        err instanceof ApiError ? err.detail : "Rotate token failed"
      );
    }
  }

  function requestRemove(probe: Probe) {
    if ((probe.assigned_target_count ?? 0) > 0) return;
    setActionError(null);
    setDeletingProbe(probe);
    setDeleteConfirmText("");
  }

  async function confirmRemoveProbe(e: React.FormEvent) {
    e.preventDefault();
    if (!deletingProbe) return;
    if (deleteConfirmText.trim() !== deletingProbe.name) return;
    setDeleting(true);
    setActionError(null);
    try {
      await apiRequest(`/api/probes/${deletingProbe.id}`, {
        method: "DELETE",
      });
      closeDeleteModal();
      await onRefresh();
    } catch (err) {
      setActionError(
        err instanceof ApiError ? err.detail : "Remove probe failed"
      );
      closeDeleteModal();
    } finally {
      setDeleting(false);
    }
  }

  function primaryWsEndpoint(): string {
    if (uplinkMode === "routed") {
      const fallbackHost =
        typeof window !== "undefined" ? window.location.host : "10.10.0.5:8080";
      const clean = routedAddr
        .trim()
        .replace(/^wss?:\/\//i, "")
        .replace(/\/ws\/probe\/?$/i, "")
        .replace(/\/+$/, "");
      return `ws://${clean || fallbackHost}/ws/probe`;
    }
    if (canonicalProbeWsUrl) {
      return canonicalProbeWsUrl;
    }
    if (typeof window === "undefined") {
      return "wss://your-smoker-domain/ws/probe";
    }
    const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
    return `${proto}//${window.location.host}/ws/probe`;
  }

  const effectivePrimaryUrl = primaryWsEndpoint();
  const normalizedBackupUrls = backupUrlInput
    .split(",")
    .map((s) => normalizeWsUrl(s))
    .filter((u) => u && u !== effectivePrimaryUrl);
  const combinedCentralUrls =
    normalizedBackupUrls.length > 0
      ? [effectivePrimaryUrl, ...normalizedBackupUrls].join(",")
      : "";

  function copyText(key: string, text: string) {
    if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(text).catch(() => {
        // Fallback below if clipboard permission denied
      });
    } else if (typeof document !== "undefined") {
      try {
        const ta = document.createElement("textarea");
        ta.value = text;
        ta.setAttribute("readonly", "");
        ta.style.position = "fixed";
        ta.style.opacity = "0";
        document.body.appendChild(ta);
        ta.select();
        document.execCommand("copy");
        document.body.removeChild(ta);
      } catch {
        // Best-effort clipboard fallback for non-HTTPS LAN access
      }
    }
    setCopiedKey(key);
    setTimeout(() => setCopiedKey(null), 2000);
  }

  const setupCmdSnippet = provisioned
    ? combinedCentralUrls
      ? `git clone https://github.com/BadRush/smoker.git && cd smoker && ./scripts/setup.sh --role probe --central-urls "${combinedCentralUrls}" --probe-token "${provisioned.token}" --yes`
      : `git clone https://github.com/BadRush/smoker.git && cd smoker && ./scripts/setup.sh --role probe --central-url "${effectivePrimaryUrl}" --probe-token "${provisioned.token}" --yes`
    : "";

  const composeSnippet = provisioned
    ? `services:
  smoker-probe:
    build:
      context: https://github.com/BadRush/smoker.git
      dockerfile: deploy/docker/probe.Dockerfile
    container_name: smoker-probe
    restart: unless-stopped
    network_mode: host
    cap_drop:
      - ALL
    cap_add:
      - NET_RAW
    environment:
      CENTRAL_URL: ${effectivePrimaryUrl}${
        combinedCentralUrls ? `\n      CENTRAL_URLS: ${combinedCentralUrls}` : ""
      }
      PROBE_TOKEN: ${provisioned.token}
      DATA_DIR: /data
      MAX_BUFFER_MB: "1024"
      MAX_BUFFER_HOURS: "168"
    volumes:
      - probe_remote_data:/data

volumes:
  probe_remote_data:`
    : "";

  const envSnippet = provisioned
    ? `CENTRAL_URL=${effectivePrimaryUrl}${
        combinedCentralUrls ? `\nCENTRAL_URLS=${combinedCentralUrls}` : ""
      }
PROBE_TOKEN=${provisioned.token}
PROBE_TLS_INSECURE_SKIP_VERIFY=false
MAX_BUFFER_MB=1024
MAX_BUFFER_HOURS=168`
    : "";

  const onlineCount = useMemo(
    () => probes.filter((p) => p.status !== "offline").length,
    [probes]
  );
  const offlineCount = probes.length - onlineCount;

  const filteredProbes = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return probes.filter((p) => {
      if (statusFilter === "online" && p.status === "offline") return false;
      if (statusFilter === "offline" && p.status !== "offline") return false;
      if (
        q &&
        !`${p.name} ${p.location_label} ${p.ip_address ?? ""} ${p.peer_ip ?? ""}`
          .toLowerCase()
          .includes(q)
      ) {
        return false;
      }
      return true;
    });
  }, [probes, statusFilter, searchQuery]);

  return (
    <div className="space-y-4">
      {/* Filter & Add Probe Toolbar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <div
            role="group"
            aria-label="Filter probes by status"
            className="inline-flex rounded-md border border-border bg-surface p-0.5 text-xs"
          >
            <button
              type="button"
              onClick={() => setStatusFilter("all")}
              className={`rounded px-2.5 py-1 transition-colors ${
                statusFilter === "all"
                  ? "bg-elevated font-semibold text-zinc-100"
                  : "text-zinc-400 hover:text-zinc-200"
              }`}
            >
              All ({probes.length})
            </button>
            <button
              type="button"
              onClick={() => setStatusFilter("online")}
              className={`rounded px-2.5 py-1 transition-colors ${
                statusFilter === "online"
                  ? "bg-emerald-500/20 font-semibold text-emerald-300"
                  : "text-zinc-400 hover:text-zinc-200"
              }`}
            >
              Online ({onlineCount})
            </button>
            <button
              type="button"
              onClick={() => setStatusFilter("offline")}
              className={`rounded px-2.5 py-1 transition-colors ${
                statusFilter === "offline"
                  ? "bg-rose-500/20 font-semibold text-rose-300"
                  : "text-zinc-400 hover:text-zinc-200"
              }`}
            >
              Offline ({offlineCount})
            </button>
          </div>

          <div className="relative">
            <Search
              className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-zinc-500"
              aria-hidden="true"
            />
            <input
              type="text"
              aria-label="Filter probes"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder="Filter probe name, location, or IP..."
              className="w-60 rounded-md border border-border bg-surface pl-8 pr-3 py-1.5 text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
            />
          </div>
        </div>

        <button
          type="button"
          onClick={openCreateModal}
          className="inline-flex items-center gap-1.5 rounded-md bg-emerald-500 px-3 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 transition-colors"
        >
          <Plus className="h-4 w-4" aria-hidden="true" />
          <span>Add Probe</span>
        </button>
      </div>

      {actionError && (
        <div
          role="alert"
          className="flex items-start justify-between gap-3 rounded-lg border border-rose-500/40 bg-rose-500/10 px-4 py-3 text-xs text-rose-200"
        >
          <span>{actionError}</span>
          <button
            type="button"
            onClick={() => setActionError(null)}
            aria-label="Dismiss error"
            className="rounded p-0.5 text-rose-300 hover:text-white"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
      )}

      {/* One-time Enrollment Snippets */}
      {provisioned && (
        <div className="rounded-lg border border-cyan-500/40 bg-surface p-5 space-y-4">
          <div className="flex items-start justify-between gap-4">
            <div>
              <h2 className="text-sm font-bold text-cyan-300">
                Probe Enrolled: {provisioned.probe.name}
              </h2>
              <p className="text-xs text-zinc-400 mt-0.5">
                Copy this token or deployment snippet now. For security, the
                plaintext token is not stored and will not be displayed again.
              </p>
            </div>
            <button
              type="button"
              onClick={() => setProvisioned(null)}
              aria-label="Close enrollment snippet"
              className="rounded p-1 text-zinc-400 hover:text-white"
            >
              <X className="h-4 w-4" />
            </button>
          </div>

          <div className="space-y-2.5 rounded-md border border-border bg-canvas/60 p-3">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-[11px] font-mono uppercase tracking-wide text-zinc-400 mr-1">
                Uplink Path:
              </span>
              <button
                type="button"
                aria-pressed={uplinkMode === "public"}
                onClick={() => setUplinkMode("public")}
                className={`rounded border px-2.5 py-1 text-xs font-mono ${
                  uplinkMode === "public"
                    ? "border-emerald-500 bg-emerald-500 font-semibold text-zinc-950"
                    : "border-border bg-elevated text-zinc-300"
                }`}
              >
                {canonicalDomain
                  ? `Canonical Domain (${canonicalDomain})`
                  : "Domain / Reverse Proxy (WSS / Current Host)"}
              </button>
              <button
                type="button"
                aria-pressed={uplinkMode === "routed"}
                onClick={() => setUplinkMode("routed")}
                className={`rounded border px-2.5 py-1 text-xs font-mono ${
                  uplinkMode === "routed"
                    ? "border-emerald-500 bg-emerald-500 font-semibold text-zinc-950"
                    : "border-border bg-elevated text-zinc-300"
                }`}
              >
                Routed / LAN / VPN IP (Direct WS)
              </button>
              {uplinkMode === "routed" && (
                <input
                  type="text"
                  aria-label="Routed Central IP and port"
                  value={routedAddr}
                  onChange={(e) => setRoutedAddr(e.target.value)}
                  placeholder="e.g. 10.10.0.5:8080"
                  className="ml-auto w-52 rounded border border-border bg-surface px-2.5 py-1 text-xs font-mono text-zinc-100"
                />
              )}
            </div>

            <div className="flex flex-wrap items-center gap-2 pt-2 border-t border-border/60">
              <label
                htmlFor="ha-backup-central-url"
                className="text-[11px] font-mono uppercase tracking-wide text-zinc-400"
              >
                HA Backup Central URL{haActivePassive ? " (CENTRAL_URLS)" : " (Optional)"}:
              </label>
              <input
                id="ha-backup-central-url"
                type="text"
                value={backupUrlInput}
                onChange={(e) => {
                  setBackupUrlTouched(true);
                  setBackupUrlInput(e.target.value);
                }}
                placeholder={
                  suggestedBackupUrl || "e.g. ws://<STANDBY_PRIVATE_IP>:8080/ws/probe"
                }
                className="flex-1 min-w-[220px] rounded border border-border bg-surface px-2.5 py-1 text-xs font-mono text-zinc-100 placeholder-zinc-500"
              />
            </div>
          </div>

          <div>
            <div className="mb-1 flex items-center justify-between text-xs font-mono text-zinc-400">
              <span>One-Line Setup Script (Recommended)</span>
              <button
                type="button"
                onClick={() => copyText("setup", setupCmdSnippet)}
                className="inline-flex items-center gap-1 text-cyan-400 hover:text-cyan-300"
              >
                {copiedKey === "setup" ? (
                  <Check className="h-3.5 w-3.5" />
                ) : (
                  <Copy className="h-3.5 w-3.5" />
                )}
                <span>{copiedKey === "setup" ? "Copied" : "Copy"}</span>
              </button>
            </div>
            <pre className="overflow-x-auto rounded border border-border bg-canvas p-3 text-xs font-mono text-zinc-200">
              {setupCmdSnippet}
            </pre>
          </div>

          <div>
            <div className="mb-1 flex items-center justify-between text-xs font-mono text-zinc-400">
              <span>docker-compose.yml (Remote Probe)</span>
              <button
                type="button"
                onClick={() => copyText("compose", composeSnippet)}
                className="inline-flex items-center gap-1 text-cyan-400 hover:text-cyan-300"
              >
                {copiedKey === "compose" ? (
                  <Check className="h-3.5 w-3.5" />
                ) : (
                  <Copy className="h-3.5 w-3.5" />
                )}
                <span>{copiedKey === "compose" ? "Copied" : "Copy"}</span>
              </button>
            </div>
            <pre className="overflow-x-auto rounded border border-border bg-canvas p-3 text-xs font-mono text-zinc-200">
              {composeSnippet}
            </pre>
          </div>

          <div>
            <div className="mb-1 flex items-center justify-between text-xs font-mono text-zinc-400">
              <span>.probe.env (for deploy/docker/probe-agent.compose.yml)</span>
              <button
                type="button"
                onClick={() => copyText("env", envSnippet)}
                className="inline-flex items-center gap-1 text-cyan-400 hover:text-cyan-300"
              >
                {copiedKey === "env" ? (
                  <Check className="h-3.5 w-3.5" />
                ) : (
                  <Copy className="h-3.5 w-3.5" />
                )}
                <span>{copiedKey === "env" ? "Copied" : "Copy"}</span>
              </button>
            </div>
            <pre className="overflow-x-auto rounded border border-border bg-canvas p-3 text-xs font-mono text-zinc-200">
              {envSnippet}
            </pre>
          </div>
        </div>
      )}

      {/* Probe Grid */}
      {loading ? (
        <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
          {[1, 2, 3].map((i) => (
            <div
              key={i}
              className="h-44 animate-pulse rounded-lg border border-border bg-surface"
            />
          ))}
        </div>
      ) : error ? (
        <div className="rounded-lg border border-rose-500/40 bg-rose-500/10 p-6 text-center text-sm text-rose-200">
          <ServerCrash className="mx-auto mb-2 h-6 w-6 text-rose-400" />
          {error}
        </div>
      ) : probes.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border bg-surface p-10 text-center text-sm text-zinc-400">
          No probes registered yet.
        </div>
      ) : filteredProbes.length === 0 ? (
        <div className="rounded-lg border border-dashed border-border bg-surface p-10 text-center text-xs text-zinc-400">
          No probes match the current filter.
        </div>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
          {filteredProbes.map((p) => {
            const assignedCount = p.assigned_target_count ?? 0;
            const monitoredCount = p.monitored_target_count ?? assignedCount;
            const globalCount = Math.max(0, monitoredCount - assignedCount);
            const removeBlocked = assignedCount > 0;
            const removeTitle = removeBlocked
              ? `Cannot remove: ${assignedCount} target(s) explicitly assigned to this probe. Unassign them in Targets first.`
              : `Remove probe ${p.name}`;

            const sourceIp = (p.ip_address ?? "").trim();
            const peerIp = (p.peer_ip ?? "").trim();
            const primaryIp = sourceIp || peerIp;
            const distinctPeerIp =
              !p.is_local && peerIp && peerIp !== primaryIp ? peerIp : "";
            const displayVersion = normalizeVersionTag(p.agent_version);
            const outdated = isVersionOutdated(p.agent_version, centralVersion);
            const clockWarn = Math.abs(p.clock_offset_ms) >= 50;
            const ipCopyKey = `ip-${p.id}`;

            return (
              <article
                key={p.id}
                data-testid={`probe-card-${p.id}`}
                className="rounded-lg border border-border bg-surface p-4 flex flex-col justify-between gap-3.5"
              >
                <div>
                  {/* Header: Name + LOCAL/REMOTE + Status */}
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0 flex items-center gap-2">
                      <Radio
                        className={`h-4 w-4 shrink-0 ${
                          p.status === "offline"
                            ? "text-rose-400"
                            : p.status === "syncing"
                            ? "text-cyan-400"
                            : "text-emerald-400"
                        }`}
                        aria-hidden="true"
                      />
                      <h2 className="truncate text-sm font-bold text-zinc-100">
                        {p.name}
                      </h2>
                      <span
                        className={`shrink-0 rounded px-1.5 py-0.5 text-[10px] font-mono font-semibold uppercase ${
                          p.is_local
                            ? "border border-cyan-500/30 bg-cyan-500/10 text-cyan-300"
                            : "border border-zinc-700 bg-elevated text-zinc-300"
                        }`}
                      >
                        {p.is_local ? "LOCAL" : "REMOTE"}
                      </span>
                    </div>
                    <span
                      className={`shrink-0 rounded px-2 py-0.5 text-[10px] font-mono font-semibold uppercase ${
                        p.status === "offline"
                          ? "bg-rose-500/20 text-rose-300 border border-rose-500/30"
                          : p.status === "syncing" || p.status === "buffering"
                          ? "bg-cyan-500/20 text-cyan-300 border border-cyan-500/30"
                          : "bg-emerald-500/15 text-emerald-400 border border-emerald-500/30"
                      }`}
                    >
                      {p.status}
                    </span>
                  </div>

                  {/* Identity Line: Location + IP Address (copyable) + Peer IP if NAT */}
                  <div className="mt-2 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs">
                    <span className="truncate text-zinc-300">
                      {p.location_label || "No location"}
                    </span>
                    {primaryIp && (
                      <>
                        <span className="text-zinc-600" aria-hidden="true">
                          &middot;
                        </span>
                        <button
                          type="button"
                          onClick={() => copyText(ipCopyKey, primaryIp)}
                          aria-label={`Copy IP ${primaryIp}`}
                          title="Copy IP address"
                          className="inline-flex items-center gap-1 rounded border border-border bg-canvas px-1.5 py-0.5 font-mono text-[11px] text-zinc-200 hover:border-cyan-500/50 transition-colors"
                        >
                          <span>{primaryIp}</span>
                          {copiedKey === ipCopyKey ? (
                            <Check
                              className="h-3 w-3 text-emerald-400"
                              aria-hidden="true"
                            />
                          ) : (
                            <Copy
                              className="h-3 w-3 text-zinc-500"
                              aria-hidden="true"
                            />
                          )}
                        </button>
                      </>
                    )}
                    {distinctPeerIp && (
                      <span
                        title="Peer / Public IP observed by Central"
                        className="font-mono text-[11px] text-zinc-400"
                      >
                        Peer {distinctPeerIp}
                      </span>
                    )}
                  </div>

                  {/* 4 Proportional Core Metrics */}
                  <dl className="mt-3.5 grid grid-cols-2 gap-x-3.5 gap-y-3 border-t border-border pt-3 font-mono tabular-nums">
                    <div>
                      <dt className="text-[10px] uppercase tracking-wider text-zinc-500">
                        TARGETS
                      </dt>
                      <dd className="mt-0.5 text-xs font-medium text-zinc-100">
                        {monitoredCount}
                        {globalCount > 0 && (
                          <span className="ml-1 text-[11px] font-normal text-zinc-400">
                            ({assignedCount} + {globalCount} global)
                          </span>
                        )}
                      </dd>
                    </div>
                    <div>
                      <dt className="text-[10px] uppercase tracking-wider text-zinc-500">
                        VERSION
                      </dt>
                      <dd className="mt-0.5 flex flex-wrap items-center gap-1.5 text-xs font-medium text-zinc-100">
                        <span>{displayVersion || "—"}</span>
                        {outdated && (
                          <span
                            data-testid={`probe-outdated-${p.id}`}
                            title={`Central is running ${normalizeVersionTag(centralVersion)}`}
                            className="rounded border border-amber-500/40 bg-amber-500/15 px-1.5 py-0 text-[10px] font-semibold text-amber-200"
                          >
                            Outdated
                          </span>
                        )}
                      </dd>
                    </div>
                    <div>
                      <dt className="text-[10px] uppercase tracking-wider text-zinc-500">
                        BUFFER
                      </dt>
                      <dd
                        className={`mt-0.5 text-xs font-medium ${
                          p.pending_backlog_count > 0
                            ? "text-amber-300"
                            : "text-emerald-400"
                        }`}
                      >
                        {p.pending_backlog_count > 0
                          ? `${p.pending_backlog_count.toLocaleString()} queued`
                          : "Synced"}
                      </dd>
                    </div>
                    <div>
                      <dt className="text-[10px] uppercase tracking-wider text-zinc-500">
                        CLOCK
                      </dt>
                      <dd
                        className={`mt-0.5 text-xs font-medium ${
                          clockWarn ? "text-amber-300" : "text-zinc-100"
                        }`}
                      >
                        {p.clock_offset_ms.toFixed(1)} ms
                      </dd>
                    </div>
                  </dl>
                </div>

                {/* Footer: Compact Last Seen + Actions */}
                <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border pt-3">
                  <span
                    className="font-mono text-[11px] text-zinc-500 tabular-nums"
                    title={
                      p.last_seen_at
                        ? formatDateTime24(p.last_seen_at)
                        : "Never seen"
                    }
                  >
                    {p.last_seen_at ? (
                      <>
                        Seen{" "}
                        <span className="text-zinc-300">
                          {formatCompactSeen(p.last_seen_at)}
                        </span>
                      </>
                    ) : (
                      "Never seen"
                    )}
                  </span>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => openEditModal(p)}
                      aria-label={`Edit probe ${p.name}`}
                      className="inline-flex items-center gap-1 rounded border border-border bg-elevated px-2.5 py-1 text-xs text-zinc-200 hover:border-cyan-500/40 hover:text-white"
                    >
                      <Pencil className="h-3.5 w-3.5" aria-hidden="true" />
                      <span>Edit</span>
                    </button>
                    {!p.is_local && (
                      <>
                        <button
                          type="button"
                          onClick={() => void handleRotate(p.id)}
                          className="inline-flex items-center gap-1 rounded border border-border bg-elevated px-2.5 py-1 text-xs text-zinc-300 hover:text-white"
                        >
                          <KeyRound className="h-3.5 w-3.5" aria-hidden="true" />
                          <span>Rotate Token</span>
                        </button>
                        <button
                          type="button"
                          disabled={removeBlocked}
                          aria-disabled={removeBlocked}
                          title={removeTitle}
                          aria-label={`Remove probe ${p.name}`}
                          onClick={() => requestRemove(p)}
                          className={`inline-flex items-center gap-1 rounded border px-2.5 py-1 text-xs transition-colors ${
                            removeBlocked
                              ? "border-zinc-800 bg-zinc-900/60 text-zinc-500 cursor-not-allowed"
                              : "border-rose-500/30 bg-rose-500/10 text-rose-300 hover:bg-rose-500/20"
                          }`}
                        >
                          <Trash2 className="h-3.5 w-3.5" aria-hidden="true" />
                          <span>Remove</span>
                        </button>
                      </>
                    )}
                  </div>
                </div>
              </article>
            );
          })}
        </div>
      )}

      {/* Add / Edit Probe Modal (2 clean fields: Probe Name & Location Label) */}
      {showModal && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="probe-modal-title"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
        >
          <div className="w-full max-w-md rounded-xl border border-border bg-surface p-5 shadow-2xl space-y-4">
            <div className="flex items-center justify-between">
              <h2
                id="probe-modal-title"
                className="text-base font-bold text-zinc-50"
              >
                {editingProbe ? "Edit Probe" : "Register Remote Probe"}
              </h2>
              <button
                type="button"
                onClick={closeModal}
                aria-label="Close modal"
                className="rounded p-1 text-zinc-400 hover:text-white"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            {formErr && (
              <div
                role="alert"
                className="rounded border border-rose-500/40 bg-rose-500/10 px-3 py-2 text-xs text-rose-200"
              >
                {formErr}
              </div>
            )}

            <form onSubmit={(e) => void handleSubmitProbe(e)} className="space-y-3">
              <div>
                <label
                  htmlFor="probe-name-input"
                  className="mb-1 block text-xs text-zinc-400"
                >
                  Probe Name *
                </label>
                <input
                  id="probe-name-input"
                  type="text"
                  required
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="e.g. DC-JAKARTA-01"
                  className="w-full rounded-md border border-border bg-canvas px-3 py-2 text-sm text-zinc-100 focus:border-emerald-500 focus:outline-none"
                />
              </div>

              <div>
                <label
                  htmlFor="probe-location-input"
                  className="mb-1 block text-xs text-zinc-400"
                >
                  Location Label
                </label>
                <input
                  id="probe-location-input"
                  type="text"
                  value={location}
                  onChange={(e) => setLocation(e.target.value)}
                  placeholder="e.g. DC Cyber 1 Jakarta"
                  className="w-full rounded-md border border-border bg-canvas px-3 py-2 text-sm text-zinc-100 focus:border-emerald-500 focus:outline-none"
                />
              </div>

              <div className="flex items-center justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={closeModal}
                  className="rounded-md border border-border bg-elevated px-3.5 py-2 text-xs text-zinc-300 hover:text-white"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={saving}
                  className="rounded-md bg-emerald-500 px-4 py-2 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
                >
                  {saving
                    ? "Saving..."
                    : editingProbe
                    ? "Save Changes"
                    : "Create Probe"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}

      {/* Safe Type-to-Confirm Remove Probe Modal */}
      {deletingProbe && (
        <div
          role="dialog"
          aria-modal="true"
          aria-labelledby="remove-probe-title"
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/75 p-4"
        >
          <div className="w-full max-w-md rounded-xl border border-rose-500/40 bg-surface p-5 shadow-2xl space-y-4">
            <div className="flex items-center justify-between">
              <h2
                id="remove-probe-title"
                className="text-base font-bold text-rose-200"
              >
                Remove Probe
              </h2>
              <button
                type="button"
                onClick={closeDeleteModal}
                aria-label="Close remove confirmation"
                className="rounded p-1 text-zinc-400 hover:text-white"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <p className="text-xs text-zinc-300 leading-relaxed">
              This will permanently revoke token access and remove{" "}
              <strong className="font-mono text-zinc-100">
                {deletingProbe.name}
              </strong>
              . No targets are explicitly assigned to this probe (global
              All-Probes targets will continue running on remaining probes).
            </p>

            <form
              onSubmit={(e) => void confirmRemoveProbe(e)}
              className="space-y-3"
            >
              <div>
                <label
                  htmlFor="confirm-remove-probe-input"
                  className="mb-1 block text-xs text-zinc-400"
                >
                  Type{" "}
                  <span className="font-mono text-zinc-100">
                    {deletingProbe.name}
                  </span>{" "}
                  to confirm
                </label>
                <input
                  id="confirm-remove-probe-input"
                  type="text"
                  autoFocus
                  value={deleteConfirmText}
                  onChange={(e) => setDeleteConfirmText(e.target.value)}
                  placeholder={deletingProbe.name}
                  className="w-full rounded-md border border-border bg-canvas px-3 py-2 text-xs font-mono text-zinc-100 focus:border-rose-500 focus:outline-none"
                />
              </div>

              <div className="flex items-center justify-end gap-2 pt-1">
                <button
                  type="button"
                  onClick={closeDeleteModal}
                  className="rounded-md border border-border bg-elevated px-3.5 py-1.5 text-xs text-zinc-300 hover:text-white"
                >
                  Cancel
                </button>
                <button
                  type="submit"
                  disabled={
                    deleting ||
                    deleteConfirmText.trim() !== deletingProbe.name
                  }
                  className="rounded-md bg-rose-600 px-3.5 py-1.5 text-xs font-semibold text-white hover:bg-rose-500 disabled:bg-rose-600/30 disabled:text-rose-300/50 disabled:cursor-not-allowed"
                >
                  {deleting ? "Removing..." : "Remove Probe"}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  );
}
