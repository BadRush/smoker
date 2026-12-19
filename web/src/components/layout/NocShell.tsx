"use client";

import React, { useEffect, useState } from "react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import {
  Activity,
  Bell,
  Crosshair,
  Grid3X3,
  Keyboard,
  LogOut,
  Menu,
  Server,
  Settings,
  Tv,
  X,
} from "lucide-react";
import {
  isEditableTarget,
  KeyboardShortcutsModal,
} from "@/components/layout/KeyboardShortcutsModal";
import { apiRequest } from "@/lib/api";
import type { WsState } from "@/lib/useLiveSocket";
import { clearSessionCache, isAdminOnlyRoute, useSession } from "@/lib/useSession";

interface NocShellProps {
  children: React.ReactNode;
  wsState?: WsState;
  activeIncidents?: number;
  mainMaxWidth?: string | null;
}

const NAV_ITEMS = [
  { href: "/", label: "Dashboard", icon: Grid3X3 },
  { href: "/cluster", label: "Cluster", icon: Server },
  { href: "/targets", label: "Targets", icon: Crosshair },
  { href: "/alerts", label: "Alerts", icon: Bell },
  { href: "/settings", label: "Settings", icon: Settings },
  { href: "/tv", label: "TV Display", icon: Tv },
];

export function NocShell({
  children,
  activeIncidents = 0,
  mainMaxWidth,
}: NocShellProps) {
  const pathname = usePathname();
  const router = useRouter();
  const session = useSession();
  const [mobileOpen, setMobileOpen] = useState(false);
  const [showShortcuts, setShowShortcuts] = useState(false);

  const isAdmin = session.role === "admin";
  const homeHref = isAdmin ? "/" : "/tv";
  const visibleNavItems = isAdmin
    ? NAV_ITEMS
    : NAV_ITEMS.filter(
        (item) =>
          item.href === "/targets" ||
          item.href === "/alerts" ||
          item.href === "/tv"
      );

  useEffect(() => {
    if (
      session.loaded &&
      session.authenticated &&
      session.role !== "admin" &&
      isAdminOnlyRoute(pathname)
    ) {
      router.replace("/tv");
    }
  }, [session.loaded, session.authenticated, session.role, pathname, router]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMobileOpen(false);
        return;
      }
      if (
        e.key === "?" &&
        !e.ctrlKey &&
        !e.metaKey &&
        !e.altKey &&
        !isEditableTarget(e.target)
      ) {
        e.preventDefault();
        setShowShortcuts((prev) => !prev);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  async function handleLogout() {
    try {
      await apiRequest("/api/auth/logout", { method: "POST" });
    } finally {
      clearSessionCache();
      router.replace("/login");
    }
  }

  return (
    <div
      data-noc-shell="true"
      className="min-h-screen flex flex-col bg-canvas text-zinc-100"
    >
      <header className="sticky top-0 z-30 border-b border-border bg-surface/95 backdrop-blur">
        <div className="mx-auto flex h-14 max-w-[1600px] items-center justify-between px-4 sm:px-6">
          <div className="flex items-center gap-6 min-w-0">
            <Link
              href={homeHref}
              className="flex shrink-0 items-center gap-2.5 font-semibold tracking-tight text-zinc-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-400 rounded-md px-1"
            >
              <span className="flex h-7 w-7 items-center justify-center rounded-md bg-emerald-500/15 border border-emerald-500/40 text-emerald-400">
                <Activity className="h-4 w-4" aria-hidden="true" />
              </span>
              <span className="text-sm font-bold tracking-wider uppercase">
                Smoker
              </span>
            </Link>

            <nav aria-label="Main navigation" className="hidden md:flex items-center gap-1">
              {visibleNavItems.map((item) => {
                const active =
                  item.href === "/"
                    ? pathname === "/"
                    : item.href === "/cluster"
                    ? pathname.startsWith("/cluster") || pathname.startsWith("/probes")
                    : pathname.startsWith(item.href);
                const Icon = item.icon;
                return (
                  <Link
                    key={item.href}
                    href={item.href}
                    className={`relative flex shrink-0 items-center gap-2 whitespace-nowrap rounded-md border px-3 py-1.5 text-sm font-medium transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-400 ${
                      active
                        ? "border-border bg-elevated text-zinc-50"
                        : "border-transparent text-zinc-400 hover:text-zinc-100 hover:bg-elevated/60"
                    }`}
                  >
                    <Icon className="h-4 w-4 shrink-0" aria-hidden="true" />
                    <span>{item.label}</span>
                    {item.href === "/alerts" && activeIncidents > 0 && (
                      <span
                        aria-label={`${activeIncidents} open incidents`}
                        className="pointer-events-none absolute -right-1.5 -top-1.5 min-w-[18px] rounded-full border border-rose-500/50 bg-rose-950/95 px-1 text-center text-[10px] font-mono font-semibold leading-4 text-rose-300 tabular-nums shadow-sm"
                      >
                        {activeIncidents}
                      </span>
                    )}
                  </Link>
                );
              })}
            </nav>
          </div>

          <div className="flex shrink-0 items-center gap-2.5">
            {session.loaded && !isAdmin && (
              <span
                data-testid="noc-role-badge"
                className={`hidden md:inline-flex items-center rounded border px-2 py-0.5 font-mono text-[10px] font-semibold uppercase tracking-wide ${
                  session.role === "operator"
                    ? "border-emerald-500/40 bg-emerald-500/10 text-emerald-300"
                    : "border-cyan-500/40 bg-cyan-500/10 text-cyan-300"
                }`}
              >
                {session.username ? `${session.username} · ` : ""}
                {session.role === "operator" ? "OPERATOR" : "READ-ONLY"}
              </span>
            )}
            <button
              type="button"
              data-testid="noc-shortcuts-btn"
              onClick={() => setShowShortcuts(true)}
              title="Keyboard shortcuts (?)"
              aria-label="Keyboard shortcuts"
              className="hidden md:inline-flex h-8 w-8 items-center justify-center rounded-md border border-border bg-elevated text-zinc-400 hover:text-zinc-100 hover:border-zinc-600 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-400"
            >
              <Keyboard className="h-3.5 w-3.5" aria-hidden="true" />
            </button>

            <button
              type="button"
              onClick={handleLogout}
              className="hidden md:inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border border-border bg-elevated px-2.5 py-1.5 text-xs font-medium text-zinc-300 hover:text-white hover:border-zinc-600 transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-400"
              aria-label="Sign out"
            >
              <LogOut className="h-3.5 w-3.5" aria-hidden="true" />
              <span>Logout</span>
            </button>

            <Link
              href="/tv"
              aria-label="Open TV Display"
              className="md:hidden inline-flex h-9 items-center gap-1.5 rounded-md border border-border bg-elevated px-2.5 text-xs font-medium text-cyan-300 hover:border-cyan-500/50 hover:text-cyan-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-400"
            >
              <Tv className="h-3.5 w-3.5" aria-hidden="true" />
              <span>TV</span>
            </Link>

            <button
              type="button"
              onClick={() => setMobileOpen((prev) => !prev)}
              className="md:hidden inline-flex h-9 w-9 items-center justify-center rounded-md border border-border bg-elevated text-zinc-300 hover:text-white focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-emerald-400"
              aria-label={mobileOpen ? "Close menu" : "Open menu"}
              aria-expanded={mobileOpen}
            >
              {mobileOpen ? <X className="h-5 w-5" /> : <Menu className="h-5 w-5" />}
            </button>
          </div>
        </div>

        {mobileOpen && (
          <div className="md:hidden border-t border-border bg-surface px-4 py-3 space-y-1">
            {visibleNavItems.map((item) => {
              const active =
                item.href === "/"
                  ? pathname === "/"
                  : item.href === "/cluster"
                  ? pathname.startsWith("/cluster") || pathname.startsWith("/probes")
                  : pathname.startsWith(item.href);
              const Icon = item.icon;
              return (
                <Link
                  key={item.href}
                  href={item.href}
                  onClick={() => setMobileOpen(false)}
                  className={`flex items-center justify-between rounded-md border px-3 py-2 text-sm font-medium ${
                    active
                      ? "border-border bg-elevated text-zinc-50"
                      : "border-transparent text-zinc-400 hover:text-zinc-100"
                  }`}
                >
                  <span className="flex items-center gap-2">
                    <Icon className="h-4 w-4" aria-hidden="true" />
                    {item.label}
                  </span>
                  {item.href === "/alerts" && activeIncidents > 0 && (
                    <span className="rounded-full bg-rose-500/20 px-2 py-0.5 text-xs font-mono text-rose-400">
                      {activeIncidents}
                    </span>
                  )}
                </Link>
              );
            })}
            <button
              type="button"
              onClick={handleLogout}
              className="w-full flex items-center gap-2 rounded-md px-3 py-2 text-sm font-medium text-rose-400 hover:bg-elevated"
            >
              <LogOut className="h-4 w-4" aria-hidden="true" />
              <span>Logout</span>
            </button>
          </div>
        )}
      </header>

      <main
        style={mainMaxWidth ? { maxWidth: mainMaxWidth } : undefined}
        className={`mx-auto w-full flex-1 px-2.5 py-3 sm:px-6 sm:py-6 pb-safe ${
          mainMaxWidth ? "" : "max-w-[1600px]"
        }`}
      >
        {children}
      </main>

      <KeyboardShortcutsModal
        open={showShortcuts}
        onClose={() => setShowShortcuts(false)}
      />
    </div>
  );
}
