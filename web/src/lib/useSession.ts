"use client";

import { useEffect, useState } from "react";
import type { SessionInfo, UserRole } from "@/lib/api";

export interface SessionState {
  username: string;
  role: UserRole;
  defaultRoute: string;
  loaded: boolean;
  authenticated: boolean;
}

const ADMIN_ONLY_ROUTES = ["/cluster", "/probes", "/settings"];

const UNAUTH_SESSION: SessionState = {
  username: "",
  role: "readonly",
  defaultRoute: "/tv",
  loaded: true,
  authenticated: false,
};

let cached: SessionState | null = null;
let inflight: Promise<SessionState | null> | null = null;
let sessionGen = 0;
const listeners = new Set<(s: SessionState) => void>();

function normalize(info: Partial<SessionInfo> | null | undefined): SessionState | null {
  if (!info || !info.username) return null;
  const raw = info.role;
  if (raw !== "admin" && raw !== "operator" && raw !== "readonly") {
    return null;
  }
  const role: UserRole = raw;
  return {
    username: info.username,
    role,
    defaultRoute: info.default_route || (role === "admin" ? "/" : "/tv"),
    loaded: true,
    authenticated: true,
  };
}

async function fetchSession(): Promise<SessionState | null> {
  try {
    const res = await fetch("/api/auth/me", { credentials: "include" });
    if (!res || !res.ok) return null;
    const body = (await res.json().catch(() => null)) as Partial<SessionInfo> | null;
    return normalize(body);
  } catch {
    return null;
  }
}

export function clearSessionCache() {
  sessionGen += 1;
  cached = null;
  inflight = null;
}

export function primeSessionCache(info: Partial<SessionInfo>) {
  sessionGen += 1;
  const next = normalize(info);
  cached = next;
  inflight = null;
  if (next) {
    listeners.forEach((fn) => fn(next));
  }
}

export function isAdminOnlyRoute(pathname: string): boolean {
  if (pathname === "/") return true;
  return ADMIN_ONLY_ROUTES.some((p) => pathname === p || pathname.startsWith(p + "/"));
}

/** Resolve a safe post-login destination for the given role. */
export function resolvePostLoginRoute(role: UserRole | undefined, defaultRoute: string | undefined, next: string | null): string {
  const effectiveRole: UserRole =
    role === "admin" || role === "operator" || role === "readonly" ? role : "readonly";
  const fallback = defaultRoute || (effectiveRole === "admin" ? "/" : "/tv");
  if (!next || !next.startsWith("/") || next.startsWith("//")) return fallback;
  const nextPath = next.split("?")[0];
  if (effectiveRole !== "admin" && isAdminOnlyRoute(nextPath)) return "/tv";
  return next;
}

export function useSession(): SessionState {
  const [state, setState] = useState<SessionState>(
    () =>
      cached ?? {
        username: "",
        role: "readonly",
        defaultRoute: "/tv",
        loaded: false,
        authenticated: false,
      }
  );

  useEffect(() => {
    let alive = true;
    const onUpdate = (s: SessionState) => {
      if (alive) setState(s);
    };
    listeners.add(onUpdate);
    if (cached) {
      setState(cached);
    } else {
      if (!inflight) {
        const reqGen = sessionGen;
        inflight = fetchSession()
          .then((s) => {
            if (reqGen !== sessionGen) {
              return s;
            }
            if (s) {
              cached = s;
              listeners.forEach((fn) => fn(s));
            } else {
              listeners.forEach((fn) => fn(UNAUTH_SESSION));
            }
            return s;
          })
          .finally(() => {
            if (reqGen === sessionGen) {
              inflight = null;
            }
          });
      }
      void inflight;
    }
    return () => {
      alive = false;
      listeners.delete(onUpdate);
    };
  }, []);

  return state;
}
