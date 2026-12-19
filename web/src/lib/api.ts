import type { components } from "./api-schema";

export type Probe = components["schemas"]["Probe"];
export type CreateProbeResponse = components["schemas"]["CreateProbeResponse"];
export type ClusterStatus = components["schemas"]["ClusterStatusResponse"];
export type ClusterHAReplica = components["schemas"]["ClusterHAReplica"];
export type ClusterHASlot = components["schemas"]["ClusterHASlot"];
export type TargetGroup = components["schemas"]["TargetGroup"];
export type Target = components["schemas"]["Target"];
export type TargetInput = components["schemas"]["TargetInput"];
export type SparkPoint = components["schemas"]["SparkPoint"];
export type MatrixCell = components["schemas"]["MatrixCell"];
export type MatrixSnapshot = components["schemas"]["MatrixSnapshot"];
export type ProbeSeries = components["schemas"]["ProbeSeries"];
export type TargetSeriesResponse = components["schemas"]["TargetSeriesResponse"];
export type BatchSeriesResponse = components["schemas"]["BatchSeriesResponse"];
export type MTRSnapshot = components["schemas"]["MTRSnapshot"];
export type MTRHop = components["schemas"]["MTRHop"];
export type AlertRule = components["schemas"]["AlertRule"];
export type AlertRuleInput = components["schemas"]["AlertRuleInput"];
export type AlertChannel = components["schemas"]["AlertChannel"];
export type AlertChannelInput = components["schemas"]["AlertChannelInput"];
export type AlertChannelUpdateInput = components["schemas"]["AlertChannelUpdateInput"];
export type DeleteAlertChannelResponse = components["schemas"]["DeleteAlertChannelResponse"];
export type NotificationRoute = components["schemas"]["NotificationRoute"];
export type NotificationRouteInput = components["schemas"]["NotificationRouteInput"];
export type Incident = components["schemas"]["Incident"];
export type SystemSettings = components["schemas"]["SystemSettings"];
export type SystemSettingsInput = components["schemas"]["SystemSettingsInput"];
export type SessionInfo = components["schemas"]["SessionInfo"];
export type TVPreset = components["schemas"]["TVPreset"];
export type TVPresetInput = components["schemas"]["TVPresetInput"];
export type ShareTarget = components["schemas"]["ShareTarget"];
export type ShareDefaultWindow = components["schemas"]["ShareDefaultWindow"];
export type ShareSeriesResponse = components["schemas"]["ShareSeriesResponse"];
export type ShareLinkResponse = components["schemas"]["ShareLinkResponse"];
export type CertInfo = components["schemas"]["CertInfo"];
export type DomainSettings = components["schemas"]["DomainSettings"];
export type DomainSettingsInput = components["schemas"]["DomainSettingsInput"];
export type DomainPreflightRequest = components["schemas"]["DomainPreflightRequest"];
export type DomainPreflightResponse = components["schemas"]["DomainPreflightResponse"];
export type ProxySnippetResponse = components["schemas"]["ProxySnippetResponse"];
export type UserRole = components["schemas"]["UserRole"];
export type SecurityACLSettings = components["schemas"]["SecurityACLSettings"];
export type SecurityACLSettingsInput = components["schemas"]["SecurityACLSettingsInput"];

export class ApiError extends Error {
  status: number;
  detail: string;
  requestId?: string;
  code?: string;

  constructor(status: number, detail: string, requestId?: string, code?: string) {
    super(detail);
    this.status = status;
    this.detail = detail;
    this.requestId = requestId;
    this.code = code;
  }
}

export async function apiRequest<T>(
  url: string,
  init?: RequestInit
): Promise<T> {
  const mergedHeaders: Record<string, string> = {};
  if (!(init?.body instanceof FormData)) {
    mergedHeaders["Content-Type"] = "application/json";
  }
  if (init?.headers) {
    if (init.headers instanceof Headers) {
      init.headers.forEach((v, k) => {
        mergedHeaders[k] = v;
      });
    } else if (Array.isArray(init.headers)) {
      for (const [k, v] of init.headers) {
        mergedHeaders[k] = v;
      }
    } else {
      Object.assign(mergedHeaders, init.headers);
    }
  }
  const res = await fetch(url, {
    ...init,
    credentials: init?.credentials ?? "include",
    headers: mergedHeaders,
  });

  if (res.status === 204) {
    return undefined as T;
  }

  const text = await res.text();
  let parsed: Record<string, unknown> = {};
  if (text) {
    try {
      parsed = JSON.parse(text) as Record<string, unknown>;
    } catch {
      parsed = { detail: text };
    }
  }

  if (!res.ok) {
    const detail =
      typeof parsed.detail === "string"
        ? parsed.detail
        : typeof parsed.title === "string"
        ? parsed.title
        : `HTTP ${res.status}`;
    const reqId =
      typeof parsed.request_id === "string" ? parsed.request_id : undefined;
    const rawType = typeof parsed.type === "string" ? parsed.type : undefined;
    const code = rawType?.startsWith("urn:smoker:error:")
      ? rawType.slice("urn:smoker:error:".length)
      : rawType;
    throw new ApiError(res.status, detail, reqId, code);
  }

  return parsed as T;
}
