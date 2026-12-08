"use client";

import { useEffect, useState } from "react";
import type { SessionInfo, UserRole } from "@/lib/api";

export interface SessionState {
  username: string;
  role: UserRole;
  defaultRoute: string;
  loaded: boolean;
}

const ADMIN_ONLY_ROUTES = ["/probes", "/settings"];

let cached: SessionState | null = null;
let inflight: Promise<SessionState> | null = null;
const listeners = new Set<(s: SessionState) => void>();

function normalize(info: Partial<SessionInfo> | null | undefined): SessionState {
  const raw = info?.role;
  // Backward compatible: older Central builds return no role -> treat as admin.
  const role: UserRole = raw === "operator" || raw === "readonly" ? raw : "admin";
  return {
    username: info?.username ?? "",
    role,
    defaultRoute: info?.default_route || (role === "admin" ? "/" : "/tv"),
    loaded: true,
  };
}

async function fetchSession(): Promise<SessionState> {
  try {
    const res = await fetch("/api/auth/me", { credentials: "include" });
    if (!res || !res.ok) return normalize(null);
    const body = (await res.json().catch(() => null)) as Partial<SessionInfo> | null;
    return normalize(body);
  } catch {
    return normalize(null);
  }
}

export function clearSessionCache() {
  cached = null;
  inflight = null;
}

export function primeSessionCache(info: Partial<SessionInfo>) {
  cached = normalize(info);
  listeners.forEach((fn) => fn(cached as SessionState));
}

export function isAdminOnlyRoute(pathname: string): boolean {
  if (pathname === "/") return true;
  return ADMIN_ONLY_ROUTES.some((p) => pathname === p || pathname.startsWith(p + "/"));
}

/** Resolve a safe post-login destination for the given role. */
export function resolvePostLoginRoute(role: UserRole | undefined, defaultRoute: string | undefined, next: string | null): string {
  const effectiveRole: UserRole = role === "operator" || role === "readonly" ? role : "admin";
  const fallback = defaultRoute || (effectiveRole === "admin" ? "/" : "/tv");
  if (!next || !next.startsWith("/") || next.startsWith("//")) return fallback;
  const nextPath = next.split("?")[0];
  if (effectiveRole !== "admin" && isAdminOnlyRoute(nextPath)) return "/tv";
  return next;
}

export function useSession(): SessionState {
  const [state, setState] = useState<SessionState>(
    () => cached ?? { username: "", role: "admin", defaultRoute: "/", loaded: false }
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
        inflight = fetchSession().then((s) => {
          cached = s;
          listeners.forEach((fn) => fn(s));
          return s;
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
