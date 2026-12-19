"use client";

import React, { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import {
  Bell,
  FolderKanban,
  Globe,
  Monitor,
  Settings,
  ShieldAlert,
  ShieldCheck,
} from "lucide-react";
import { NocShell } from "@/components/layout/NocShell";
import {
  SettingsGeneralTab,
} from "@/components/settings/SettingsGeneralTab";
import {
  SettingsNotificationsTab,
} from "@/components/settings/SettingsNotificationsTab";
import {
  SettingsAlertRulesTab,
  type AlertRulePrefill,
} from "@/components/settings/SettingsAlertRulesTab";
import {
  SettingsTargetGroupsTab,
} from "@/components/settings/SettingsTargetGroupsTab";
import {
  SettingsTvSecurityTab,
} from "@/components/settings/SettingsTvSecurityTab";
import {
  SettingsDomainTab,
} from "@/components/settings/SettingsDomainTab";
import {
  SettingsAclTab,
} from "@/components/settings/SettingsAclTab";
import {
  ApiError,
  apiRequest,
  type AlertChannel,
  type AlertRule,
  type DomainSettings,
  type MatrixCell,
  type MatrixSnapshot,
  type NotificationRoute,
  type Probe,
  type SecurityACLSettings,
  type SystemSettings,
  type Target,
  type TargetGroup,
  type TVPreset,
} from "@/lib/api";
import { saveEvidenceBrandName } from "@/lib/export-chart-png";

type SettingsTabKey =
  | "general"
  | "notifications"
  | "rules"
  | "groups"
  | "tv"
  | "domain"
  | "acl";

const VALID_TABS = new Set<SettingsTabKey>([
  "general",
  "notifications",
  "rules",
  "groups",
  "tv",
  "domain",
  "acl",
]);

function parseInitialTabAndPrefill(): {
  tab: SettingsTabKey;
  prefill: AlertRulePrefill | null;
} {
  if (typeof window === "undefined") {
    return { tab: "general", prefill: null };
  }
  const params = new URLSearchParams(window.location.search);
  const rawTab = (params.get("tab") ?? "").toLowerCase() as SettingsTabKey;
  const targetId = params.get("target_id");
  const metric = params.get("metric");
  const threshold = params.get("threshold");
  const prefill =
    targetId || metric || threshold ? { targetId, metric, threshold } : null;

  if (VALID_TABS.has(rawTab)) {
    return { tab: rawTab, prefill };
  }
  if (prefill) {
    return { tab: "rules", prefill };
  }
  return { tab: "general", prefill: null };
}

export default function SettingsPage() {
  const router = useRouter();
  const [activeTab, setActiveTab] = useState<SettingsTabKey>("general");
  const [rulePrefill, setRulePrefill] = useState<AlertRulePrefill | null>(null);

  const [settings, setSettings] = useState<SystemSettings | null>(null);
  const [domainSettings, setDomainSettings] = useState<DomainSettings | null>(
    null
  );
  const [aclSettings, setAclSettings] = useState<SecurityACLSettings | null>(
    null
  );
  const [channels, setChannels] = useState<AlertChannel[]>([]);
  const [routes, setRoutes] = useState<NotificationRoute[]>([]);
  const [rules, setRules] = useState<AlertRule[]>([]);
  const [groups, setGroups] = useState<TargetGroup[]>([]);
  const [targets, setTargets] = useState<Target[]>([]);
  const [probes, setProbes] = useState<Probe[]>([]);
  const [matrixCells, setMatrixCells] = useState<MatrixCell[]>([]);
  const [tvPresets, setTvPresets] = useState<TVPreset[]>([]);

  const [loading, setLoading] = useState(true);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);
  const [errMsg, setErrMsg] = useState<string | null>(null);

  useEffect(() => {
    const parsed = parseInitialTabAndPrefill();
    setActiveTab(parsed.tab);
    setRulePrefill(parsed.prefill);
  }, []);

  const selectTab = useCallback((tab: SettingsTabKey) => {
    setActiveTab(tab);
    setStatusMsg(null);
    setErrMsg(null);
    if (typeof window !== "undefined") {
      const url = tab === "general" ? "/settings" : `/settings?tab=${tab}`;
      window.history.replaceState(null, "", url);
    }
  }, []);

  const loadAll = useCallback(async () => {
    try {
      const s = await apiRequest<SystemSettings>("/api/settings");
      setSettings(s);
      saveEvidenceBrandName((s.brand_name ?? "").trim());

      const [chRes, rtRes, rRes, gRes, tRes, pRes, mRes, tvRes, domRes, aclRes] =
        await Promise.all([
          apiRequest<AlertChannel[]>("/api/alerts/channels").catch(
            () => [] as AlertChannel[]
          ),
          apiRequest<NotificationRoute[]>("/api/alerts/routes").catch(
            () => [] as NotificationRoute[]
          ),
          apiRequest<AlertRule[]>("/api/alerts/rules").catch(
            () => [] as AlertRule[]
          ),
          apiRequest<TargetGroup[]>("/api/groups").catch(
            () => [] as TargetGroup[]
          ),
          apiRequest<Target[]>("/api/targets").catch(() => [] as Target[]),
          apiRequest<Probe[]>("/api/probes").catch(() => [] as Probe[]),
          apiRequest<MatrixSnapshot>("/api/matrix").catch(
            () => null as MatrixSnapshot | null
          ),
          apiRequest<TVPreset[]>("/api/tv/presets").catch(
            () => [] as TVPreset[]
          ),
          apiRequest<DomainSettings>("/api/settings/domain").catch(
            () => null as DomainSettings | null
          ),
          apiRequest<SecurityACLSettings>("/api/settings/acl").catch(
            () => null as SecurityACLSettings | null
          ),
        ]);

      setChannels(Array.isArray(chRes) ? chRes : []);
      setRoutes(Array.isArray(rtRes) ? rtRes : []);
      setRules(Array.isArray(rRes) ? rRes : []);
      setGroups(Array.isArray(gRes) ? gRes : []);
      setTargets(Array.isArray(tRes) ? tRes : []);
      setProbes(Array.isArray(pRes) ? pRes : []);
      setMatrixCells(Array.isArray(mRes?.cells) ? mRes.cells : []);
      setTvPresets(Array.isArray(tvRes) ? tvRes : []);
      setDomainSettings(domRes);
      setAclSettings(aclRes);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        router.replace("/login");
      }
    } finally {
      setLoading(false);
    }
  }, [router]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const handleSettingsUpdated = useCallback((next: SystemSettings) => {
    setSettings(next);
    if (typeof next.brand_name === "string") {
      saveEvidenceBrandName(next.brand_name.trim());
    }
  }, []);

  const alertingPaused = settings?.alerting_enabled === false;

  const domainBadge =
    domainSettings?.ingress_mode === "embedded_tls"
      ? "TLS"
      : domainSettings?.ingress_mode === "external_proxy"
      ? "PROXY"
      : domainSettings?.ingress_mode === "tunnel"
      ? "TUNNEL"
      : "IP";

  const tabs: Array<{
    key: SettingsTabKey;
    label: string;
    icon: React.ComponentType<{ className?: string }>;
    badge?: string;
    badgeTone?: "default" | "warn";
  }> = [
    { key: "general", label: "General", icon: Settings },
    {
      key: "notifications",
      label: "Notifications",
      icon: Bell,
      badge: alertingPaused ? "OFF" : String(channels.length),
      badgeTone: alertingPaused ? "warn" : "default",
    },
    {
      key: "rules",
      label: "Alert Rules",
      icon: ShieldAlert,
      badge: String(rules.length),
    },
    {
      key: "groups",
      label: "Target Groups",
      icon: FolderKanban,
      badge: String(groups.length),
    },
    {
      key: "tv",
      label: "TV & Security",
      icon: Monitor,
      badge: String(tvPresets.length),
    },
    {
      key: "domain",
      label: "Domain & Proxy",
      icon: Globe,
      badge: domainBadge,
      badgeTone: domainSettings?.tv_public_warning ? "warn" : "default",
    },
    {
      key: "acl",
      label: "ACL",
      icon: ShieldCheck,
      badge: aclSettings?.ip_acl_enabled ? "ON" : "OFF",
    },
  ];

  return (
    <NocShell>
      <div className="space-y-5" data-testid="settings-wide-container">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="text-xl font-bold text-zinc-50">Settings</h1>
          {settings && (
            <div className="flex flex-wrap items-center gap-2 font-mono text-[11px]">
              <span
                className={`rounded-full border px-2.5 py-0.5 ${
                  alertingPaused
                    ? "border-amber-500/40 bg-amber-500/15 text-amber-200"
                    : "border-emerald-500/35 bg-emerald-500/10 text-emerald-300"
                }`}
              >
                Alerting: {alertingPaused ? "PAUSED" : "ON"}
              </span>
              {domainSettings?.domain && domainSettings.ingress_mode !== "direct" && (
                <span className="rounded-full border border-cyan-500/40 bg-cyan-500/10 px-2.5 py-0.5 text-cyan-300">
                  {domainSettings.domain}
                </span>
              )}
              <span className="rounded-full border border-border bg-surface px-2.5 py-0.5 text-zinc-300">
                TZ: {settings.effective_alert_timezone || "Asia/Jakarta"}
              </span>
            </div>
          )}
        </div>

        {/* 5-Tab Bar */}
        <div
          role="tablist"
          aria-label="Settings sections"
          className="flex flex-wrap gap-1.5 border-b border-border pb-3"
        >
          {tabs.map((t) => {
            const Icon = t.icon;
            const selected = activeTab === t.key;
            return (
              <button
                key={t.key}
                type="button"
                role="tab"
                id={`settings-tab-${t.key}`}
                aria-selected={selected}
                aria-controls={`settings-panel-${t.key}`}
                data-testid={`settings-tab-${t.key}`}
                onClick={() => selectTab(t.key)}
                className={`inline-flex items-center gap-2 rounded-md border px-3 py-1.5 text-xs font-medium transition-colors ${
                  selected
                    ? "border-emerald-500/60 bg-emerald-500/15 text-emerald-200"
                    : "border-border bg-surface text-zinc-300 hover:border-zinc-600 hover:text-zinc-100"
                }`}
              >
                <Icon className="h-3.5 w-3.5" aria-hidden="true" />
                <span>{t.label}</span>
                {t.badge !== undefined && (
                  <span
                    className={`rounded px-1.5 py-0 font-mono text-[10px] ${
                      t.badgeTone === "warn"
                        ? "bg-amber-500/20 text-amber-200"
                        : selected
                        ? "bg-emerald-500/20 text-emerald-200"
                        : "bg-canvas text-zinc-400"
                    }`}
                  >
                    {t.badge}
                  </span>
                )}
              </button>
            );
          })}
        </div>

        {statusMsg && (
          <div
            role="status"
            className="rounded border border-emerald-500/40 bg-emerald-500/10 px-4 py-2 text-xs text-emerald-300"
          >
            {statusMsg}
          </div>
        )}
        {errMsg && (
          <div
            role="alert"
            className="rounded border border-rose-500/40 bg-rose-500/10 px-4 py-2 text-xs text-rose-300"
          >
            {errMsg}
          </div>
        )}

        {loading && !settings ? (
          <div className="h-48 animate-pulse rounded-lg border border-border bg-surface" />
        ) : (
          <div
            role="tabpanel"
            id={`settings-panel-${activeTab}`}
            aria-labelledby={`settings-tab-${activeTab}`}
          >
            {activeTab === "general" && (
              <SettingsGeneralTab
                settings={settings}
                onSettingsUpdated={handleSettingsUpdated}
                onStatus={setStatusMsg}
                onError={setErrMsg}
              />
            )}
            {activeTab === "notifications" && (
              <SettingsNotificationsTab
                settings={settings}
                channels={channels}
                routes={routes}
                rules={rules}
                groups={groups}
                targets={targets}
                onSettingsUpdated={handleSettingsUpdated}
                onReloadAll={loadAll}
                onStatus={setStatusMsg}
                onError={setErrMsg}
              />
            )}
            {activeTab === "rules" && (
              <SettingsAlertRulesTab
                settings={settings}
                rules={rules}
                channels={channels}
                targets={targets}
                groups={groups}
                probes={probes}
                matrixCells={matrixCells}
                initialPrefill={rulePrefill}
                onReloadAll={loadAll}
                onStatus={setStatusMsg}
                onError={setErrMsg}
              />
            )}
            {activeTab === "groups" && (
              <SettingsTargetGroupsTab
                groups={groups}
                targets={targets}
                channels={channels}
                rules={rules}
                onReloadAll={loadAll}
                onStatus={setStatusMsg}
                onError={setErrMsg}
              />
            )}
            {activeTab === "tv" && (
              <SettingsTvSecurityTab
                settings={settings}
                presets={tvPresets}
                onSettingsUpdated={handleSettingsUpdated}
                onReloadAll={loadAll}
                onStatus={setStatusMsg}
                onError={setErrMsg}
              />
            )}
            {activeTab === "domain" && (
              <SettingsDomainTab
                domainSettings={domainSettings}
                onDomainUpdated={setDomainSettings}
                onSettingsUpdated={handleSettingsUpdated}
                onReloadAll={loadAll}
                onStatus={setStatusMsg}
                onError={setErrMsg}
              />
            )}
            {activeTab === "acl" && (
              <SettingsAclTab
                aclSettings={aclSettings}
                onAclUpdated={setAclSettings}
                onStatus={setStatusMsg}
                onError={setErrMsg}
              />
            )}
          </div>
        )}
      </div>
    </NocShell>
  );
}
