"use client";

import React, { useEffect, useState } from "react";
import { Globe, Save, Shield } from "lucide-react";
import { ApiError, apiRequest, type SystemSettings } from "@/lib/api";
import {
  DEFAULT_EVIDENCE_BRAND_NAME,
  saveEvidenceBrandName,
} from "@/lib/export-chart-png";
import { NumberInput } from "@/components/ui/NumberInput";

const PRESET_TIMEZONES = [
  { value: "", label: "Use Server ENV Fallback" },
  { value: "Asia/Jakarta", label: "Asia/Jakarta (WIB · UTC+7)" },
  { value: "Asia/Makassar", label: "Asia/Makassar (WITA · UTC+8)" },
  { value: "Asia/Jayapura", label: "Asia/Jayapura (WIT · UTC+9)" },
  { value: "Asia/Singapore", label: "Asia/Singapore (SGT · UTC+8)" },
  { value: "UTC", label: "UTC (UTC+0)" },
];

const PRESET_TZ_VALUES = new Set(PRESET_TIMEZONES.map((z) => z.value));

const SHARE_TTL_OPTIONS = [
  { value: 24, label: "24 Hours" },
  { value: 168, label: "7 Days (Default)" },
  { value: 720, label: "30 Days" },
  { value: 0, label: "Never Expires" },
];

export interface SettingsGeneralTabProps {
  settings: SystemSettings | null;
  onSettingsUpdated: (next: SystemSettings) => void;
  onStatus: (msg: string | null) => void;
  onError: (msg: string | null) => void;
}

