import React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { SettingsDomainTab } from "./SettingsDomainTab";
import type { DomainSettings } from "@/lib/api";

function makeDomainSettings(
  overrides: Partial<DomainSettings> = {}
): DomainSettings {
  return {
    ingress_mode: "embedded_tls",
    domain: "smoker.isp-noc.co.id",
    alias_domains: ["noc.isp-noc.co.id"],
    tls_mode: "acme_http",
    acme_email: "noc@isp-noc.co.id",
    acme_staging: false,
    cloudflare_token_set: false,
    cloudflare_token_hint: "",
    custom_cert_set: false,
    custom_key_set: false,
    custom_cert_pem: "",
    force_https: true,
    hsts_enabled: false,
    block_direct_ip: true,
    trusted_proxy_cidrs: ["127.0.0.1/32", "::1/128", "172.16.0.0/12"],
    sync_public_base_url: true,
    last_apply_status: "applied",
    last_apply_error: "",
    last_applied_at: "2026-12-07T06:00:00Z",
    updated_at: "2026-12-07T06:00:00Z",
    edge_managed: true,
    edge_reachable: true,
    public_ports_enabled: true,
    app_port: 8080,
    local_gateway_port: 18080,
    cert_status: "active",
    cert_info: {
      subject: "smoker.isp-noc.co.id",
      issuer: "Let's Encrypt E6",
      dns_names: ["smoker.isp-noc.co.id", "noc.isp-noc.co.id"],
      not_before: "2026-12-01T00:00:00Z",
      not_after: "2027-03-01T00:00:00Z",
      days_until_expiry: 84,
      expired: false,
      expiring_soon: false,
    },
    tv_public_warning: true,
    effective_public_base_url: "https://smoker.isp-noc.co.id",
    effective_probe_ws_url: "wss://smoker.isp-noc.co.id/ws/probe",
    ...overrides,
  };
}

describe("SettingsDomainTab", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("renders compact 2-card status strip without redundant Access Policy card and resolves /tv warning", async () => {
    const user = userEvent.setup();
    const onDomainUpdated = vi.fn();
    const onSettingsUpdated = vi.fn();
    const onReloadAll = vi.fn().mockResolvedValue(undefined);
    const onStatus = vi.fn();
    const onError = vi.fn();

    const fetchMock = vi
      .spyOn(globalThis, "fetch")
      .mockImplementation(async (input, init) => {
        const url = typeof input === "string" ? input : input.toString();
        if (url === "/api/settings" && init?.method === "PUT") {
          return new Response(
            JSON.stringify({
              raw_retention_days: 14,
              agg_retention_days: 730,
              default_quorum_min: 2,
              noc_tv_allow_unauth: false,
              updated_at: "2026-12-07T07:00:00Z",
            }),
            { status: 200, headers: { "Content-Type": "application/json" } }
          );
        }
        return new Response("not found", { status: 404 });
      });

    render(
      <SettingsDomainTab
        domainSettings={makeDomainSettings()}
        onDomainUpdated={onDomainUpdated}
        onSettingsUpdated={onSettingsUpdated}
        onReloadAll={onReloadAll}
        onStatus={onStatus}
        onError={onError}
      />
    );

    expect(screen.getByText("CADDY 2 LIVE")).toBeInTheDocument();
    expect(screen.getByText("TLS ACTIVE · 84d left")).toBeInTheDocument();
    expect(screen.queryByText("Access Policy")).not.toBeInTheDocument();
    expect(screen.getByTestId("domain-tv-warning-banner")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Lock /tv (Admin Only)" }));

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        "/api/settings",
        expect.objectContaining({ method: "PUT" })
      );
      expect(onReloadAll).toHaveBeenCalled();
      expect(onStatus).toHaveBeenCalledWith("Locked /tv to Admin Login Only live.");
    });
  });

  it("runs DNS preflight and submits domain update with Idempotency-Key", async () => {
    const user = userEvent.setup();
    const onDomainUpdated = vi.fn();
    const onReloadAll = vi.fn().mockResolvedValue(undefined);
    const onStatus = vi.fn();
    const onError = vi.fn();

    let capturedIdemKey: string | null = null;
    let capturedBody: Record<string, unknown> | null = null;

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/settings/domain/preflight" && init?.method === "POST") {
        return new Response(
          JSON.stringify({
            ok: true,
            domain: "smoker.isp-noc.co.id",
            dns_a: ["203.0.113.42"],
            dns_aaaa: [],
            dns_resolved: true,
            private_ip_detected: false,
            edge_reachable: true,
            public_ports_enabled: true,
            warnings: [],
            errors: [],
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      if (url === "/api/settings/domain" && init?.method === "PUT") {
        const headers = (init.headers ?? {}) as Record<string, string>;
        capturedIdemKey = headers["Idempotency-Key"] ?? null;
        capturedBody = JSON.parse(String(init.body ?? "{}")) as Record<
          string,
          unknown
        >;
        return new Response(
          JSON.stringify(
            makeDomainSettings({
              tls_mode: "acme_dns_cloudflare",
              cloudflare_token_set: true,
              cloudflare_token_hint: "cf_t...1234",
            })
          ),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      return new Response("unexpected", { status: 500 });
    });

    render(
      <SettingsDomainTab
        domainSettings={makeDomainSettings({ tv_public_warning: false })}
        onDomainUpdated={onDomainUpdated}
        onSettingsUpdated={vi.fn()}
        onReloadAll={onReloadAll}
        onStatus={onStatus}
        onError={onError}
      />
    );

    await user.click(screen.getByRole("button", { name: "DNS Pre-Flight" }));
    expect(await screen.findByTestId("domain-preflight-result")).toHaveTextContent(
      "Pre-Flight OK"
    );
    expect(screen.getByTestId("domain-preflight-result")).toHaveTextContent(
      "203.0.113.42"
    );

    await user.click(screen.getByTestId("tls-mode-acme_dns_cloudflare"));
    await user.type(
      screen.getByLabelText("Cloudflare API Token"),
      "cf_test_token_1234567890"
    );

    await user.click(screen.getByRole("button", { name: "Save & Apply Live" }));

    await waitFor(() => {
      expect(onDomainUpdated).toHaveBeenCalled();
      expect(capturedIdemKey).toBeTruthy();
      expect(capturedBody?.tls_mode).toBe("acme_dns_cloudflare");
      expect(capturedBody?.cloudflare_api_token).toBe("cf_test_token_1234567890");
    });
  });

  it("shows host ports 80/443 command when public_ports_enabled is false and loads external proxy snippet", async () => {
    const user = userEvent.setup();

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.startsWith("/api/settings/domain/proxy-snippet")) {
        return new Response(
          JSON.stringify({
            engine: "nginx",
            domain: "smoker.isp-noc.co.id",
            snippet: "server_name smoker.isp-noc.co.id;",
          }),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      return new Response("not found", { status: 404 });
    });

    render(
      <SettingsDomainTab
        domainSettings={makeDomainSettings({
          public_ports_enabled: false,
          tv_public_warning: false,
        })}
        onDomainUpdated={vi.fn()}
        onSettingsUpdated={vi.fn()}
        onReloadAll={vi.fn().mockResolvedValue(undefined)}
        onStatus={vi.fn()}
        onError={vi.fn()}
      />
    );

    expect(screen.getByTestId("domain-ports-banner")).toHaveTextContent(
      "docker-compose.domain.yml"
    );

    await user.click(screen.getByTestId("ingress-mode-external_proxy"));
    expect(
      await screen.findByText("server_name smoker.isp-noc.co.id;")
    ).toBeInTheDocument();
  });
});
