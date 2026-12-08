"use client";

import React, { useEffect, useState } from "react";
import { Plus, Save, X } from "lucide-react";
import {
  ApiError,
  apiRequest,
  type SecurityACLSettings,
  type SecurityACLSettingsInput,
} from "@/lib/api";

type TvAclMode = SecurityACLSettings["tv_acl_mode"];
type ProbeAclMode = SecurityACLSettings["probe_acl_mode"];
type SubRole = SecurityACLSettings["sub_role"];

function splitCidrList(raw: string): string[] {
  return raw
    .split(/[\s,]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function formatSingleIpAsCidr(ip: string): string {
  const clean = ip.trim();
  if (!clean) return "";
  if (clean.includes("/")) return clean;
  return clean.includes(":") ? `${clean}/128` : `${clean}/32`;
}

export interface SettingsAclTabProps {
  aclSettings: SecurityACLSettings | null;
  onAclUpdated: (next: SecurityACLSettings) => void;
  onStatus: (msg: string | null) => void;
  onError: (msg: string | null) => void;
}

export function SettingsAclTab({
  aclSettings,
  onAclUpdated,
  onStatus,
  onError,
}: SettingsAclTabProps) {
  const [ipAclEnabled, setIpAclEnabled] = useState(false);
  const [webCidrs, setWebCidrs] = useState<string[]>([]);
  const [cidrInput, setCidrInput] = useState("");
  const [tvMode, setTvMode] = useState<TvAclMode>("follow_web");
  const [tvCidrsText, setTvCidrsText] = useState("");
  const [probeMode, setProbeMode] = useState<ProbeAclMode>("any");
  const [probeCidrsText, setProbeCidrsText] = useState("");
  const [allowPublicShare, setAllowPublicShare] = useState(true);

  const [subUserEnabled, setSubUserEnabled] = useState(false);
  const [subUsername, setSubUsername] = useState("");
  const [subRole, setSubRole] = useState<SubRole>("readonly");
  const [subPassword, setSubPassword] = useState("");
  const [saving, setSaving] = useState(false);

  const detectedIp = (aclSettings?.detected_client_ip ?? "").trim();
  const subPasswordSet = Boolean(aclSettings?.sub_password_set);

  useEffect(() => {
    if (!aclSettings) return;
    setIpAclEnabled(Boolean(aclSettings.ip_acl_enabled));
    setWebCidrs(
      Array.isArray(aclSettings.web_allow_cidrs)
        ? aclSettings.web_allow_cidrs
        : []
    );
    setTvMode(aclSettings.tv_acl_mode ?? "follow_web");
    setTvCidrsText(
      Array.isArray(aclSettings.tv_allow_cidrs)
        ? aclSettings.tv_allow_cidrs.join(", ")
        : ""
    );
    setProbeMode(aclSettings.probe_acl_mode ?? "any");
    setProbeCidrsText(
      Array.isArray(aclSettings.probe_allow_cidrs)
        ? aclSettings.probe_allow_cidrs.join(", ")
        : ""
    );
    setAllowPublicShare(aclSettings.allow_public_share !== false);
    setSubUserEnabled(Boolean(aclSettings.sub_user_enabled));
    setSubUsername(aclSettings.sub_username ?? "");
    setSubRole(
      aclSettings.sub_role === "operator" ? "operator" : "readonly"
    );
    setSubPassword("");
  }, [aclSettings]);

  function addWebCidr(rawValue?: string) {
    const source = rawValue !== undefined ? rawValue : cidrInput;
    const items = splitCidrList(source).map(formatSingleIpAsCidr).filter(Boolean);
    if (items.length === 0) return;

    setWebCidrs((prev) => {
      const next = [...prev];
      for (const item of items) {
        if (!next.includes(item)) {
          next.push(item);
        }
      }
      return next;
    });
    if (rawValue === undefined) {
      setCidrInput("");
    }
  }

  function removeWebCidr(target: string) {
    setWebCidrs((prev) => prev.filter((item) => item !== target));
  }

  async function handleSave(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);

    const pendingWeb = [...webCidrs];
    if (cidrInput.trim()) {
      for (const item of splitCidrList(cidrInput).map(formatSingleIpAsCidr)) {
        if (item && !pendingWeb.includes(item)) {
          pendingWeb.push(item);
        }
      }
    }

    const payload: SecurityACLSettingsInput = {
      ip_acl_enabled: ipAclEnabled,
      web_allow_cidrs: pendingWeb,
      tv_acl_mode: tvMode,
      tv_allow_cidrs: splitCidrList(tvCidrsText),
      probe_acl_mode: probeMode,
      probe_allow_cidrs: splitCidrList(probeCidrsText),
      allow_public_share: allowPublicShare,
      sub_user_enabled: subUserEnabled,
      sub_username: subUsername.trim(),
      sub_role: subRole,
    };
    if (subPassword) {
      payload.sub_password = subPassword;
    }

    setSaving(true);
    try {
      const updated = await apiRequest<SecurityACLSettings>(
        "/api/settings/acl",
        {
          method: "PUT",
          body: JSON.stringify(payload),
        }
      );
      setCidrInput("");
      setSubPassword("");
      onAclUpdated(updated);
      onStatus("ACL & user access settings saved and applied live.");
    } catch (err) {
      if (err instanceof ApiError) {
        onError(err.detail);
      } else {
        onError("Failed to update ACL settings.");
      }
    } finally {
      setSaving(false);
    }
  }

  return (
    <form onSubmit={handleSave} className="space-y-5">
      {/* Compact 2-Card Status Strip */}
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="rounded-lg border border-border bg-surface p-4 space-y-1">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-zinc-400">
              Network IP ACL
            </span>
            <span
              data-testid="acl-status-badge"
              className={`rounded border px-2 py-0.5 font-mono text-[11px] ${
                ipAclEnabled
                  ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                  : "border-zinc-700 bg-zinc-800 text-zinc-400"
              }`}
            >
              {ipAclEnabled
                ? `ACTIVE · ${webCidrs.length} CIDR`
                : "DISABLED"}
            </span>
          </div>
          <div className="text-xs text-zinc-400">
            Your current IP:{" "}
            <span
              data-testid="acl-detected-ip"
              className="font-mono text-zinc-100"
            >
              {detectedIp || "—"}
            </span>
          </div>
        </div>

        <div className="rounded-lg border border-border bg-surface p-4 space-y-1">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-zinc-400">
              Restricted User
            </span>
            <span
              data-testid="acl-user-badge"
              className={`rounded border px-2 py-0.5 font-mono text-[11px] ${
                subUserEnabled
                  ? "border-cyan-500/40 bg-cyan-500/10 text-cyan-300"
                  : "border-zinc-700 bg-zinc-800 text-zinc-400"
              }`}
            >
              {subUserEnabled
                ? subRole === "operator"
                  ? "OPERATOR"
                  : "READ-ONLY"
                : "DISABLED"}
            </span>
          </div>
          <div className="text-xs text-zinc-400">
            Account:{" "}
            <span className="font-mono text-zinc-100">
              {subUserEnabled ? subUsername.trim() || "—" : "Off"}
            </span>{" "}
            · Targets, Alerts, TV Display
          </div>
        </div>
      </div>

      {/* Section 1: Network IP / CIDR ACL */}
      <div className="rounded-lg border border-border bg-surface p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-sm font-semibold text-zinc-100">
            Network IP Allowlist (ACL)
          </h2>
          <label className="inline-flex items-center gap-2 text-xs font-medium text-zinc-200 cursor-pointer">
            <input
              type="checkbox"
              data-testid="acl-enable-checkbox"
              checked={ipAclEnabled}
              onChange={(e) => setIpAclEnabled(e.target.checked)}
              className="h-4 w-4 accent-emerald-500"
            />
            <span>Enable IP ACL</span>
          </label>
        </div>

        <div className="space-y-3 border-t border-border pt-4">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <label
              htmlFor="acl-web-cidr-input"
              className="text-xs font-medium text-zinc-300"
            >
              Web UI &amp; API Allowlist CIDRs
            </label>
            {detectedIp && (
              <button
                type="button"
                data-testid="acl-add-my-ip-btn"
                onClick={() => addWebCidr(detectedIp)}
                className="inline-flex items-center gap-1 rounded border border-cyan-500/45 bg-cyan-500/15 px-2.5 py-1 font-mono text-[11px] text-cyan-200 hover:bg-cyan-500/25 transition-colors"
              >
                <Plus className="h-3 w-3" aria-hidden="true" />
                <span>Add My IP ({detectedIp})</span>
              </button>
            )}
          </div>

          <div className="flex gap-2">
            <input
              id="acl-web-cidr-input"
              type="text"
              value={cidrInput}
              onChange={(e) => setCidrInput(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  addWebCidr();
                }
              }}
              placeholder="e.g. 103.28.12.0/24 or 2001:db8::/32"
              className="min-w-0 flex-1 rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
            />
            <button
              type="button"
              data-testid="acl-add-cidr-btn"
              onClick={() => addWebCidr()}
              className="shrink-0 rounded-md border border-border bg-elevated px-3.5 py-2 text-xs font-medium text-zinc-200 hover:border-zinc-500 transition-colors"
            >
              Add CIDR
            </button>
          </div>

          {webCidrs.length > 0 ? (
            <div className="flex flex-wrap gap-2">
              {webCidrs.map((cidr) => (
                <span
                  key={cidr}
                  className="inline-flex items-center gap-1.5 rounded-full border border-border bg-elevated px-2.5 py-0.5 font-mono text-xs text-zinc-200"
                >
                  <span>{cidr}</span>
                  <button
                    type="button"
                    aria-label={`Remove ${cidr}`}
                    onClick={() => removeWebCidr(cidr)}
                    className="text-zinc-400 hover:text-rose-300"
                  >
                    <X className="h-3 w-3" aria-hidden="true" />
                  </button>
                </span>
              ))}
            </div>
          ) : (
            <div className="text-xs text-zinc-400">
              No CIDR added yet.
            </div>
          )}
        </div>

        <div className="grid gap-4 border-t border-border pt-4 sm:grid-cols-2">
          <div>
            <label
              htmlFor="acl-tv-mode"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              TV Display (/tv) Access
            </label>
            <select
              id="acl-tv-mode"
              value={tvMode}
              onChange={(e) => setTvMode(e.target.value as TvAclMode)}
              className="w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 focus:border-emerald-500 focus:outline-none"
            >
              <option value="follow_web">Follow Web UI Allowlist</option>
              <option value="custom">Custom TV CIDRs</option>
              <option value="open">Any IP (Use Kiosk Token / Login)</option>
            </select>
            {tvMode === "custom" && (
              <input
                type="text"
                aria-label="Custom TV CIDRs"
                value={tvCidrsText}
                onChange={(e) => setTvCidrsText(e.target.value)}
                placeholder="103.28.14.0/24, 10.20.0.0/16"
                className="mt-2 w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
              />
            )}
          </div>

          <div>
            <label
              htmlFor="acl-probe-mode"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              Remote Probes (/ws/probe) Access
            </label>
            <select
              id="acl-probe-mode"
              value={probeMode}
              onChange={(e) => setProbeMode(e.target.value as ProbeAclMode)}
              className="w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 focus:border-emerald-500 focus:outline-none"
            >
              <option value="any">Any IP (Bearer Token Auth)</option>
              <option value="custom">Custom Probe CIDRs</option>
            </select>
            {probeMode === "custom" && (
              <input
                type="text"
                aria-label="Custom Probe CIDRs"
                value={probeCidrsText}
                onChange={(e) => setProbeCidrsText(e.target.value)}
                placeholder="203.0.113.88/32, 198.51.100.0/28"
                className="mt-2 w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
              />
            )}
          </div>
        </div>

        <label className="inline-flex items-center gap-2.5 text-xs text-zinc-300 cursor-pointer">
          <input
            type="checkbox"
            checked={allowPublicShare}
            onChange={(e) => setAllowPublicShare(e.target.checked)}
            className="h-4 w-4 accent-emerald-500"
          />
          <span>
            Allow public access to isolated Share Graph Links (
            <span className="font-mono">/share/*</span>)
          </span>
        </label>
      </div>

      {/* Section 2: Restricted User Account */}
      <div className="rounded-lg border border-border bg-surface p-5 space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold text-zinc-100">
              Restricted User Account
            </h2>
            <p className="text-xs text-zinc-400">
              Scoped to <span className="font-mono">Targets</span>,{" "}
              <span className="font-mono">Alerts</span>, and{" "}
              <span className="font-mono">TV Display</span> (defaults to{" "}
              <span className="font-mono">/tv</span>).
            </p>
          </div>
          <label className="inline-flex items-center gap-2 text-xs font-medium text-zinc-200 cursor-pointer">
            <input
              type="checkbox"
              data-testid="acl-sub-user-checkbox"
              checked={subUserEnabled}
              onChange={(e) => setSubUserEnabled(e.target.checked)}
              className="h-4 w-4 accent-cyan-500"
            />
            <span>Enable User</span>
          </label>
        </div>

        <div className="grid gap-4 border-t border-border pt-4 sm:grid-cols-3">
          <div>
            <label
              htmlFor="acl-sub-username"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              Username
            </label>
            <input
              id="acl-sub-username"
              type="text"
              autoComplete="off"
              value={subUsername}
              onChange={(e) => setSubUsername(e.target.value)}
              placeholder="noc-viewer"
              className="w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
            />
          </div>

          <div>
            <label
              htmlFor="acl-sub-role"
              className="mb-1 block text-xs font-medium text-zinc-300"
            >
              Access Level
            </label>
            <select
              id="acl-sub-role"
              value={subRole}
              onChange={(e) => setSubRole(e.target.value as SubRole)}
              className="w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 focus:border-emerald-500 focus:outline-none"
            >
              <option value="readonly">Read-Only (View Only)</option>
              <option value="operator">
                Operator (Manage Targets &amp; Alerts)
              </option>
            </select>
          </div>

          <div>
            <label
              htmlFor="acl-sub-password"
              className="mb-1 flex items-center justify-between text-xs font-medium text-zinc-300"
            >
              <span>Password</span>
              {subPasswordSet && (
                <span className="font-mono text-[11px] text-emerald-300">
                  Stored
                </span>
              )}
            </label>
            <input
              id="acl-sub-password"
              type="password"
              autoComplete="new-password"
              value={subPassword}
              onChange={(e) => setSubPassword(e.target.value)}
              placeholder={
                subPasswordSet
                  ? "Leave blank to keep password"
                  : "Min 8 characters"
              }
              className="w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
            />
          </div>
        </div>

        <div className="flex justify-end border-t border-border pt-4">
          <button
            type="submit"
            disabled={saving}
            data-testid="acl-save-btn"
            className="inline-flex items-center gap-2 rounded-md bg-emerald-500 px-4 py-2 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-60 transition-colors"
          >
            <Save className="h-3.5 w-3.5" aria-hidden="true" />
            <span>
              {saving ? "Applying ACL..." : "Save & Apply ACL Live"}
            </span>
          </button>
        </div>
      </div>
    </form>
  );
}
