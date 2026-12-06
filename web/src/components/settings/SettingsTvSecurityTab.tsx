"use client";

import React, { useState } from "react";
import {
  Check,
  Copy,
  KeyRound,
  Lock,
  Monitor,
  RefreshCw,
  Star,
  Trash2,
} from "lucide-react";
import {
  ApiError,
  apiRequest,
  type SystemSettings,
  type TVPreset,
} from "@/lib/api";

function generateSecureKioskToken(length = 32): string {
  const alphabet =
    "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
  const bytes = new Uint8Array(length);
  if (typeof crypto !== "undefined" && crypto.getRandomValues) {
    crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < length; i++) {
      bytes[i] = Math.floor(Math.random() * 256);
    }
  }
  let out = "";
  for (let i = 0; i < length; i++) {
    out += alphabet[bytes[i] % alphabet.length];
  }
  return `tvk_${out}`;
}

function summarizePresetConfig(config: Record<string, unknown> | undefined): string {
  if (!config || typeof config !== "object") return "Custom layout";
  const parts: string[] = [];
  if (typeof config.range === "string" && config.range) {
    parts.push(`Range: ${config.range}`);
  }
  if (typeof config.layoutMode === "string" && config.layoutMode) {
    parts.push(`Layout: ${config.layoutMode}`);
  }
  if (typeof config.groupFilter === "string" && config.groupFilter && config.groupFilter !== "all") {
    parts.push(`Group filter`);
  }
  return parts.length > 0 ? parts.join(" · ") : "Saved TV layout";
}

export interface SettingsTvSecurityTabProps {
  settings: SystemSettings | null;
  presets: TVPreset[];
  onSettingsUpdated: (next: SystemSettings) => void;
  onReloadAll: () => Promise<void>;
  onStatus: (msg: string | null) => void;
  onError: (msg: string | null) => void;
}