export function SettingsGeneralTab({
  settings,
  onSettingsUpdated,
  onStatus,
  onError,
}: SettingsGeneralTabProps) {
  const [brandName, setBrandName] = useState("");
  const [publicBaseUrl, setPublicBaseUrl] = useState("");
  const [alertLinkMode, setAlertLinkMode] = useState<"share" | "dashboard">("share");
  const [shareLinkTTLHours, setShareLinkTTLHours] = useState<number>(168);
  const [tzMode, setTzMode] = useState<string>("");
  const [customTz, setCustomTz] = useState("");
  const [rawDays, setRawDays] = useState(14);
  const [aggDays, setAggDays] = useState(730);
  const [savingGeneral, setSavingGeneral] = useState(false);

  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [savingPassword, setSavingPassword] = useState(false);

  useEffect(() => {
    if (!settings) return;
    setBrandName((settings.brand_name ?? "").trim());
    setPublicBaseUrl((settings.public_base_url ?? "").trim());
    setAlertLinkMode(
      settings.alert_link_mode === "dashboard" ? "dashboard" : "share"
    );
    setShareLinkTTLHours(
      typeof settings.share_link_ttl_hours === "number"
        ? settings.share_link_ttl_hours
        : 168
    );
    const storedTz = (settings.alert_timezone ?? "").trim();
    if (PRESET_TZ_VALUES.has(storedTz)) {
      setTzMode(storedTz);
      setCustomTz("");
    } else {
      setTzMode("__custom__");
      setCustomTz(storedTz);
    }
    setRawDays(settings.raw_retention_days ?? 14);
    setAggDays(settings.agg_retention_days ?? 730);
  }, [settings]);

  const effectiveBaseUrl =
    publicBaseUrl.trim().replace(/\/+$/, "") ||
    settings?.effective_public_base_url ||
    "";
  const resolvedTzInput = tzMode === "__custom__" ? customTz.trim() : tzMode;
  const effectiveTimezone =
    resolvedTzInput || settings?.effective_alert_timezone || "Asia/Jakarta";

  async function handleSaveGeneral(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    setSavingGeneral(true);
    try {
      const cleanBrand = brandName.trim();
      const updated = await apiRequest<SystemSettings>("/api/settings", {
        method: "PUT",
        body: JSON.stringify({
          brand_name: cleanBrand,
          public_base_url: publicBaseUrl.trim(),
          alert_link_mode: alertLinkMode,
          share_link_ttl_hours: Number(shareLinkTTLHours),
          alert_timezone: resolvedTzInput,
          raw_retention_days: Number(rawDays),
          agg_retention_days: Number(aggDays),
        }),
      });
      setBrandName(cleanBrand);
      saveEvidenceBrandName(cleanBrand);
      onSettingsUpdated(updated);
      onStatus(
        "General settings, Telegram base URL, timezone, and retention saved live."
      );
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to save general settings"
      );
    } finally {
      setSavingGeneral(false);
    }
  }

  async function handlePasswordChange(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    setSavingPassword(true);
    try {
      await apiRequest("/api/auth/password", {
        method: "PUT",
        body: JSON.stringify({
          current_password: currentPassword,
          new_password: newPassword,
        }),
      });
      setCurrentPassword("");
      setNewPassword("");
      onStatus("Administrator password updated.");
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Password update failed"
      );
    } finally {
      setSavingPassword(false);
    }
  }

  return (
    <div className="space-y-6">
      <form
        onSubmit={handleSaveGeneral}
        className="rounded-lg border border-border bg-surface p-5 space-y-5"
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold text-zinc-100">
              Branding, Alert Links, Timezone &amp; Retention
            </h2>
            <p className="text-[11px] text-zinc-400">
              All changes apply live without restarting containers. Blank URL or Timezone falls back to server ENV.
            </p>
          </div>
          <span className="rounded border border-emerald-500/30 bg-emerald-500/10 px-2 py-0.5 font-mono text-[10px] text-emerald-300">
            LIVE SYNC
          </span>
        </div>

        {/* Screenshot Branding */}
        <div>
          <label
            htmlFor="brand-name"
            className="mb-1 block text-xs font-medium text-zinc-300"
          >
            Screenshot Watermark / Organization Name (Bottom-Left PNG)
          </label>
          <input
            id="brand-name"
            type="text"
            maxLength={80}
            placeholder={DEFAULT_EVIDENCE_BRAND_NAME}
            value={brandName}
            onChange={(e) => setBrandName(e.target.value)}
            className="w-full rounded border border-border bg-canvas px-3 py-2 text-sm font-mono text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
          />
          <div
            data-testid="watermark-live-preview"
            className="mt-2 flex items-center justify-between gap-2 rounded border border-border/70 bg-canvas/80 px-3 py-1.5 text-[11px]"
          >
            <div className="flex min-w-0 items-center gap-2">
              <span className="shrink-0 text-[10px] uppercase tracking-wider text-zinc-500">
                PNG Preview
              </span>
              <span
                data-testid="watermark-live-preview-text"
                className="truncate font-mono font-semibold text-zinc-200"
              >
                {brandName.trim() || DEFAULT_EVIDENCE_BRAND_NAME}
              </span>
            </div>
            <span
              className={`shrink-0 rounded border px-1.5 py-0.5 font-mono text-[10px] ${
                brandName.trim()
                  ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                  : "border-border bg-elevated text-zinc-400"
              }`}
            >
              {brandName.trim() ? "Custom" : "Default"}
            </span>
          </div>
          <p className="mt-1 text-[11px] text-zinc-400">
            Leave blank to automatically fallback to{" "}
            <span className="font-mono text-zinc-200">
              {DEFAULT_EVIDENCE_BRAND_NAME}
            </span>
            .
          </p>
        </div>

        {/* Public Base URL & Timezone */}
        <div className="grid gap-4 border-t border-border/70 pt-4 sm:grid-cols-2">
          <div>
            <label
              htmlFor="public-base-url"
              className="mb-1 flex items-center gap-1.5 text-xs font-medium text-zinc-300"
            >
              <Globe className="h-3.5 w-3.5 text-cyan-400" aria-hidden="true" />
              <span>Public Dashboard URL (Telegram Graph Links)</span>
            </label>
            <input
              id="public-base-url"
              type="url"
              maxLength={256}
              placeholder="https://smoker.company.com"
              value={publicBaseUrl}
              onChange={(e) => setPublicBaseUrl(e.target.value)}
              className="w-full rounded border border-border bg-canvas px-3 py-2 text-xs font-mono text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
            />
            <p className="mt-1 text-[11px] text-zinc-400">
              Effective:{" "}
              <span className="font-mono text-zinc-200">
                {effectiveBaseUrl || "Not configured (links omitted)"}
              </span>
            </p>
          </div>

          <div>
            <label
              htmlFor="alert-timezone"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              Alert Notification Timezone (IANA)
            </label>
            <select
              id="alert-timezone"
              value={tzMode}
              onChange={(e) => setTzMode(e.target.value)}
              className="w-full rounded border border-border bg-canvas px-3 py-2 text-xs font-mono text-zinc-100 focus:border-emerald-500 focus:outline-none"
            >
              {PRESET_TIMEZONES.map((tz) => (
                <option key={tz.value || "env"} value={tz.value}>
                  {tz.value === ""
                    ? `${tz.label} (${settings?.effective_alert_timezone || "Asia/Jakarta"})`
                    : tz.label}
                </option>
              ))}
              <option value="__custom__">Custom IANA Timezone...</option>
            </select>
            {tzMode === "__custom__" && (
              <input
                type="text"
                aria-label="Custom IANA timezone"
                placeholder="e.g. Europe/London, America/New_York"
                value={customTz}
                onChange={(e) => setCustomTz(e.target.value)}
                className="mt-2 w-full rounded border border-border bg-canvas px-3 py-1.5 text-xs font-mono text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
              />
            )}
            <p className="mt-1 text-[11px] text-zinc-400">
              Effective:{" "}
              <span className="font-mono text-zinc-200">{effectiveTimezone}</span>
            </p>
          </div>
        </div>

        {/* Telegram Graph Link Mode & Share TTL */}
        <div className="grid gap-4 border-t border-border/70 pt-4 sm:grid-cols-2">
          <div>
            <label
              htmlFor="alert-link-mode"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              Telegram Graph Link Mode
            </label>
            <select
              id="alert-link-mode"
              data-testid="alert-link-mode-select"
              value={alertLinkMode}
              onChange={(e) =>
                setAlertLinkMode(
                  e.target.value === "dashboard" ? "dashboard" : "share"
                )
              }
              className="w-full rounded border border-border bg-canvas px-3 py-2 text-xs font-mono text-zinc-100 focus:border-emerald-500 focus:outline-none"
            >
              <option value="share">
                Isolated Read-Only Share (/share/...)
              </option>
              <option value="dashboard">
                Admin Dashboard Deep Link (/?zoom=...)
              </option>
            </select>
            <p className="mt-1 text-[11px] text-zinc-400">
              {alertLinkMode === "share"
                ? "Opens 1 isolated target graph read-only without login (Copy PNG enabled, manual MTR blocked)."
                : "Redirects to Admin Dashboard zoom modal (requires admin login)."}
            </p>
          </div>

          <div>
            <label
              htmlFor="share-link-ttl"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              Read-Only Share Link Expiration (TTL)
            </label>
            <select
              id="share-link-ttl"
              data-testid="share-link-ttl-select"
              value={shareLinkTTLHours}
              onChange={(e) => setShareLinkTTLHours(Number(e.target.value))}
              className="w-full rounded border border-border bg-canvas px-3 py-2 text-xs font-mono text-zinc-100 focus:border-emerald-500 focus:outline-none"
            >
              {SHARE_TTL_OPTIONS.map((opt) => (
                <option key={opt.value} value={opt.value}>
                  {opt.label}
                </option>
              ))}
              {!SHARE_TTL_OPTIONS.some((o) => o.value === shareLinkTTLHours) && (
                <option value={shareLinkTTLHours}>
                  Custom ({shareLinkTTLHours}h)
                </option>
              )}
            </select>
            <p className="mt-1 text-[11px] text-zinc-400">
              Applies to both Telegram alert share links and manual Share Link copies.
            </p>
          </div>
        </div>

        {/* TimescaleDB Retention */}
        <div className="grid gap-4 border-t border-border/70 pt-4 sm:grid-cols-2">
          <div>
            <label
              htmlFor="raw-days"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              Raw 1s Samples Retention (Days · 1–90)
            </label>
            <NumberInput
              id="raw-days"
              min={1}
              max={90}
              emptyFallback={14}
              value={rawDays}
              onValueChange={setRawDays}
              className="w-full rounded border border-border bg-canvas px-3 py-2 text-sm font-mono text-zinc-100"
            />
          </div>
          <div>
            <label
              htmlFor="agg-days"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              Aggregates 1m/5m/1h Retention (Days · 30–3650)
            </label>
            <NumberInput
              id="agg-days"
              min={30}
              max={3650}
              emptyFallback={730}
              value={aggDays}
              onValueChange={setAggDays}
              className="w-full rounded border border-border bg-canvas px-3 py-2 text-sm font-mono text-zinc-100"
            />
          </div>
        </div>

        <div className="flex justify-end">
          <button
            type="submit"
            disabled={savingGeneral}
            className="inline-flex items-center gap-1.5 rounded-md bg-emerald-500 px-4 py-2 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{savingGeneral ? "Saving..." : "Save General Settings"}</span>
          </button>
        </div>
      </form>

      {/* Admin Password */}
      <form
        onSubmit={handlePasswordChange}
        className="rounded-lg border border-border bg-surface p-5 space-y-4"
      >
        <div className="flex items-center gap-2">
          <Shield className="h-4 w-4 text-cyan-400" aria-hidden="true" />
          <h2 className="text-sm font-semibold text-zinc-100">
            Update Admin Password
          </h2>
        </div>
        <div className="grid gap-4 sm:grid-cols-2">
          <div>
            <label htmlFor="cur-pw" className="mb-1 block text-xs text-zinc-300">
              Current Password
            </label>
            <input
              id="cur-pw"
              type="password"
              value={currentPassword}
              onChange={(e) => setCurrentPassword(e.target.value)}
              className="w-full rounded border border-border bg-canvas px-3 py-2 text-sm text-zinc-100"
            />
          </div>
          <div>
            <label htmlFor="new-pw" className="mb-1 block text-xs text-zinc-300">
              New Password (min 8 chars)
            </label>
            <input
              id="new-pw"
              type="password"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              className="w-full rounded border border-border bg-canvas px-3 py-2 text-sm text-zinc-100"
            />
          </div>
        </div>
        <div className="flex justify-end">
          <button
            type="submit"
            disabled={savingPassword}
            className="rounded-md border border-border bg-elevated px-4 py-2 text-xs font-semibold text-zinc-100 hover:border-zinc-500 disabled:opacity-50"
          >
            {savingPassword ? "Updating..." : "Update Password"}
          </button>
        </div>
      </form>
    </div>
  );
}
