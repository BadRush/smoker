import React from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { SettingsAclTab } from "./SettingsAclTab";
import { isAdminOnlyRoute, resolvePostLoginRoute } from "@/lib/useSession";
import type { SecurityACLSettings } from "@/lib/api";

function makeAclSettings(
  overrides: Partial<SecurityACLSettings> = {}
): SecurityACLSettings {
  return {
    ip_acl_enabled: false,
    web_allow_cidrs: [],
    tv_acl_mode: "follow_web",
    tv_allow_cidrs: [],
    probe_acl_mode: "any",
    probe_allow_cidrs: [],
    allow_public_share: true,
    detected_client_ip: "203.0.113.10",
    sub_user_enabled: false,
    sub_username: "",
    sub_role: "readonly",
    sub_password_set: false,
    updated_at: "2026-12-08T01:00:00Z",
    ...overrides,
  };
}

describe("SettingsAclTab", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("adds detected client IP, configures restricted operator user, and submits PUT /api/settings/acl", async () => {
    const user = userEvent.setup();
    const onAclUpdated = vi.fn();
    const onStatus = vi.fn();
    const onError = vi.fn();

    let capturedBody: Record<string, unknown> | null = null;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/settings/acl" && init?.method === "PUT") {
        capturedBody = JSON.parse(String(init.body ?? "{}")) as Record<
          string,
          unknown
        >;
        return new Response(
          JSON.stringify(
            makeAclSettings({
              ip_acl_enabled: true,
              web_allow_cidrs: ["203.0.113.10/32", "10.0.0.0/8"],
              sub_user_enabled: true,
              sub_username: "noc-shift",
              sub_role: "operator",
              sub_password_set: true,
            })
          ),
          { status: 200, headers: { "Content-Type": "application/json" } }
        );
      }
      return new Response("not found", { status: 404 });
    });

    render(
      <SettingsAclTab
        aclSettings={makeAclSettings()}
        onAclUpdated={onAclUpdated}
        onStatus={onStatus}
        onError={onError}
      />
    );

    expect(screen.getByTestId("acl-detected-ip")).toHaveTextContent(
      "203.0.113.10"
    );
    expect(screen.getByTestId("acl-status-badge")).toHaveTextContent(
      "DISABLED"
    );

    await user.click(screen.getByTestId("acl-enable-checkbox"));
    await user.click(screen.getByTestId("acl-add-my-ip-btn"));
    expect(screen.getByText("203.0.113.10/32")).toBeInTheDocument();

    await user.type(
      screen.getByLabelText("Web UI & API Allowlist CIDRs"),
      "10.0.0.0/8"
    );
    await user.click(screen.getByTestId("acl-add-cidr-btn"));
    expect(screen.getByText("10.0.0.0/8")).toBeInTheDocument();

    await user.click(screen.getByTestId("acl-sub-user-checkbox"));
    await user.type(screen.getByLabelText("Username"), "noc-shift");
    await user.selectOptions(screen.getByLabelText("Access Level"), "operator");
    await user.type(screen.getByLabelText(/Password/), "noc-pass-2026");

    await user.click(screen.getByTestId("acl-save-btn"));

    await waitFor(() => {
      expect(onAclUpdated).toHaveBeenCalled();
      expect(capturedBody).toMatchObject({
        ip_acl_enabled: true,
        web_allow_cidrs: ["203.0.113.10/32", "10.0.0.0/8"],
        sub_user_enabled: true,
        sub_username: "noc-shift",
        sub_role: "operator",
        sub_password: "noc-pass-2026",
      });
      expect(onStatus).toHaveBeenCalledWith(
        "ACL & user access settings saved and applied live."
      );
    });
  });

  it("surfaces anti-lockout RFC 9457 error detail from PUT /api/settings/acl", async () => {
    const user = userEvent.setup();
    const onError = vi.fn();

    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      new Response(
        JSON.stringify({
          type: "urn:smoker:error:self_lockout_prevented",
          title: "Unprocessable Entity",
          status: 422,
          detail:
            "Your current IP (203.0.113.10) is not covered by Web UI & API Allowed CIDRs.",
        }),
        { status: 422, headers: { "Content-Type": "application/problem+json" } }
      )
    );

    render(
      <SettingsAclTab
        aclSettings={makeAclSettings({ ip_acl_enabled: true, web_allow_cidrs: ["10.0.0.0/8"] })}
        onAclUpdated={vi.fn()}
        onStatus={vi.fn()}
        onError={onError}
      />
    );

    await user.click(screen.getByTestId("acl-save-btn"));

    await waitFor(() => {
      expect(onError).toHaveBeenCalledWith(
        "Your current IP (203.0.113.10) is not covered by Web UI & API Allowed CIDRs."
      );
    });
  });
});

describe("useSession post-login routing", () => {
  it("routes non-admin users to /tv by default and blocks admin-only ?next routes", () => {
    expect(resolvePostLoginRoute("admin", "/", null)).toBe("/");
    expect(resolvePostLoginRoute("admin", "/", "/settings?tab=acl")).toBe(
      "/settings?tab=acl"
    );

    expect(resolvePostLoginRoute("readonly", "/tv", null)).toBe("/tv");
    expect(resolvePostLoginRoute("operator", "/tv", null)).toBe("/tv");

    expect(resolvePostLoginRoute("readonly", "/tv", "/")).toBe("/tv");
    expect(resolvePostLoginRoute("readonly", "/tv", "/probes")).toBe("/tv");
    expect(resolvePostLoginRoute("operator", "/tv", "/settings?tab=acl")).toBe(
      "/tv"
    );

    expect(resolvePostLoginRoute("readonly", "/tv", "/targets")).toBe(
      "/targets"
    );
    expect(resolvePostLoginRoute("operator", "/tv", "/alerts")).toBe("/alerts");

    expect(isAdminOnlyRoute("/")).toBe(true);
    expect(isAdminOnlyRoute("/cluster")).toBe(true);
    expect(isAdminOnlyRoute("/probes")).toBe(true);
    expect(isAdminOnlyRoute("/settings")).toBe(true);
    expect(isAdminOnlyRoute("/targets")).toBe(false);
    expect(isAdminOnlyRoute("/alerts")).toBe(false);
    expect(isAdminOnlyRoute("/tv")).toBe(false);

    // Fail-closed: undefined role must never default to admin access.
    expect(resolvePostLoginRoute(undefined, undefined, "/")).toBe("/tv");
    expect(resolvePostLoginRoute(undefined, undefined, "/settings")).toBe("/tv");
  });
});