export function SettingsTvSecurityTab({
  settings,
  presets,
  onSettingsUpdated,
  onReloadAll,
  onStatus,
  onError,
}: SettingsTvSecurityTabProps) {
  const allowUnauth = settings?.noc_tv_allow_unauth ?? true;
  const kioskTokenSet = Boolean(settings?.noc_tv_kiosk_token_set);
  const kioskTokenHint = settings?.noc_tv_kiosk_token_hint ?? "";

  const [togglingAccess, setTogglingAccess] = useState(false);
  const [tokenInput, setTokenInput] = useState("");
  const [savingToken, setSavingToken] = useState(false);
  const [oneTimeKioskUrl, setOneTimeKioskUrl] = useState<string | null>(null);
  const [copiedUrl, setCopiedUrl] = useState(false);
  const [copiedPresetId, setCopiedPresetId] = useState<string | null>(null);

  const originBase =
    (settings?.effective_public_base_url ?? "").trim().replace(/\/+$/, "") ||
    (typeof window !== "undefined" ? window.location.origin : "");

  const securityBadge = !allowUnauth
    ? {
        label: "ADMIN LOGIN ONLY",
        cls: "border-rose-500/40 bg-rose-500/15 text-rose-300",
      }
    : kioskTokenSet
    ? {
        label: "KIOSK TOKEN PROTECTED",
        cls: "border-cyan-500/40 bg-cyan-500/15 text-cyan-300",
      }
    : {
        label: "LAN PUBLIC OPEN",
        cls: "border-amber-500/40 bg-amber-500/15 text-amber-200",
      };

  async function handleTogglePublicTv() {
    onStatus(null);
    onError(null);
    setTogglingAccess(true);
    const nextAllow = !allowUnauth;
    try {
      const updated = await apiRequest<SystemSettings>("/api/settings", {
        method: "PUT",
        body: JSON.stringify({ noc_tv_allow_unauth: nextAllow }),
      });
      onSettingsUpdated(updated);
      onStatus(
        nextAllow
          ? "Public /tv wallboard access enabled live (without restart)."
          : "Public /tv wallboard locked live — admin login session is now required."
      );
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to update TV access mode"
      );
    } finally {
      setTogglingAccess(false);
    }
  }

  async function handleSaveKioskToken(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    const clean = tokenInput.trim();
    if (clean.length < 8 || clean.length > 128) {
      onError("TV Kiosk Token must be between 8 and 128 characters.");
      return;
    }
    setSavingToken(true);
    try {
      const updated = await apiRequest<SystemSettings>("/api/settings", {
        method: "PUT",
        body: JSON.stringify({ noc_tv_kiosk_token: clean }),
      });
      onSettingsUpdated(updated);
      const url = `${originBase}/tv?key=${encodeURIComponent(clean)}`;
      setOneTimeKioskUrl(url);
      setTokenInput("");
      onStatus(
        "TV Kiosk Token encrypted and activated live. Copy the one-time Kiosk URL below for your NOC display."
      );
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to save TV kiosk token"
      );
    } finally {
      setSavingToken(false);
    }
  }

  async function handleClearKioskToken() {
    onStatus(null);
    onError(null);
    setSavingToken(true);
    try {
      const updated = await apiRequest<SystemSettings>("/api/settings", {
        method: "PUT",
        body: JSON.stringify({ clear_tv_kiosk_token: true }),
      });
      onSettingsUpdated(updated);
      setOneTimeKioskUrl(null);
      setTokenInput("");
      onStatus("TV Kiosk Token cleared live.");
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to clear TV kiosk token"
      );
    } finally {
      setSavingToken(false);
    }
  }

  async function handleCopyText(text: string, onSuccess: () => void) {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(text);
        onSuccess();
      }
    } catch {
      // Clipboard blocked in non-HTTPS contexts; keep URL visible for manual copy
    }
  }

  async function handleSetDefaultPreset(preset: TVPreset) {
    onStatus(null);
    onError(null);
    try {
      await apiRequest(`/api/tv/presets/${preset.id}`, {
        method: "PUT",
        body: JSON.stringify({
          slug: preset.slug,
          name: preset.name,
          config: preset.config,
          is_default: true,
        }),
      });
      onStatus(`"${preset.name}" is now the default /tv wallboard preset.`);
      await onReloadAll();
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to update default preset"
      );
    }
  }

  async function handleDeletePreset(preset: TVPreset) {
    onStatus(null);
    onError(null);
    try {
      await apiRequest(`/api/tv/presets/${preset.id}`, {
        method: "DELETE",
      });
      onStatus(`Deleted TV preset "${preset.name}".`);
      await onReloadAll();
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to delete TV preset"
      );
    }
  }

  return (
    <div className="space-y-6">
      {/* Live TV Access & Kiosk Token */}
      <div className="grid gap-6 lg:grid-cols-2">
        <section className="rounded-lg border border-border bg-surface p-5 space-y-4">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="flex items-center gap-2">
              <Lock className="h-4 w-4 text-cyan-400" aria-hidden="true" />
              <div>
                <h2 className="text-sm font-semibold text-zinc-100">
                  NOC TV Public Access (`/tv`)
                </h2>
                <p className="text-[11px] text-zinc-400">
                  Enforced live across HTTP `/api/tv/*` and WebSocket `/ws/live?scope=tv`.
                </p>
              </div>
            </div>
            <span
              data-testid="tv-security-mode-badge"
              className={`rounded border px-2 py-0.5 font-mono text-[10px] font-semibold ${securityBadge.cls}`}
            >
              {securityBadge.label}
            </span>
          </div>

          <div className="flex items-center justify-between gap-4 rounded border border-border bg-canvas/70 px-3.5 py-3">
            <div className="space-y-0.5">
              <p className="text-xs font-medium text-zinc-100">
                Allow Unauthenticated / Kiosk TV Access
              </p>
              <p className="text-[11px] text-zinc-400">
                {allowUnauth
                  ? kioskTokenSet
                    ? "Enabled — Wallboard requires the Kiosk Token (?key=...) or an Admin session."
                    : "Enabled — Wallboard is openly readable on LAN without login."
                  : "Disabled — Only logged-in Administrators can open /tv."}
              </p>
            </div>
            <button
              type="button"
              role="switch"
              aria-checked={allowUnauth}
              aria-label="Allow public TV access"
              data-testid="tv-allow-unauth-toggle"
              disabled={togglingAccess}
              onClick={() => void handleTogglePublicTv()}
              className={`shrink-0 inline-flex items-center gap-2 rounded-full border px-3 py-1 text-xs font-mono font-semibold transition-colors disabled:opacity-50 ${
                allowUnauth
                  ? "border-emerald-500/40 bg-emerald-500/15 text-emerald-300 hover:bg-emerald-500/25"
                  : "border-rose-500/40 bg-rose-500/15 text-rose-300 hover:bg-rose-500/25"
              }`}
            >
              <span
                className={`inline-block h-2 w-2 rounded-full ${
                  allowUnauth ? "bg-emerald-400" : "bg-rose-400"
                }`}
              />
              <span>{allowUnauth ? "ON" : "OFF"}</span>
            </button>
          </div>
        </section>

        <section className="rounded-lg border border-border bg-surface p-5 space-y-4">
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div className="flex items-center gap-2">
              <KeyRound className="h-4 w-4 text-emerald-400" aria-hidden="true" />
              <div>
                <h2 className="text-sm font-semibold text-zinc-100">
                  TV Kiosk Token (Optional Secret)
                </h2>
                <p className="text-[11px] text-zinc-400">
                  Encrypted in DB with AES-256-GCM. Issues an HttpOnly kiosk cookie scoped strictly to `/tv`.
                </p>
              </div>
            </div>
            <span
              data-testid="tv-kiosk-token-status"
              className={`rounded border px-2 py-0.5 font-mono text-[10px] ${
                kioskTokenSet
                  ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                  : "border-border bg-elevated text-zinc-400"
              }`}
            >
              {kioskTokenSet ? `SET (${kioskTokenHint || "****"})` : "NOT SET"}
            </span>
          </div>

          <form onSubmit={handleSaveKioskToken} className="space-y-3">
            <div className="flex gap-2">
              <input
                type="text"
                aria-label="New TV kiosk token"
                placeholder="Enter 8–128 char token or click Generate"
                value={tokenInput}
                onChange={(e) => setTokenInput(e.target.value)}
                className="flex-1 rounded border border-border bg-canvas px-3 py-1.5 text-xs font-mono text-zinc-100"
              />
              <button
                type="button"
                onClick={() => setTokenInput(generateSecureKioskToken(28))}
                className="inline-flex items-center gap-1 rounded border border-border bg-elevated px-2.5 py-1.5 text-xs text-zinc-200 hover:border-zinc-500"
              >
                <RefreshCw className="h-3.5 w-3.5" aria-hidden="true" />
                <span>Generate</span>
              </button>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-2">
              {kioskTokenSet ? (
                <button
                  type="button"
                  disabled={savingToken}
                  onClick={() => void handleClearKioskToken()}
                  className="rounded border border-rose-500/40 bg-rose-500/10 px-3 py-1.5 text-xs font-medium text-rose-300 hover:bg-rose-500/20 disabled:opacity-50"
                >
                  Clear Token
                </button>
              ) : (
                <span className="text-[11px] text-zinc-500">
                  Leave unset for open LAN `/tv` (when Public Access is ON).
                </span>
              )}
              <button
                type="submit"
                disabled={savingToken || !tokenInput.trim()}
                className="rounded bg-emerald-500 px-3.5 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
              >
                {savingToken ? "Saving..." : "Save Kiosk Token"}
              </button>
            </div>
          </form>

          {oneTimeKioskUrl && (
            <div
              data-testid="tv-onetime-kiosk-url"
              className="rounded border border-emerald-500/40 bg-emerald-500/10 p-3 space-y-2"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="text-[11px] font-semibold text-emerald-300">
                  One-Time Kiosk URL (Shown Once — Copy Now)
                </span>
                <button
                  type="button"
                  onClick={() =>
                    void handleCopyText(oneTimeKioskUrl, () => {
                      setCopiedUrl(true);
                      setTimeout(() => setCopiedUrl(false), 2000);
                    })
                  }
                  className="inline-flex items-center gap-1 rounded border border-emerald-400/50 bg-canvas px-2 py-0.5 text-[11px] font-medium text-emerald-200 hover:bg-emerald-500/20"
                >
                  {copiedUrl ? (
                    <Check className="h-3 w-3" aria-hidden="true" />
                  ) : (
                    <Copy className="h-3 w-3" aria-hidden="true" />
                  )}
                  <span>{copiedUrl ? "Copied" : "Copy URL"}</span>
                </button>
              </div>
              <code className="block break-all rounded bg-canvas/80 px-2 py-1.5 font-mono text-[11px] text-zinc-100">
                {oneTimeKioskUrl}
              </code>
            </div>
          )}
        </section>
      </div>

      {/* Server TV Presets Manager */}
      <section className="rounded-lg border border-border bg-surface p-5 space-y-4">
        <div className="flex items-center gap-2">
          <Monitor className="h-4 w-4 text-cyan-400" aria-hidden="true" />
          <div>
            <h2 className="text-sm font-semibold text-zinc-100">
              Server TV Wallboard Presets ({presets.length})
            </h2>
            <p className="text-[11px] text-zinc-400">
              Manage layouts saved from the `/tv` wallboard toolbar. Set a default preset for newly opened NOC screens.
            </p>
          </div>
        </div>

        {presets.length === 0 ? (
          <div className="rounded border border-dashed border-border p-4 text-xs text-zinc-400">
            No server TV presets saved yet. Save a layout directly from the <span className="font-mono text-zinc-200">/tv</span> page toolbar.
          </div>
        ) : (
          <div className="space-y-2">
            {presets.map((p) => {
              const presetLink = `${originBase}/tv?preset=${encodeURIComponent(p.slug)}`;
              return (
                <div
                  key={p.id}
                  data-testid={`tv-preset-row-${p.slug}`}
                  className="flex flex-wrap items-center justify-between gap-3 rounded border border-border bg-elevated/40 px-3.5 py-2.5 text-xs"
                >
                  <div className="min-w-0 space-y-0.5">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-semibold text-zinc-100">{p.name}</span>
                      <span className="rounded border border-border bg-canvas px-1.5 py-0.5 font-mono text-[10px] text-zinc-400">
                        {p.slug}
                      </span>
                      {p.is_default && (
                        <span className="rounded border border-emerald-500/40 bg-emerald-500/15 px-1.5 py-0.5 font-mono text-[10px] font-semibold text-emerald-300">
                          DEFAULT
                        </span>
                      )}
                    </div>
                    <p className="font-mono text-[11px] text-zinc-400">
                      {summarizePresetConfig(p.config)}
                    </p>
                  </div>

                  <div className="flex shrink-0 items-center gap-1.5">
                    {!p.is_default && (
                      <button
                        type="button"
                        aria-label={`Set default preset ${p.name}`}
                        onClick={() => void handleSetDefaultPreset(p)}
                        className="inline-flex items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/10 px-2 py-1 text-[11px] text-emerald-300 hover:bg-emerald-500/20"
                      >
                        <Star className="h-3 w-3" aria-hidden="true" />
                        <span>Set Default</span>
                      </button>
                    )}
                    <button
                      type="button"
                      aria-label={`Copy link for preset ${p.name}`}
                      onClick={() =>
                        void handleCopyText(presetLink, () => {
                          setCopiedPresetId(p.id);
                          setTimeout(() => setCopiedPresetId(null), 2000);
                        })
                      }
                      className="inline-flex items-center gap-1 rounded border border-border bg-canvas px-2 py-1 text-[11px] text-zinc-300 hover:border-zinc-500"
                    >
                      {copiedPresetId === p.id ? (
                        <Check className="h-3 w-3 text-emerald-400" aria-hidden="true" />
                      ) : (
                        <Copy className="h-3 w-3" aria-hidden="true" />
                      )}
                      <span>{copiedPresetId === p.id ? "Copied" : "Copy Link"}</span>
                    </button>
                    <button
                      type="button"
                      aria-label={`Delete preset ${p.name}`}
                      onClick={() => void handleDeletePreset(p)}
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
    </div>
  );
}
