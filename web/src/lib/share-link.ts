import { apiRequest, type ShareLinkResponse } from "@/lib/api";
import type { CustomTimeWindow } from "@/lib/tv-config";

/**
 * Generates an isolated read-only share URL for a single target (Admin-only endpoint)
 * and resolves relative paths against the active browser origin.
 */
export async function createTargetShareUrl(
  targetId: string,
  customWindow?: CustomTimeWindow | null
): Promise<{ url: string; expiresAt: string | null }> {
  const payload: Record<string, number> = {};
  if (customWindow && customWindow.fromSec > 0 && customWindow.toSec > customWindow.fromSec) {
    payload.from_sec = customWindow.fromSec;
    payload.to_sec = customWindow.toSec;
  }
  const resp = await apiRequest<ShareLinkResponse>(
    `/api/targets/${encodeURIComponent(targetId)}/share-link`,
    {
      method: "POST",
      body: JSON.stringify(payload),
    }
  );
  const rawUrl = resp.url || resp.path;
  const resolved =
    rawUrl.startsWith("http://") || rawUrl.startsWith("https://")
      ? rawUrl
      : typeof window !== "undefined"
      ? `${window.location.origin}${rawUrl.startsWith("/") ? rawUrl : `/${rawUrl}`}`
      : rawUrl;
  return { url: resolved, expiresAt: resp.expires_at ?? null };
}

export async function copyTextToClipboard(text: string): Promise<boolean> {
  if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to legacy textarea copy fallback
    }
  }
  if (typeof document === "undefined") return false;
  try {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.setAttribute("readonly", "");
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand("copy");
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}
