"use client";

import React, { useCallback, useEffect, useState } from "react";
import {
  AlertTriangle,
  Check,
  Copy,
  Download,
  Globe,
  RefreshCw,
  Save,
  Upload,
  X,
} from "lucide-react";
import {
  ApiError,
  apiRequest,
  type DomainPreflightResponse,
  type DomainSettings,
  type ProxySnippetResponse,
  type SystemSettings,
} from "@/lib/api";

type IngressMode = DomainSettings["ingress_mode"];
type TlsMode = DomainSettings["tls_mode"];
type ProxyEngine = "nginx" | "caddy" | "traefik";

function generateKioskToken(length = 32): string {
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

function generateIdempotencyKey(): string {
  if (typeof crypto !== "undefined" && crypto.randomUUID) {
    return crypto.randomUUID();
  }
  return `dom-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

export interface SettingsDomainTabProps {
  domainSettings: DomainSettings | null;
  onDomainUpdated: (next: DomainSettings) => void;
  onSettingsUpdated: (next: SystemSettings) => void;
  onReloadAll: () => Promise<void>;
  onStatus: (msg: string | null) => void;
  onError: (msg: string | null) => void;
}

export function SettingsDomainTab({
  domainSettings,
  onDomainUpdated,
  onSettingsUpdated,
  onReloadAll,
  onStatus,
  onError,
}: SettingsDomainTabProps) {
  const [mode, setMode] = useState<IngressMode>("direct");
  const [domain, setDomain] = useState("");
  const [aliases, setAliases] = useState<string[]>([]);
  const [aliasInput, setAliasInput] = useState("");
  const [tlsMode, setTlsMode] = useState<TlsMode>("acme_http");
  const [acmeEmail, setAcmeEmail] = useState("");
  const [acmeStaging, setAcmeStaging] = useState(false);
  const [cfToken, setCfToken] = useState("");
  const [customCertPem, setCustomCertPem] = useState("");
  const [customKeyPem, setCustomKeyPem] = useState("");
  const [forceHttps, setForceHttps] = useState(true);
  const [hstsEnabled, setHstsEnabled] = useState(false);
  const [blockDirectIp, setBlockDirectIp] = useState(true);
  const [syncPublicBaseUrl, setSyncPublicBaseUrl] = useState(true);
  const [trustedCidrsText, setTrustedCidrsText] = useState(
    "127.0.0.1/32, ::1/128, 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, fc00::/7"
  );

  const [saving, setSaving] = useState(false);
  const [runningPreflight, setRunningPreflight] = useState(false);
  const [preflight, setPreflight] = useState<DomainPreflightResponse | null>(
    null
  );
  const [resolvingTv, setResolvingTv] = useState(false);
  const [oneTimeKioskUrl, setOneTimeKioskUrl] = useState<string | null>(null);

  const [proxyEngine, setProxyEngine] = useState<ProxyEngine>("nginx");
  const [proxySnippet, setProxySnippet] = useState<string>("");
  const [loadingSnippet, setLoadingSnippet] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  useEffect(() => {
    if (!domainSettings) return;
    setMode(domainSettings.ingress_mode);
    setDomain(domainSettings.domain ?? "");
    setAliases(
      Array.isArray(domainSettings.alias_domains)
        ? domainSettings.alias_domains
        : []
    );
    setTlsMode(
      domainSettings.tls_mode === "off"
        ? "acme_http"
        : domainSettings.tls_mode
    );
    setAcmeEmail(domainSettings.acme_email ?? "");
    setAcmeStaging(Boolean(domainSettings.acme_staging));
    setCustomCertPem(domainSettings.custom_cert_pem ?? "");
    setCustomKeyPem("");
    setCfToken("");
    setForceHttps(Boolean(domainSettings.force_https));
    setHstsEnabled(Boolean(domainSettings.hsts_enabled));
    setBlockDirectIp(Boolean(domainSettings.block_direct_ip));
    setSyncPublicBaseUrl(Boolean(domainSettings.sync_public_base_url));
    if (
      Array.isArray(domainSettings.trusted_proxy_cidrs) &&
      domainSettings.trusted_proxy_cidrs.length > 0
    ) {
      setTrustedCidrsText(domainSettings.trusted_proxy_cidrs.join(", "));
    }
  }, [domainSettings]);

  const fetchSnippet = useCallback(
    async (engine: ProxyEngine, targetDomain: string) => {
      setLoadingSnippet(true);
      try {
        const params = new URLSearchParams({ engine });
        if (targetDomain.trim()) {
          params.set("domain", targetDomain.trim().toLowerCase());
        }
        const res = await apiRequest<ProxySnippetResponse>(
          `/api/settings/domain/proxy-snippet?${params.toString()}`
        );
        setProxySnippet(res.snippet);
      } catch {
        setProxySnippet("");
      } finally {
        setLoadingSnippet(false);
      }
    },
    []
  );

  useEffect(() => {
    if (mode === "external_proxy") {
      void fetchSnippet(proxyEngine, domain);
    }
  }, [mode, proxyEngine, domain, fetchSnippet]);

  function copyValue(key: string, text: string) {
    if (typeof navigator !== "undefined" && navigator.clipboard) {
      void navigator.clipboard.writeText(text);
    }
    setCopiedKey(key);
    setTimeout(() => setCopiedKey(null), 1800);
  }

  function handleAddAlias() {
    const clean = aliasInput.trim().toLowerCase();
    if (!clean) return;
    if (aliases.includes(clean) || clean === domain.trim().toLowerCase()) {
      setAliasInput("");
      return;
    }
    if (aliases.length >= 5) {
      onError("Maximum 5 alias domains allowed.");
      return;
    }
    setAliases((prev) => [...prev, clean]);
    setAliasInput("");
  }

  function handleRemoveAlias(idx: number) {
    setAliases((prev) => prev.filter((_, i) => i !== idx));
  }

  async function handlePemFileUpload(
    file: File | undefined,
    setter: (val: string) => void
  ) {
    if (!file) return;
    const text = await file.text();
    setter(text.trim());
  }

  async function handleRunPreflight() {
    onStatus(null);
    onError(null);
    setRunningPreflight(true);
    try {
      const res = await apiRequest<DomainPreflightResponse>(
        "/api/settings/domain/preflight",
        {
          method: "POST",
          body: JSON.stringify({
            ingress_mode: mode,
            domain: domain.trim().toLowerCase(),
            alias_domains: aliases,
            tls_mode: mode === "embedded_tls" ? tlsMode : "off",
            custom_cert_pem:
              mode === "embedded_tls" && tlsMode === "custom_pem"
                ? customCertPem
                : "",
            custom_key_pem:
              mode === "embedded_tls" && tlsMode === "custom_pem"
                ? customKeyPem
                : "",
          }),
        }
      );
      setPreflight(res);
    } catch (err) {
      onError(err instanceof ApiError ? err.detail : "DNS pre-flight failed");
    } finally {
      setRunningPreflight(false);
    }
  }

  async function handleResolveTvWarning(action: "kiosk" | "lock") {
    onStatus(null);
    onError(null);
    setResolvingTv(true);
    try {
      if (action === "kiosk") {
        const token = generateKioskToken();
        const updatedSys = await apiRequest<SystemSettings>("/api/settings", {
          method: "PUT",
          body: JSON.stringify({
            noc_tv_allow_unauth: true,
            noc_tv_kiosk_token: token,
          }),
        });
        onSettingsUpdated(updatedSys);
        const base =
          (domainSettings?.effective_public_base_url || "").replace(/\/+$/, "") ||
          (domain.trim() ? `https://${domain.trim()}` : "");
        setOneTimeKioskUrl(base ? `${base}/tv?key=${token}` : `/tv?key=${token}`);
        onStatus("NOC TV Kiosk Token generated and applied live.");
      } else {
        const updatedSys = await apiRequest<SystemSettings>("/api/settings", {
          method: "PUT",
          body: JSON.stringify({ noc_tv_allow_unauth: false }),
        });
        onSettingsUpdated(updatedSys);
        setOneTimeKioskUrl(null);
        onStatus("Locked /tv to Admin Login Only live.");
      }
      await onReloadAll();
    } catch (err) {
      onError(
        err instanceof ApiError ? err.detail : "Failed to update /tv security"
      );
    } finally {
      setResolvingTv(false);
    }
  }

  async function handleSave(e: React.FormEvent) {
    e.preventDefault();
    onStatus(null);
    onError(null);
    setSaving(true);
    try {
      const cidrs = trustedCidrsText
        .split(/[,\n]/)
        .map((c) => c.trim())
        .filter(Boolean);

      const payload: Record<string, unknown> = {
        ingress_mode: mode,
        domain: mode === "direct" ? "" : domain.trim().toLowerCase(),
        alias_domains: mode === "direct" ? [] : aliases,
        tls_mode: mode === "embedded_tls" ? tlsMode : "off",
        acme_email: acmeEmail.trim(),
        acme_staging: acmeStaging,
        force_https: forceHttps,
        hsts_enabled: mode === "embedded_tls" ? hstsEnabled : false,
        block_direct_ip: blockDirectIp,
        trusted_proxy_cidrs: cidrs,
        sync_public_base_url: syncPublicBaseUrl,
      };
      if (cfToken.trim()) {
        payload.cloudflare_api_token = cfToken.trim();
      }
      if (mode === "embedded_tls" && tlsMode === "custom_pem") {
        if (customCertPem.trim()) {
          payload.custom_cert_pem = customCertPem.trim();
        }
        if (customKeyPem.trim()) {
          payload.custom_key_pem = customKeyPem.trim();
        }
      }

      const updated = await apiRequest<DomainSettings>("/api/settings/domain", {
        method: "PUT",
        headers: {
          "Idempotency-Key": generateIdempotencyKey(),
        },
        body: JSON.stringify(payload),
      });
      onDomainUpdated(updated);
      setCfToken("");
      setCustomKeyPem("");
      await onReloadAll();
      onStatus(
        mode === "direct"
          ? "Direct IP / LAN mode applied live."
          : `Domain configuration for ${updated.domain} applied live.`
      );
    } catch (err) {
      onError(
        err instanceof ApiError
          ? err.detail
          : "Failed to apply domain settings"
      );
    } finally {
      setSaving(false);
    }
  }

  const showDomainFields = mode !== "direct";
  const isEmbedded = mode === "embedded_tls";
  const isExternal = mode === "external_proxy";
  const localPort = domainSettings?.local_gateway_port ?? 18080;
  const publicPortsEnabled = Boolean(domainSettings?.public_ports_enabled);
  const edgeReachable = Boolean(domainSettings?.edge_reachable);
  const effectiveUrl =
    domainSettings?.effective_public_base_url ||
    (showDomainFields && domain.trim()
      ? `https://${domain.trim()}`
      : typeof window !== "undefined"
      ? window.location.origin
      : `http://127.0.0.1:${domainSettings?.app_port ?? 8080}`);

  const certStatus = domainSettings?.cert_status ?? "none";
  const certInfo = domainSettings?.cert_info;
  const certBadge = (() => {
    switch (certStatus) {
      case "active":
        return {
          label: certInfo
            ? `TLS ACTIVE · ${certInfo.days_until_expiry}d left`
            : "TLS ACTIVE",
          cls: "border-emerald-500/40 bg-emerald-500/10 text-emerald-300",
        };
      case "expiring":
        return {
          label: certInfo
            ? `EXPIRING · ${certInfo.days_until_expiry}d left`
            : "EXPIRING SOON",
          cls: "border-amber-500/40 bg-amber-500/15 text-amber-200",
        };
      case "expired":
        return {
          label: "EXPIRED",
          cls: "border-rose-500/50 bg-rose-500/15 text-rose-300",
        };
      case "external":
        return {
          label: "EXTERNAL TLS",
          cls: "border-cyan-500/40 bg-cyan-500/10 text-cyan-300",
        };
      case "awaiting_ports":
        return {
          label: "AWAITING PORTS 80/443",
          cls: "border-amber-500/40 bg-amber-500/15 text-amber-200",
        };
      case "provisioning":
        return {
          label: "PROVISIONING",
          cls: "border-cyan-500/40 bg-cyan-500/10 text-cyan-300",
        };
      default:
        return {
          label: "INACTIVE",
          cls: "border-border bg-elevated text-zinc-400",
        };
    }
  })();

  const certIssuerDisplay =
    certInfo?.issuer ||
    (certStatus === "external"
      ? "Managed by External Proxy"
      : certStatus === "awaiting_ports"
      ? "Pending Host Ports 80/443"
      : certStatus === "provisioning"
      ? "Awaiting TLS Handshake / ACME"
      : "No Active Certificate");

  const certExpiryDisplay = certInfo?.not_after
    ? new Date(certInfo.not_after).toISOString().slice(0, 10)
    : "—";

  const activatePortsCmd =
    "docker compose -f docker-compose.yml -f docker-compose.domain.yml up -d";

  return (
    <div className="space-y-5">
      {/* Compact 2-Card Operational Status Strip */}
      <div className="grid gap-3 sm:grid-cols-2">
        <div className="rounded-lg border border-border bg-surface p-4 space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-zinc-400">Gateway</span>
            <span
              className={`rounded border px-2 py-0.5 font-mono text-xs ${
                edgeReachable
                  ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                  : "border-amber-500/40 bg-amber-500/15 text-amber-200"
              }`}
            >
              {edgeReachable ? "CADDY 2 LIVE" : "EDGE OFFLINE"}
            </span>
          </div>
          <div className="truncate font-mono text-sm font-semibold text-zinc-100">
            {effectiveUrl}
          </div>
          <div className="text-xs text-zinc-400">
            Recovery loopback:{" "}
            <span className="font-mono text-zinc-300">
              127.0.0.1:{localPort}
            </span>
          </div>
        </div>

        <div className="rounded-lg border border-border bg-surface p-4 space-y-1.5">
          <div className="flex items-center justify-between gap-2">
            <span className="text-xs font-medium text-zinc-400">
              TLS Certificate
            </span>
            <span
              className={`rounded border px-2 py-0.5 font-mono text-xs ${certBadge.cls}`}
            >
              {certBadge.label}
            </span>
          </div>
          <div className="truncate text-sm font-semibold text-zinc-100">
            {certIssuerDisplay}
          </div>
          <div className="text-xs text-zinc-400">
            Expires:{" "}
            <span className="font-mono text-zinc-300">{certExpiryDisplay}</span>
          </div>
        </div>
      </div>

      {/* Conditional Smart /tv Public Security Warning */}
      {domainSettings?.tv_public_warning && (
        <div
          data-testid="domain-tv-warning-banner"
          className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-amber-500/45 bg-amber-500/10 px-4 py-3"
        >
          <div className="flex items-start gap-2.5">
            <AlertTriangle
              className="mt-0.5 h-4 w-4 shrink-0 text-amber-300"
              aria-hidden="true"
            />
            <div className="space-y-0.5">
              <div className="text-xs font-semibold text-amber-200">
                /tv Wallboard Accessible Without Kiosk Token
              </div>
              <p className="text-xs text-amber-100/80">
                <span className="font-mono">
                  https://{domainSettings.domain}/tv
                </span>{" "}
                is publicly open.
              </p>
            </div>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              disabled={resolvingTv}
              onClick={() => void handleResolveTvWarning("kiosk")}
              className="rounded-md bg-amber-400 px-3 py-1.5 text-xs font-semibold text-zinc-950 hover:bg-amber-300 disabled:opacity-50"
            >
              Generate Kiosk Token
            </button>
            <button
              type="button"
              disabled={resolvingTv}
              onClick={() => void handleResolveTvWarning("lock")}
              className="rounded-md border border-amber-400/50 bg-canvas/70 px-3 py-1.5 text-xs font-medium text-amber-200 hover:bg-elevated disabled:opacity-50"
            >
              Lock /tv (Admin Only)
            </button>
          </div>
        </div>
      )}

      {oneTimeKioskUrl && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-emerald-500/40 bg-emerald-500/10 px-4 py-2.5 text-xs">
          <div className="min-w-0 truncate font-mono text-emerald-200">
            One-time TV link: {oneTimeKioskUrl}
          </div>
          <button
            type="button"
            onClick={() => copyValue("kiosk", oneTimeKioskUrl)}
            className="inline-flex shrink-0 items-center gap-1 rounded border border-emerald-400/40 bg-canvas/70 px-2.5 py-1 text-xs text-emerald-200"
          >
            {copiedKey === "kiosk" ? (
              <Check className="h-3.5 w-3.5" aria-hidden="true" />
            ) : (
              <Copy className="h-3.5 w-3.5" aria-hidden="true" />
            )}
            <span>{copiedKey === "kiosk" ? "Copied" : "Copy Link"}</span>
          </button>
        </div>
      )}

      {/* Conditional Ports 80/443 Activation Notice */}
      {isEmbedded && !publicPortsEnabled && (
        <div
          data-testid="domain-ports-banner"
          className="rounded-lg border border-cyan-500/40 bg-cyan-500/10 p-4 space-y-2"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs font-semibold text-cyan-200">
              Host Ports 80 &amp; 443 Not Published
            </span>
            <button
              type="button"
              onClick={() => copyValue("compose", activatePortsCmd)}
              className="inline-flex items-center gap-1 rounded border border-cyan-400/40 bg-canvas/70 px-2.5 py-1 text-xs text-cyan-200"
            >
              {copiedKey === "compose" ? (
                <Check className="h-3.5 w-3.5" aria-hidden="true" />
              ) : (
                <Copy className="h-3.5 w-3.5" aria-hidden="true" />
              )}
              <span>{copiedKey === "compose" ? "Copied" : "Copy Command"}</span>
            </button>
          </div>
          <pre className="overflow-x-auto rounded border border-cyan-500/30 bg-canvas px-3 py-2 font-mono text-xs text-cyan-300">
            {activatePortsCmd}
          </pre>
        </div>
      )}

      {/* Main Domain & Ingress Form */}
      <form
        onSubmit={handleSave}
        className="rounded-lg border border-border bg-surface p-5 space-y-5"
      >
        <div className="flex items-center gap-2">
          <Globe className="h-4 w-4 text-emerald-400" aria-hidden="true" />
          <h2 className="text-sm font-semibold text-zinc-100">Ingress Mode</h2>
        </div>

        <div className="grid gap-2.5 sm:grid-cols-4">
          {(
            [
              {
                id: "embedded_tls",
                title: "Embedded TLS",
                sub: "Auto-HTTPS on 80/443",
              },
              {
                id: "external_proxy",
                title: "External Proxy",
                sub: "Nginx / NPM / Traefik",
              },
              {
                id: "tunnel",
                title: "Cloudflare Tunnel",
                sub: "Zero Trust outbound",
              },
              {
                id: "direct",
                title: "Direct IP / LAN",
                sub: "HTTP :8080 only",
              },
            ] as const
          ).map((m) => (
            <button
              key={m.id}
              type="button"
              data-testid={`ingress-mode-${m.id}`}
              onClick={() => setMode(m.id)}
              className={`rounded-lg border p-3 text-left transition-colors ${
                mode === m.id
                  ? "border-emerald-500/60 bg-emerald-500/15"
                  : "border-border bg-canvas hover:border-zinc-600"
              }`}
            >
              <div
                className={`text-xs font-semibold ${
                  mode === m.id ? "text-emerald-200" : "text-zinc-100"
                }`}
              >
                {m.title}
              </div>
              <div className="mt-0.5 text-xs text-zinc-400">{m.sub}</div>
            </button>
          ))}
        </div>

        {showDomainFields && (
          <div className="space-y-4 border-t border-border/70 pt-4">
            <div className="grid gap-4 sm:grid-cols-12">
              <div className="sm:col-span-7">
                <label
                  htmlFor="canonical-domain"
                  className="mb-1 block text-xs font-medium text-zinc-300"
                >
                  Canonical Domain
                </label>
                <div className="flex gap-2">
                  <input
                    id="canonical-domain"
                    type="text"
                    value={domain}
                    onChange={(e) => setDomain(e.target.value)}
                    placeholder="smoker.example.com"
                    className="min-w-0 flex-1 rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
                  />
                  <button
                    type="button"
                    disabled={runningPreflight || !domain.trim()}
                    onClick={() => void handleRunPreflight()}
                    className="inline-flex shrink-0 items-center gap-1.5 rounded-md border border-cyan-500/50 bg-cyan-500/15 px-3 py-2 text-xs font-semibold text-cyan-200 hover:bg-cyan-500/25 disabled:opacity-50"
                  >
                    <RefreshCw
                      className={`h-3.5 w-3.5 ${
                        runningPreflight ? "animate-spin" : ""
                      }`}
                      aria-hidden="true"
                    />
                    <span>DNS Pre-Flight</span>
                  </button>
                </div>
              </div>

              <div className="sm:col-span-5">
                <label
                  htmlFor="alias-domain-input"
                  className="mb-1 block text-xs font-medium text-zinc-300"
                >
                  Alias Domains (308 Redirect)
                </label>
                <div className="flex gap-2">
                  <input
                    id="alias-domain-input"
                    type="text"
                    value={aliasInput}
                    onChange={(e) => setAliasInput(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        handleAddAlias();
                      }
                    }}
                    placeholder="www.smoker.example.com"
                    className="min-w-0 flex-1 rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
                  />
                  <button
                    type="button"
                    onClick={handleAddAlias}
                    className="shrink-0 rounded-md border border-border bg-elevated px-3 py-2 text-xs font-medium text-zinc-200 hover:border-zinc-500"
                  >
                    Add
                  </button>
                </div>
              </div>
            </div>

            {aliases.length > 0 && (
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-xs text-zinc-400">
                  Redirects → https://{domain.trim() || "..."}:
                </span>
                {aliases.map((a, idx) => (
                  <span
                    key={a}
                    className="inline-flex items-center gap-1.5 rounded-full border border-border bg-elevated px-2.5 py-0.5 font-mono text-xs text-zinc-200"
                  >
                    {a}
                    <button
                      type="button"
                      onClick={() => handleRemoveAlias(idx)}
                      aria-label={`Remove alias ${a}`}
                      className="text-zinc-400 hover:text-rose-300"
                    >
                      <X className="h-3 w-3" aria-hidden="true" />
                    </button>
                  </span>
                ))}
              </div>
            )}

            {preflight && (
              <div
                data-testid="domain-preflight-result"
                className={`rounded-lg border p-3.5 space-y-2 text-xs ${
                  preflight.ok
                    ? "border-emerald-500/35 bg-canvas"
                    : "border-rose-500/45 bg-rose-500/10"
                }`}
              >
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span
                    className={`font-semibold ${
                      preflight.ok ? "text-emerald-300" : "text-rose-300"
                    }`}
                  >
                    {preflight.ok ? "Pre-Flight OK" : "Pre-Flight Failed"}
                  </span>
                  <span className="font-mono text-zinc-400">
                    A: {preflight.dns_a.join(", ") || "none"} · AAAA:{" "}
                    {preflight.dns_aaaa.join(", ") || "none"}
                  </span>
                </div>
                {preflight.errors.map((e) => (
                  <div key={e} className="text-rose-300">
                    {e}
                  </div>
                ))}
                {preflight.warnings.map((w) => (
                  <div key={w} className="text-amber-200">
                    {w}
                  </div>
                ))}
              </div>
            )}

            {/* Access Toggles */}
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="flex items-start gap-3 rounded-lg border border-border bg-canvas p-3 cursor-pointer">
                <input
                  type="checkbox"
                  checked={blockDirectIp}
                  onChange={(e) => setBlockDirectIp(e.target.checked)}
                  className="mt-0.5 h-4 w-4 accent-emerald-500"
                />
                <div className="text-xs">
                  <div className="font-semibold text-zinc-100">
                    Block Direct IP Access
                  </div>
                  <div className="text-zinc-400">
                    Only allow domain requests (local probe uses{" "}
                    <span className="font-mono">127.0.0.1:{localPort}</span>).
                  </div>
                </div>
              </label>

              <label className="flex items-start gap-3 rounded-lg border border-border bg-canvas p-3 cursor-pointer">
                <input
                  type="checkbox"
                  checked={syncPublicBaseUrl}
                  onChange={(e) => setSyncPublicBaseUrl(e.target.checked)}
                  className="mt-0.5 h-4 w-4 accent-emerald-500"
                />
                <div className="text-xs">
                  <div className="font-semibold text-zinc-100">
                    Auto-Sync Public URLs
                  </div>
                  <div className="text-zinc-400">
                    Use{" "}
                    <span className="font-mono">
                      https://{domain.trim() || "domain"}
                    </span>{" "}
                    for alerts, <span className="font-mono">/share</span>, and{" "}
                    <span className="font-mono">/probes</span>.
                  </div>
                </div>
              </label>
            </div>
          </div>
        )}

        {isEmbedded && (
          <div className="space-y-4 border-t border-border/70 pt-4">
            <h3 className="text-sm font-semibold text-zinc-100">
              TLS Certificate
            </h3>

            <div className="grid gap-2 sm:grid-cols-4">
              {(
                [
                  {
                    id: "acme_http",
                    label: "Auto Let's Encrypt",
                    desc: "HTTP-01 / ALPN",
                  },
                  {
                    id: "acme_dns_cloudflare",
                    label: "Cloudflare DNS-01",
                    desc: "Behind NAT / LAN",
                  },
                  {
                    id: "custom_pem",
                    label: "Custom PEM",
                    desc: "Upload cert & key",
                  },
                  {
                    id: "internal_ca",
                    label: "Internal CA",
                    desc: "Self-signed LAN",
                  },
                ] as const
              ).map((t) => (
                <button
                  key={t.id}
                  type="button"
                  data-testid={`tls-mode-${t.id}`}
                  onClick={() => setTlsMode(t.id)}
                  className={`rounded-md border px-3 py-2 text-left text-xs ${
                    tlsMode === t.id
                      ? "border-cyan-500/60 bg-cyan-500/15 text-cyan-200"
                      : "border-border bg-canvas text-zinc-300 hover:border-zinc-600"
                  }`}
                >
                  <div className="font-semibold">{t.label}</div>
                  <div className="text-zinc-400">{t.desc}</div>
                </button>
              ))}
            </div>

            {(tlsMode === "acme_http" || tlsMode === "acme_dns_cloudflare") && (
              <div className="grid gap-4 sm:grid-cols-2">
                <div>
                  <label
                    htmlFor="acme-email"
                    className="mb-1 block text-xs font-medium text-zinc-300"
                  >
                    ACME Email
                  </label>
                  <input
                    id="acme-email"
                    type="email"
                    value={acmeEmail}
                    onChange={(e) => setAcmeEmail(e.target.value)}
                    placeholder="noc@example.com"
                    className="w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
                  />
                </div>

                {tlsMode === "acme_dns_cloudflare" ? (
                  <div>
                    <label
                      htmlFor="cf-api-token"
                      className="mb-1 flex items-center justify-between text-xs font-medium text-zinc-300"
                    >
                      <span>Cloudflare API Token</span>
                      {domainSettings?.cloudflare_token_set && (
                        <span className="font-mono text-emerald-300">
                          Stored · {domainSettings.cloudflare_token_hint}
                        </span>
                      )}
                    </label>
                    <input
                      id="cf-api-token"
                      type="password"
                      value={cfToken}
                      onChange={(e) => setCfToken(e.target.value)}
                      placeholder={
                        domainSettings?.cloudflare_token_set
                          ? "Leave blank to keep stored token"
                          : "Zone:DNS:Edit API token"
                      }
                      className="w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-100 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
                    />
                  </div>
                ) : (
                  <div className="flex items-end">
                    <label className="flex w-full cursor-pointer items-center gap-2.5 rounded border border-border bg-canvas px-3 py-2 text-xs text-zinc-300">
                      <input
                        type="checkbox"
                        checked={acmeStaging}
                        onChange={(e) => setAcmeStaging(e.target.checked)}
                        className="h-4 w-4 accent-cyan-500"
                      />
                      <span>Use Let&apos;s Encrypt Staging CA</span>
                    </label>
                  </div>
                )}
              </div>
            )}

            {tlsMode === "acme_dns_cloudflare" && (
              <label className="inline-flex cursor-pointer items-center gap-2 text-xs text-zinc-300">
                <input
                  type="checkbox"
                  checked={acmeStaging}
                  onChange={(e) => setAcmeStaging(e.target.checked)}
                  className="h-4 w-4 accent-cyan-500"
                />
                <span>Use Let&apos;s Encrypt Staging CA</span>
              </label>
            )}

            {tlsMode === "custom_pem" && (
              <div className="grid gap-4 sm:grid-cols-2">
                <div>
                  <div className="mb-1 flex items-center justify-between">
                    <label
                      htmlFor="custom-cert-pem"
                      className="text-xs font-medium text-zinc-300"
                    >
                      Fullchain Certificate (PEM)
                    </label>
                    <label className="inline-flex cursor-pointer items-center gap-1 rounded border border-border bg-elevated px-2 py-0.5 text-xs text-zinc-300 hover:border-zinc-500">
                      <Upload className="h-3 w-3" aria-hidden="true" />
                      <span>Upload</span>
                      <input
                        type="file"
                        accept=".pem,.crt,.cer"
                        className="hidden"
                        onChange={(e) =>
                          void handlePemFileUpload(
                            e.target.files?.[0],
                            setCustomCertPem
                          )
                        }
                      />
                    </label>
                  </div>
                  <textarea
                    id="custom-cert-pem"
                    rows={4}
                    value={customCertPem}
                    onChange={(e) => setCustomCertPem(e.target.value)}
                    placeholder="-----BEGIN CERTIFICATE-----"
                    className="w-full rounded border border-border bg-canvas p-2.5 font-mono text-xs text-zinc-200 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
                  />
                </div>

                <div>
                  <div className="mb-1 flex items-center justify-between">
                    <label
                      htmlFor="custom-key-pem"
                      className="text-xs font-medium text-zinc-300"
                    >
                      Private Key (PEM)
                    </label>
                    <div className="flex items-center gap-2">
                      {domainSettings?.custom_key_set && (
                        <span className="font-mono text-xs text-emerald-300">
                          Stored
                        </span>
                      )}
                      <label className="inline-flex cursor-pointer items-center gap-1 rounded border border-border bg-elevated px-2 py-0.5 text-xs text-zinc-300 hover:border-zinc-500">
                        <Upload className="h-3 w-3" aria-hidden="true" />
                        <span>Upload</span>
                        <input
                          type="file"
                          accept=".pem,.key"
                          className="hidden"
                          onChange={(e) =>
                            void handlePemFileUpload(
                              e.target.files?.[0],
                              setCustomKeyPem
                            )
                          }
                        />
                      </label>
                    </div>
                  </div>
                  <textarea
                    id="custom-key-pem"
                    rows={4}
                    value={customKeyPem}
                    onChange={(e) => setCustomKeyPem(e.target.value)}
                    placeholder={
                      domainSettings?.custom_key_set
                        ? "Leave blank to keep stored private key"
                        : "-----BEGIN PRIVATE KEY-----"
                    }
                    className="w-full rounded border border-border bg-canvas p-2.5 font-mono text-xs text-zinc-200 placeholder-zinc-500 focus:border-emerald-500 focus:outline-none"
                  />
                </div>
              </div>
            )}

            {tlsMode === "internal_ca" && (
              <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-canvas p-3.5 text-xs">
                <div>
                  <div className="font-semibold text-zinc-100">
                    Internal Root CA
                  </div>
                  <p className="text-zinc-400">
                    Install on NOC workstations or TV kiosks to trust{" "}
                    <span className="font-mono">
                      https://{domain.trim() || "domain"}
                    </span>
                    .
                  </p>
                </div>
                <a
                  href="/api/settings/domain/internal-ca.crt"
                  download="smoker-internal-ca.crt"
                  className="inline-flex items-center gap-1.5 rounded-md border border-cyan-500/50 bg-cyan-500/15 px-3 py-1.5 font-semibold text-cyan-200 hover:bg-cyan-500/25"
                >
                  <Download className="h-3.5 w-3.5" aria-hidden="true" />
                  <span>Download Root CA (.crt)</span>
                </a>
              </div>
            )}

            <div className="flex flex-wrap items-center gap-5 pt-1 text-xs text-zinc-300">
              <label className="inline-flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={forceHttps}
                  onChange={(e) => setForceHttps(e.target.checked)}
                  className="h-4 w-4 accent-emerald-500"
                />
                <span>Force HTTPS (308)</span>
              </label>
              <label className="inline-flex cursor-pointer items-center gap-2">
                <input
                  type="checkbox"
                  checked={hstsEnabled}
                  onChange={(e) => setHstsEnabled(e.target.checked)}
                  className="h-4 w-4 accent-emerald-500"
                />
                <span>Enable HSTS</span>
              </label>
            </div>
          </div>
        )}

        {isExternal && (
          <div className="space-y-4 border-t border-border/70 pt-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-sm font-semibold text-zinc-100">
                Reverse Proxy Config
              </h3>
              <div className="flex items-center gap-1.5">
                {(["nginx", "caddy", "traefik"] as const).map((eng) => (
                  <button
                    key={eng}
                    type="button"
                    onClick={() => setProxyEngine(eng)}
                    className={`rounded border px-2.5 py-1 text-xs font-medium uppercase ${
                      proxyEngine === eng
                        ? "border-emerald-500/60 bg-emerald-500/15 text-emerald-200"
                        : "border-border bg-canvas text-zinc-400 hover:text-zinc-200"
                    }`}
                  >
                    {eng}
                  </button>
                ))}
                <button
                  type="button"
                  disabled={!proxySnippet}
                  onClick={() => copyValue("proxy", proxySnippet)}
                  className="inline-flex items-center gap-1 rounded border border-border bg-elevated px-2.5 py-1 text-xs text-zinc-200 hover:border-zinc-500 disabled:opacity-50"
                >
                  {copiedKey === "proxy" ? (
                    <Check className="h-3.5 w-3.5" aria-hidden="true" />
                  ) : (
                    <Copy className="h-3.5 w-3.5" aria-hidden="true" />
                  )}
                  <span>{copiedKey === "proxy" ? "Copied" : "Copy"}</span>
                </button>
              </div>
            </div>

            <pre className="max-h-72 overflow-auto rounded-lg border border-border bg-canvas p-3.5 font-mono text-xs leading-relaxed text-zinc-200">
              {loadingSnippet
                ? "Loading snippet..."
                : proxySnippet || "Enter a valid domain to generate config."}
            </pre>

            <div>
              <label
                htmlFor="trusted-proxy-cidrs"
                className="mb-1 block text-xs font-medium text-zinc-300"
              >
                Trusted Proxy CIDRs
              </label>
              <input
                id="trusted-proxy-cidrs"
                type="text"
                value={trustedCidrsText}
                onChange={(e) => setTrustedCidrsText(e.target.value)}
                className="w-full rounded border border-border bg-canvas px-3 py-2 font-mono text-xs text-zinc-200 focus:border-emerald-500 focus:outline-none"
              />
            </div>
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border/70 pt-4">
          <div className="text-xs text-zinc-400">
            Status:{" "}
            <span
              className={`font-mono ${
                domainSettings?.last_apply_status === "failed"
                  ? "text-rose-300"
                  : domainSettings?.last_apply_status === "applied"
                  ? "text-emerald-300"
                  : "text-zinc-300"
              }`}
            >
              {domainSettings?.last_apply_status ?? "idle"}
            </span>
            {domainSettings?.last_apply_error && (
              <span className="ml-2 text-rose-300">
                ({domainSettings.last_apply_error})
              </span>
            )}
          </div>
          <button
            type="submit"
            disabled={saving}
            className="inline-flex items-center gap-1.5 rounded-md bg-emerald-500 px-4 py-2 text-xs font-semibold text-zinc-950 hover:bg-emerald-400 disabled:opacity-50"
          >
            <Save className="h-3.5 w-3.5" aria-hidden="true" />
            <span>{saving ? "Applying..." : "Save & Apply Live"}</span>
          </button>
        </div>
      </form>
    </div>
  );
}
