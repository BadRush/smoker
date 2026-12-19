import type { MatrixCell, Probe, Target } from "./api";
import {
  clampChartHeight,
  clampColumnCount,
  parseWidthSpec,
  resolveEffectivePixelWidth,
  VALID_FLOW_MODES,
  VALID_LAYOUT_PRESETS,
  type FlowMode,
  type LayoutPreset,
} from "./display-layout";
import {
  groupItemsByProtocol,
  isValidProtocolFamily,
  matchesProtocolAndIpFilter,
  type IpFamilyFilter,
  type ProtocolFamily,
} from "./protocol-filters";
import type { CellStatus } from "./smoke-math";

export const UNGROUPED_GROUP_TOKEN = "ungrouped";
export const TV_CONFIG_STORAGE_KEY = "smoker.tv.config.v1";

export type TvOrientation = "landscape" | "portrait";
export type TvRange = "15m" | "1h" | "3h" | "6h" | "12h" | "24h" | "3d" | "7d" | "30d";
export type TvProbeDisplayMode = "per-probe" | "per-target";
export type TvSpotlightMode = "off" | "vip" | "all";

export interface CustomTimeWindow {
  fromSec: number;
  toSec: number;
}

export const MIN_CUSTOM_WINDOW_SPAN_SEC = 60;
export const MAX_CUSTOM_WINDOW_SPAN_SEC = 730 * 86400;

export const TV_RANGES: readonly TvRange[] = [
  "15m",
  "1h",
  "3h",
  "6h",
  "12h",
  "24h",
  "3d",
  "7d",
  "30d",
] as const;

const SHORT_MONTHS = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "May",
  "Jun",
  "Jul",
  "Aug",
  "Sep",
  "Oct",
  "Nov",
  "Dec",
] as const;

function pad2(n: number): string {
  return String(n).padStart(2, "0");
}

/** Parses ?from=<unix>&to=<unix> (seconds or milliseconds) from a URL search string. */
export function parseCustomWindowFromSearch(
  search: string
): CustomTimeWindow | null {
  const raw = search.startsWith("?") ? search.slice(1) : search;
  const params = new URLSearchParams(raw);
  const fromRaw = params.get("from");
  const toRaw = params.get("to");
  if (!fromRaw || !toRaw) return null;
  const fromNum = Number(fromRaw);
  const toNum = Number(toRaw);
  if (!Number.isFinite(fromNum) || !Number.isFinite(toNum)) return null;
  const fromSec = Math.floor(fromNum > 1e12 ? fromNum / 1000 : fromNum);
  const toSec = Math.floor(toNum > 1e12 ? toNum / 1000 : toNum);
  const span = toSec - fromSec;
  if (span < MIN_CUSTOM_WINDOW_SPAN_SEC || span > MAX_CUSTOM_WINDOW_SPAN_SEC) {
    return null;
  }
  return { fromSec, toSec };
}

/** Formats a custom Unix window concisely in 24h local time, e.g. "18 Nov 08:00 – 19 Nov 14:00". */
export function formatCustomWindowShort(fromSec: number, toSec: number): string {
  const f = new Date(fromSec * 1000);
  const t = new Date(toSec * 1000);
  const sameDay =
    f.getFullYear() === t.getFullYear() &&
    f.getMonth() === t.getMonth() &&
    f.getDate() === t.getDate();
  const fDate = `${pad2(f.getDate())} ${SHORT_MONTHS[f.getMonth()]}`;
  const fTime = `${pad2(f.getHours())}:${pad2(f.getMinutes())}`;
  const tDate = `${pad2(t.getDate())} ${SHORT_MONTHS[t.getMonth()]}`;
  const tTime = `${pad2(t.getHours())}:${pad2(t.getMinutes())}`;
  if (sameDay) {
    return `${fDate} ${fTime} – ${tTime}`;
  }
  return `${fDate} ${fTime} – ${tDate} ${tTime}`;
}

export interface TvWallConfig {
  orientation: TvOrientation;
  groups: string[];
  probes: string[];
  probeDisplayMode: TvProbeDisplayMode;
  groupByProbe: boolean;
  spotlightMode: TvSpotlightMode;
  autoSwitchSpotlight: boolean;
  protocols: ProtocolFamily[];
  ipVersion: IpFamilyFilter;
  splitByProtocol: boolean;
  rotateSec: number;
  cardsPerPage: number;
  range: TvRange;
  sound: boolean;
  layoutMode: LayoutPreset;
  customCols: number;
  flowMode: FlowMode;
  widthSpec: string;
  rowCardWidth: string;
  chartHeight: number;
  gridZoom: number;
}

export interface TargetHealthSummary {
  cardKey?: string;
  focalProbeId?: string;
  focalProbeName?: string;
  focalProbeLocation?: string;
  target: Target;
  worstStatus: CellStatus;
  maxLossPct: number;
  maxP50Ms: number | null;
  maxP95Ms: number | null;
  cells: MatrixCell[];
  impairedProbeIds: string[];
  isPinnedVip: boolean;
  isImpaired: boolean;
}

export interface TvPageSlide {
  kind: "highlight" | "grid";
  label: string;
  items: TargetHealthSummary[];
}

export interface TvGridLayout {
  cols: number;
  rows: number;
  cardsPerPage: number;
  cardWidth: number;
  cardHeight: number;
  panelWidth: number;
  panelHeight: number;
  aspectRatio: number;
  horizontalScroll?: boolean;
}

export interface TvZoomStep {
  cols: number;
  rows: number;
  capacity: number;
  cardWidth: number;
  cardHeight: number;
  panelWidth: number;
  panelHeight: number;
  aspectRatio: number;
}

const VALID_ROTATE = new Set([0, 10, 15, 30, 60]);
export const MANUAL_CARD_OPTIONS = [4, 6, 8, 9, 12, 16] as const;
const VALID_CARDS = new Set([0, ...MANUAL_CARD_OPTIONS]);
const VALID_RANGES = new Set<string>(TV_RANGES);

export function clampGridZoom(raw: unknown): number {
  if (raw === "" || raw === null || raw === undefined) return 0;
  const n = typeof raw === "number" ? raw : Number(raw);
  if (!Number.isFinite(n) || n <= 0) return 0;
  return Math.max(1, Math.min(64, Math.round(n)));
}

export const DEFAULT_TV_CONFIG: TvWallConfig = {
  orientation: "landscape",
  groups: [],
  probes: [],
  probeDisplayMode: "per-probe",
  groupByProbe: false,
  spotlightMode: "off",
  autoSwitchSpotlight: false,
  protocols: [],
  ipVersion: "all",
  splitByProtocol: false,
  rotateSec: 0,
  cardsPerPage: 0, // 0 = Auto Best Fit
  range: "3h",
  sound: false,
  layoutMode: "auto",
  customCols: 0,
  flowMode: "auto",
  widthSpec: "full",
  rowCardWidth: "auto",
  chartHeight: 0,
  gridZoom: 0, // 0 = Auto Best Fit
};

function sanitizeTvWidthSpec(raw: string | null | undefined): string {
  const parsed = parseWidthSpec(raw, {
    allowAuto: false,
    allowFull: true,
    minPx: 320,
    maxPx: 2560,
    minPct: 35,
    maxPct: 100,
  });
  return parsed ? parsed.normalized : DEFAULT_TV_CONFIG.widthSpec;
}

function sanitizeTvRowCardWidth(raw: string | null | undefined): string {
  const parsed = parseWidthSpec(raw, {
    allowAuto: true,
    allowFull: false,
    minPx: 280,
    maxPx: 1600,
    minPct: 20,
    maxPct: 100,
  });
  return parsed ? parsed.normalized : DEFAULT_TV_CONFIG.rowCardWidth;
}

export function sanitizeTvConfig(raw: unknown): TvWallConfig {
  if (!raw || typeof raw !== "object") {
    return { ...DEFAULT_TV_CONFIG };
  }
  const obj = raw as Partial<TvWallConfig>;
  const orientation: TvOrientation =
    obj.orientation === "portrait" ? "portrait" : "landscape";
  const groups = Array.isArray(obj.groups)
    ? obj.groups.map((s) => String(s).trim()).filter(Boolean)
    : [];
  const probes: string[] = [];
  const seenProbe = new Set<string>();
  if (Array.isArray(obj.probes)) {
    for (const part of obj.probes) {
      const clean = String(part).trim();
      if (clean && !seenProbe.has(clean)) {
        seenProbe.add(clean);
        probes.push(clean);
      }
    }
  }
  const probeDisplayMode: TvProbeDisplayMode =
    obj.probeDisplayMode === "per-target" ? "per-target" : "per-probe";
  const groupByProbe = Boolean(obj.groupByProbe);
  const spotlightMode: TvSpotlightMode =
    obj.spotlightMode === "vip" || obj.spotlightMode === "all"
      ? obj.spotlightMode
      : "off";
  const autoSwitchSpotlight =
    spotlightMode !== "off" && Boolean(obj.autoSwitchSpotlight);
  const protocols: ProtocolFamily[] = [];
  const seenProto = new Set<ProtocolFamily>();
  if (Array.isArray(obj.protocols)) {
    for (const part of obj.protocols) {
      const clean = String(part).trim().toLowerCase();
      if (isValidProtocolFamily(clean) && !seenProto.has(clean)) {
        seenProto.add(clean);
        protocols.push(clean);
      }
    }
  }
  const ipVersion: IpFamilyFilter =
    obj.ipVersion === "ipv4" || obj.ipVersion === "ipv6" ? obj.ipVersion : "all";
  const splitByProtocol = Boolean(obj.splitByProtocol);
  const rotateSec =
    typeof obj.rotateSec === "number" && VALID_ROTATE.has(obj.rotateSec)
      ? obj.rotateSec
      : DEFAULT_TV_CONFIG.rotateSec;
  const cardsPerPage =
    typeof obj.cardsPerPage === "number" && VALID_CARDS.has(obj.cardsPerPage)
      ? obj.cardsPerPage
      : DEFAULT_TV_CONFIG.cardsPerPage;
  const range: TvRange = VALID_RANGES.has(String(obj.range))
    ? (obj.range as TvRange)
    : DEFAULT_TV_CONFIG.range;
  const sound = Boolean(obj.sound);
  const layoutMode: LayoutPreset = VALID_LAYOUT_PRESETS.has(
    obj.layoutMode as LayoutPreset
  )
    ? (obj.layoutMode as LayoutPreset)
    : DEFAULT_TV_CONFIG.layoutMode;
  const rawCols = typeof obj.customCols === "number" ? obj.customCols : Number(obj.customCols);
  const customCols =
    Number.isFinite(rawCols) && rawCols > 0 ? clampColumnCount(rawCols, 0) : 0;
  const flowMode: FlowMode = VALID_FLOW_MODES.has(obj.flowMode as FlowMode)
    ? (obj.flowMode as FlowMode)
    : DEFAULT_TV_CONFIG.flowMode;
  const widthSpec = sanitizeTvWidthSpec(obj.widthSpec);
  const rowCardWidth = sanitizeTvRowCardWidth(obj.rowCardWidth);
  const chartHeight = clampChartHeight(
    obj.chartHeight,
    DEFAULT_TV_CONFIG.chartHeight
  );
  const gridZoom = clampGridZoom(obj.gridZoom);

  return {
    orientation,
    groups,
    probes,
    probeDisplayMode,
    groupByProbe,
    spotlightMode,
    autoSwitchSpotlight,
    protocols,
    ipVersion,
    splitByProtocol,
    rotateSec,
    cardsPerPage,
    range,
    sound,
    layoutMode,
    customCols,
    flowMode,
    widthSpec,
    rowCardWidth,
    chartHeight,
    gridZoom,
  };
}

export function loadTvConfigFromStorage(): TvWallConfig | null {
  if (typeof window === "undefined") return null;
  try {
    const raw = window.localStorage.getItem(TV_CONFIG_STORAGE_KEY);
    if (!raw) return null;
    return sanitizeTvConfig(JSON.parse(raw));
  } catch {
    return null;
  }
}

export function saveTvConfigToStorage(cfg: TvWallConfig): void {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(
      TV_CONFIG_STORAGE_KEY,
      JSON.stringify(sanitizeTvConfig(cfg))
    );
  } catch {
    // ignore storage quota errors
  }
}

export function parseTvConfig(search: string): TvWallConfig {
  const raw = search.startsWith("?") ? search.slice(1) : search;
  const params = new URLSearchParams(raw);

  const oriParam = params.get("orientation");
  const orientation: TvOrientation =
    oriParam === "portrait" ? "portrait" : "landscape";

  const groupsParam = params.get("groups") ?? "";
  const groups = groupsParam
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);

  const probesParam = params.get("probes") ?? "";
  const probes: string[] = [];
  const seenProbe = new Set<string>();
  for (const part of probesParam.split(",")) {
    const clean = part.trim();
    if (clean && !seenProbe.has(clean)) {
      seenProbe.add(clean);
      probes.push(clean);
    }
  }

  const probeModeParam = (params.get("probeMode") ?? "").trim().toLowerCase();
  const probeDisplayMode: TvProbeDisplayMode =
    probeModeParam === "per-target" ? "per-target" : "per-probe";

  const groupProbeParam = (params.get("groupProbe") ?? "").trim().toLowerCase();
  const groupByProbe = groupProbeParam === "1" || groupProbeParam === "true";

  const spotlightParam = (params.get("spotlight") ?? "").trim().toLowerCase();
  const spotlightMode: TvSpotlightMode =
    spotlightParam === "vip" || spotlightParam === "all"
      ? spotlightParam
      : "off";

  const autoSwitchParam = (params.get("autoSwitch") ?? "").trim().toLowerCase();
  const autoSwitchSpotlight =
    spotlightMode !== "off" &&
    (autoSwitchParam === "1" || autoSwitchParam === "true");

  const protocolsParam = params.get("protocols") ?? "";
  const protocols: ProtocolFamily[] = [];
  const seenProto = new Set<ProtocolFamily>();
  for (const part of protocolsParam.split(",")) {
    const clean = part.trim().toLowerCase();
    if (isValidProtocolFamily(clean) && !seenProto.has(clean)) {
      seenProto.add(clean);
      protocols.push(clean);
    }
  }

  const ipParam = (params.get("ip") ?? "").trim().toLowerCase();
  const ipVersion: IpFamilyFilter =
    ipParam === "ipv4" || ipParam === "ipv6" ? ipParam : "all";

  const splitParam = (params.get("split") ?? "").trim().toLowerCase();
  const splitByProtocol = splitParam === "protocol" || splitParam === "1" || splitParam === "true";

  const rotateNum = Number(params.get("rotate"));
  const rotateSec =
    params.has("rotate") && VALID_ROTATE.has(rotateNum)
      ? rotateNum
      : DEFAULT_TV_CONFIG.rotateSec;

  const cardsRaw = params.get("cards");
  let cardsPerPage = DEFAULT_TV_CONFIG.cardsPerPage;
  if (cardsRaw === "auto" || cardsRaw === "0") {
    cardsPerPage = 0;
  } else if (cardsRaw !== null) {
    const cardsNum = Number(cardsRaw);
    if (Number.isInteger(cardsNum) && VALID_CARDS.has(cardsNum)) {
      cardsPerPage = cardsNum;
    }
  }

  const rangeParam = params.get("range") ?? "";
  const range: TvRange = VALID_RANGES.has(rangeParam)
    ? (rangeParam as TvRange)
    : DEFAULT_TV_CONFIG.range;

  const soundParam = params.get("sound");
  const sound = soundParam === "1" || soundParam === "true";

  const layoutParam = (params.get("layout") ?? "").trim().toLowerCase();
  const layoutMode: LayoutPreset = VALID_LAYOUT_PRESETS.has(
    layoutParam as LayoutPreset
  )
    ? (layoutParam as LayoutPreset)
    : DEFAULT_TV_CONFIG.layoutMode;

  const colsRaw = params.get("cols");
  const colsNum = colsRaw ? Number(colsRaw) : 0;
  const customCols =
    Number.isFinite(colsNum) && colsNum > 0
      ? clampColumnCount(colsNum, 0)
      : DEFAULT_TV_CONFIG.customCols;

  const flowParam = (params.get("flow") ?? "").trim().toLowerCase();
  const flowMode: FlowMode = VALID_FLOW_MODES.has(flowParam as FlowMode)
    ? (flowParam as FlowMode)
    : DEFAULT_TV_CONFIG.flowMode;

  const widthSpec = sanitizeTvWidthSpec(params.get("width"));
  const rowCardWidth = sanitizeTvRowCardWidth(params.get("rowW"));
  const chartHeight = clampChartHeight(
    params.get("chartH"),
    DEFAULT_TV_CONFIG.chartHeight
  );
  const gridZoom = clampGridZoom(params.get("gridZoom"));

  return {
    orientation,
    groups,
    probes,
    probeDisplayMode,
    groupByProbe,
    spotlightMode,
    autoSwitchSpotlight,
    protocols,
    ipVersion,
    splitByProtocol,
    rotateSec,
    cardsPerPage,
    range,
    sound,
    layoutMode,
    customCols,
    flowMode,
    widthSpec,
    rowCardWidth,
    chartHeight,
    gridZoom,
  };
}

export function serializeTvConfig(cfg: TvWallConfig): string {
  const params = new URLSearchParams();
  params.set("orientation", cfg.orientation);
  if (cfg.groups.length > 0) {
    params.set("groups", cfg.groups.join(","));
  }
  if (cfg.probes.length > 0) {
    params.set("probes", cfg.probes.join(","));
  }
  if (cfg.probeDisplayMode !== DEFAULT_TV_CONFIG.probeDisplayMode) {
    params.set("probeMode", cfg.probeDisplayMode);
  }
  if (cfg.groupByProbe) {
    params.set("groupProbe", "1");
  }
  if (cfg.spotlightMode !== DEFAULT_TV_CONFIG.spotlightMode) {
    params.set("spotlight", cfg.spotlightMode);
  }
  if (cfg.spotlightMode !== "off" && cfg.autoSwitchSpotlight) {
    params.set("autoSwitch", "1");
  }
  if (cfg.protocols.length > 0) {
    params.set("protocols", cfg.protocols.join(","));
  }
  if (cfg.ipVersion !== "all") {
    params.set("ip", cfg.ipVersion);
  }
  if (cfg.splitByProtocol) {
    params.set("split", "protocol");
  }
  params.set("rotate", String(cfg.rotateSec));
  params.set("cards", cfg.cardsPerPage === 0 ? "auto" : String(cfg.cardsPerPage));
  params.set("range", cfg.range);
  params.set("sound", cfg.sound ? "1" : "0");
  if (cfg.layoutMode !== DEFAULT_TV_CONFIG.layoutMode) {
    params.set("layout", cfg.layoutMode);
  }
  if (cfg.customCols > 0) {
    params.set("cols", String(clampColumnCount(cfg.customCols, 1)));
  }
  if (cfg.flowMode !== DEFAULT_TV_CONFIG.flowMode) {
    params.set("flow", cfg.flowMode);
  }
  if (cfg.widthSpec !== DEFAULT_TV_CONFIG.widthSpec) {
    params.set("width", cfg.widthSpec);
  }
  if (cfg.rowCardWidth !== DEFAULT_TV_CONFIG.rowCardWidth) {
    params.set("rowW", cfg.rowCardWidth);
  }
  if (cfg.chartHeight > 0) {
    params.set("chartH", String(clampChartHeight(cfg.chartHeight, 0)));
  }
  if (cfg.gridZoom > 0) {
    params.set("gridZoom", String(clampGridZoom(cfg.gridZoom)));
  }
  return params.toString();
}

function statusSeverity(status: CellStatus | string): number {
  switch (status) {
    case "down":
      return 4;
    case "loss":
      return 3;
    case "degraded":
      return 2;
    case "healthy":
      return 1;
    default:
      return 0;
  }
}

function buildHealthSummary(
  target: Target,
  cells: MatrixCell[],
  extra?: {
    cardKey?: string;
    focalProbeId?: string;
    focalProbeName?: string;
    focalProbeLocation?: string;
  }
): TargetHealthSummary {
  let worstStatus: CellStatus = "unknown";
  let worstRank = -1;
  let maxLossPct = 0;
  let maxP50Ms: number | null = null;
  let maxP95Ms: number | null = null;
  const impairedProbeIds: string[] = [];

  for (const c of cells) {
    const rank = statusSeverity(c.status);
    if (rank > worstRank) {
      worstRank = rank;
      worstStatus = (c.status as CellStatus) || "unknown";
    }
    if (c.status === "down" || c.status === "loss" || c.status === "degraded") {
      impairedProbeIds.push(c.probe_id);
    }
    if (c.loss_pct > maxLossPct) {
      maxLossPct = c.loss_pct;
    }
    if (c.p50_ms !== null && (maxP50Ms === null || c.p50_ms > maxP50Ms)) {
      maxP50Ms = c.p50_ms;
    }
    if (c.p95_ms !== null && (maxP95Ms === null || c.p95_ms > maxP95Ms)) {
      maxP95Ms = c.p95_ms;
    }
  }

  const isImpaired =
    worstStatus === "down" ||
    worstStatus === "loss" ||
    worstStatus === "degraded";
  const isPinnedVip = Boolean(target.pinned_on_tv);

  return {
    ...extra,
    target,
    worstStatus,
    maxLossPct,
    maxP50Ms,
    maxP95Ms,
    cells,
    impairedProbeIds,
    isPinnedVip,
    isImpaired,
  };
}

export function summarizeTargetHealth(
  target: Target,
  allCells: MatrixCell[]
): TargetHealthSummary {
  const cells = allCells.filter((c) => c.target_id === target.id);
  return buildHealthSummary(target, cells);
}

export function summarizeTargetForProbe(
  target: Target,
  probe: Pick<Probe, "id" | "name" | "location_label">,
  cell: MatrixCell | undefined
): TargetHealthSummary {
  return buildHealthSummary(target, cell ? [cell] : [], {
    cardKey: `${target.id}:${probe.id}`,
    focalProbeId: probe.id,
    focalProbeName: probe.name,
    focalProbeLocation: probe.location_label,
  });
}

export interface TvProbeSection {
  probeId: string;
  probeName: string;
  locationLabel: string;
  items: TargetHealthSummary[];
}

export function groupSummariesByProbe(
  items: readonly TargetHealthSummary[],
  probes: readonly Probe[] = []
): TvProbeSection[] {
  const probeMeta = new Map(probes.map((p) => [p.id, p]));
  const buckets = new Map<string, TvProbeSection>();

  for (const item of items) {
    const pid = item.focalProbeId ?? "unassigned";
    const existing = buckets.get(pid);
    if (existing) {
      existing.items.push(item);
      continue;
    }
    const p = probeMeta.get(pid);
    buckets.set(pid, {
      probeId: pid,
      probeName: item.focalProbeName ?? p?.name ?? (pid === "unassigned" ? "Unassigned" : pid),
      locationLabel: item.focalProbeLocation ?? p?.location_label ?? "",
      items: [item],
    });
  }

  const ordered: TvProbeSection[] = [];
  for (const p of probes) {
    const sec = buckets.get(p.id);
    if (sec && sec.items.length > 0) {
      ordered.push(sec);
      buckets.delete(p.id);
    }
  }
  for (const sec of buckets.values()) {
    if (sec.items.length > 0) {
      ordered.push(sec);
    }
  }
  return ordered;
}

const TARGET_GRAPH_RATIO = 7 / 3;
const GRID_GAP_PX = 10;
const CARD_CHROME_W = 18;
const CARD_CHROME_H = 86;
const MOBILE_CARD_CHROME_H = 114;
const MOBILE_BREAKPOINT_PX = 640;
const MIN_PANEL_H = 108;

export function isMobileTvStage(stageWidth: number, stageHeight: number): {
  isMobilePortrait: boolean;
  isLandscapePhone: boolean;
} {
  const safeW = Math.max(320, Math.floor(stageWidth));
  const safeH = Math.max(240, Math.floor(stageHeight));
  return {
    isMobilePortrait: safeW < MOBILE_BREAKPOINT_PX,
    isLandscapePhone: safeW >= MOBILE_BREAKPOINT_PX && safeW < 920 && safeH < 500,
  };
}

export function selectFocalProbeCell(
  cells: MatrixCell[],
  preferredProbeId?: string | null
): MatrixCell | null {
  if (cells.length === 0) return null;
  if (preferredProbeId) {
    const manual = cells.find((c) => c.probe_id === preferredProbeId);
    if (manual) return manual;
  }
  let best = cells[0];
  let bestRank = -1;
  let bestLatency = -1;
  for (const c of cells) {
    const rank = statusSeverity(c.status);
    const latency = c.p95_ms ?? c.p50_ms ?? 0;
    if (rank > bestRank || (rank === bestRank && latency > bestLatency)) {
      best = c;
      bestRank = rank;
      bestLatency = latency;
    }
  }
  return best;
}

export function resolveTvFlowMode(
  cfg: Pick<TvWallConfig, "orientation" | "layoutMode" | "flowMode">,
  stageWidth: number,
  stageHeight: number
): "slides" | "scroll" {
  const { isMobilePortrait, isLandscapePhone } = isMobileTvStage(
    stageWidth,
    stageHeight
  );
  if ((isMobilePortrait || isLandscapePhone) && cfg.layoutMode !== "single-row") {
    return "scroll";
  }
  if (cfg.flowMode === "slides" || cfg.flowMode === "scroll") {
    return cfg.flowMode;
  }
  if (cfg.layoutMode === "single-row") {
    return "slides";
  }
  const isPortrait = cfg.orientation === "portrait" || stageHeight > stageWidth * 1.15;
  if (isPortrait || cfg.layoutMode === "single-col") {
    return "scroll";
  }
  return "slides";
}

function resolveScrollPanelHeight(
  panelWidth: number,
  cols: number,
  safeW: number,
  customChartH: number,
  isLandscapePhone = false
): number {
  if (customChartH > 0) return customChartH;
  if (safeW < MOBILE_BREAKPOINT_PX) {
    // Proportional ~2:1 landscape SmokePing canvas on smartphone screens (360-430px)
    return Math.max(150, Math.min(182, Math.round(panelWidth / 2.05)));
  }
  if (isLandscapePhone) {
    return Math.max(144, Math.min(172, Math.round(panelWidth / 2.15)));
  }
  const ratio = cols === 1 && safeW >= 1000 ? 3.5 : 2.35;
  return Math.max(190, Math.min(310, Math.round(panelWidth / ratio)));
}

const MIN_PROPORTIONAL_ZOOM_RATIO = 2.0;
const MAX_PROPORTIONAL_ZOOM_RATIO = 3.25;
const MIN_READABLE_ZOOM_CARD_W = 280;

export function computeProportionalZoomSteps(input: {
  width: number;
  height: number;
  maxItems?: number;
  widthSpec?: string;
  scrollMode?: boolean;
}): TvZoomStep[] {
  const baseW = Math.max(320, Math.floor(input.width));
  const safeH = Math.max(240, Math.floor(input.height));
  const { isMobilePortrait } = isMobileTvStage(baseW, safeH);
  const safeW =
    isMobilePortrait || !input.widthSpec
      ? baseW
      : resolveEffectivePixelWidth(input.widthSpec, baseW);
  const itemLimit =
    input.maxItems && input.maxItems > 0 ? input.maxItems : undefined;

  if (input.scrollMode) {
    const rawMaxCols = Math.max(
      1,
      Math.floor((safeW + GRID_GAP_PX) / (MIN_READABLE_ZOOM_CARD_W + GRID_GAP_PX))
    );
    const maxCols = itemLimit ? Math.min(rawMaxCols, itemLimit) : rawMaxCols;
    const steps: TvZoomStep[] = [];
    for (let cols = 1; cols <= Math.max(1, maxCols); cols++) {
      const cardWidth =
        cols === 1
          ? safeW
          : Math.floor((safeW - GRID_GAP_PX * (cols - 1)) / cols);
      const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
      const landscapeCapH =
        cols === 1
          ? Math.round(panelWidth / MIN_PROPORTIONAL_ZOOM_RATIO)
          : Math.min(310, Math.round(panelWidth / TARGET_GRAPH_RATIO));
      const panelHeight = Math.max(
        MIN_PANEL_H,
        cols === 1
          ? Math.min(safeH - CARD_CHROME_H, landscapeCapH)
          : landscapeCapH
      );
      const cardHeight = panelHeight + CARD_CHROME_H;
      const rows = Math.max(1, Math.ceil((itemLimit ?? cols) / cols));
      steps.push({
        cols,
        rows,
        capacity: cols,
        cardWidth,
        cardHeight,
        panelWidth,
        panelHeight,
        aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
      });
    }
    return steps;
  }

  const maxCols = Math.max(
    1,
    Math.floor((safeW + GRID_GAP_PX) / (MIN_READABLE_ZOOM_CARD_W + GRID_GAP_PX))
  );
  const maxRows = Math.max(
    1,
    Math.floor((safeH + GRID_GAP_PX) / (MIN_PANEL_H + CARD_CHROME_H + GRID_GAP_PX))
  );

  interface ScoredStep extends TvZoomStep {
    score: number;
  }
  const candidates: ScoredStep[] = [];

  for (let cols = 1; cols <= maxCols; cols++) {
    for (let rows = 1; rows <= maxRows; rows++) {
      const capacity = cols * rows;
      if (capacity > 64) continue;
      const cardWidth =
        cols === 1
          ? safeW
          : Math.floor((safeW - GRID_GAP_PX * (cols - 1)) / cols);
      if (cols > 1 && cardWidth < MIN_READABLE_ZOOM_CARD_W) continue;
      const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);

      const maxFitCardH =
        rows === 1
          ? safeH
          : Math.floor((safeH - GRID_GAP_PX * (rows - 1)) / rows);
      const maxFitPanelH = maxFitCardH - CARD_CHROME_H;
      if (maxFitPanelH < MIN_PANEL_H) continue;

      // Enforce landscape ~7:3 rectangular plot ratio so cards never stretch vertically
      const landscapeCapH =
        cols === 1 && rows === 1
          ? Math.round(panelWidth / TARGET_GRAPH_RATIO)
          : Math.round(panelWidth / MIN_PROPORTIONAL_ZOOM_RATIO);
      const panelHeight = Math.max(
        MIN_PANEL_H,
        Math.min(maxFitPanelH, landscapeCapH)
      );
      const cardHeight = panelHeight + CARD_CHROME_H;
      const ratio = panelWidth / Math.max(1, panelHeight);
      if (
        ratio < MIN_PROPORTIONAL_ZOOM_RATIO - 0.05 ||
        ratio > MAX_PROPORTIONAL_ZOOM_RATIO
      ) {
        continue;
      }

      const heightFill =
        (rows * cardHeight + GRID_GAP_PX * (rows - 1)) / Math.max(1, safeH);
      const ratioDist = Math.abs(ratio - TARGET_GRAPH_RATIO);

      candidates.push({
        cols,
        rows,
        capacity,
        cardWidth,
        cardHeight,
        panelWidth,
        panelHeight,
        aspectRatio: Number(ratio.toFixed(2)),
        score: heightFill * 2.5 - ratioDist * 1.5,
      });
    }
  }

  if (!candidates.some((c) => c.cols === 1 && c.rows === 1)) {
    const panelWidth = Math.max(200, safeW - CARD_CHROME_W);
    const panelHeight = Math.max(
      MIN_PANEL_H,
      Math.min(
        Math.round(panelWidth / TARGET_GRAPH_RATIO),
        Math.max(MIN_PANEL_H, safeH - CARD_CHROME_H)
      )
    );
    candidates.push({
      cols: 1,
      rows: 1,
      capacity: 1,
      cardWidth: safeW,
      cardHeight: panelHeight + CARD_CHROME_H,
      panelWidth,
      panelHeight,
      aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
      score: 1,
    });
  }

  const byCapacity = new Map<number, ScoredStep>();
  for (const c of candidates) {
    const prev = byCapacity.get(c.capacity);
    if (!prev || c.score > prev.score) {
      byCapacity.set(c.capacity, c);
    }
  }

  const sorted: TvZoomStep[] = Array.from(byCapacity.values())
    .sort((a, b) => a.capacity - b.capacity)
    .map((s) => ({
      cols: s.cols,
      rows: s.rows,
      capacity: s.capacity,
      cardWidth: s.cardWidth,
      cardHeight: s.cardHeight,
      panelWidth: s.panelWidth,
      panelHeight: s.panelHeight,
      aspectRatio: s.aspectRatio,
    }));

  if (!itemLimit) return sorted;
  const trimmed: TvZoomStep[] = [];
  for (const step of sorted) {
    trimmed.push(step);
    if (step.capacity >= itemLimit) break;
  }
  return trimmed.length > 0 ? trimmed : sorted.slice(0, 1);
}

export function resolveZoomStepForTarget(
  gridZoom: number,
  steps: TvZoomStep[]
): { step: TvZoomStep; index: number } {
  if (steps.length === 0) {
    return {
      index: 0,
      step: {
        cols: 1,
        rows: 1,
        capacity: 1,
        cardWidth: 320,
        cardHeight: 240,
        panelWidth: 302,
        panelHeight: 154,
        aspectRatio: 1.96,
      },
    };
  }
  let bestIdx = 0;
  let bestDist = Number.POSITIVE_INFINITY;
  for (let i = 0; i < steps.length; i++) {
    const d = Math.abs(steps[i].capacity - gridZoom);
    if (d < bestDist) {
      bestDist = d;
      bestIdx = i;
    }
  }
  return { step: steps[bestIdx], index: bestIdx };
}

export function stepProportionalGridZoom(
  currentGridZoom: number,
  direction: -1 | 1,
  input: {
    width: number;
    height: number;
    orientation: TvOrientation;
    cardsOverride?: number;
    maxItems?: number;
    layoutMode?: LayoutPreset;
    customCols?: number;
    chartHeight?: number;
    widthSpec?: string;
    rowCardWidth?: string;
    scrollMode?: boolean;
  }
): { gridZoom: number; step: TvZoomStep } {
  const steps = computeProportionalZoomSteps({
    width: input.width,
    height: input.height,
    maxItems: input.maxItems,
    widthSpec: input.widthSpec,
    scrollMode: input.scrollMode,
  });

  let curIdx: number;
  if (currentGridZoom > 0) {
    curIdx = resolveZoomStepForTarget(currentGridZoom, steps).index;
  } else {
    const autoLayout = computeBestFitGrid({ ...input, gridZoom: 0 });
    const exactIdx = steps.findIndex(
      (s) =>
        s.cols === autoLayout.cols &&
        (input.scrollMode || s.rows === autoLayout.rows)
    );
    if (exactIdx >= 0) {
      curIdx = exactIdx;
    } else {
      const autoCap = input.scrollMode ? autoLayout.cols : autoLayout.cardsPerPage;
      if (direction < 0) {
        let smallerIdx = 0;
        for (let i = 0; i < steps.length; i++) {
          if (steps[i].capacity < autoCap) smallerIdx = i;
        }
        return { gridZoom: steps[smallerIdx].capacity, step: steps[smallerIdx] };
      }
      const largerIdx = steps.findIndex((s) => s.capacity > autoCap);
      const picked = largerIdx >= 0 ? largerIdx : steps.length - 1;
      return { gridZoom: steps[picked].capacity, step: steps[picked] };
    }
  }

  const nextIdx = Math.max(0, Math.min(steps.length - 1, curIdx + direction));
  return { gridZoom: steps[nextIdx].capacity, step: steps[nextIdx] };
}

export function computeBestFitGrid(input: {
  width: number;
  height: number;
  orientation: TvOrientation;
  cardsOverride?: number;
  maxItems?: number;
  layoutMode?: LayoutPreset;
  customCols?: number;
  chartHeight?: number;
  widthSpec?: string;
  rowCardWidth?: string;
  scrollMode?: boolean;
  gridZoom?: number;
}): TvGridLayout {
  const baseW = Math.max(320, Math.floor(input.width));
  const safeH = Math.max(240, Math.floor(input.height));
  const { isMobilePortrait, isLandscapePhone } = isMobileTvStage(baseW, safeH);
  const safeW =
    isMobilePortrait || !input.widthSpec
      ? baseW
      : resolveEffectivePixelWidth(input.widthSpec, baseW);
  const isPortrait = input.orientation === "portrait" || safeH > safeW * 1.15;
  const layoutMode: LayoutPreset = input.layoutMode ?? "auto";
  const customChartH =
    input.chartHeight && input.chartHeight > 0
      ? clampChartHeight(input.chartHeight, 0)
      : 0;
  const targetMinCardW = 360;
  const idealBalancedCardW = 440;
  const maxColsCap = isPortrait ? (safeW < 900 ? 1 : 2) : safeW >= 2400 ? 5 : 4;
  const itemLimit =
    input.maxItems && input.maxItems > 0 ? input.maxItems : undefined;

  // Non-destructive runtime mobile override: never squish desktop multi-col/slides presets onto a phone screen
  if (isMobilePortrait && layoutMode !== "single-row") {
    const cardWidth = baseW;
    const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
    const panelHeight = resolveScrollPanelHeight(panelWidth, 1, baseW, customChartH);
    const cardHeight = panelHeight + MOBILE_CARD_CHROME_H;
    const rows = Math.max(1, itemLimit ?? 1);
    return {
      cols: 1,
      rows,
      cardsPerPage: rows,
      cardWidth,
      cardHeight,
      panelWidth,
      panelHeight,
      aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
    };
  }

  // Landscape phone (e.g. 760x370 or 844x390): cap to max 2 comfortable scrollable columns
  if (isLandscapePhone && layoutMode !== "single-row") {
    const desiredCols =
      layoutMode === "single-col"
        ? 1
        : layoutMode === "cols" && input.customCols && input.customCols > 0
        ? Math.min(2, clampColumnCount(input.customCols, 2))
        : safeW >= 680
        ? 2
        : 1;
    const cols = itemLimit ? Math.min(desiredCols, itemLimit) : desiredCols;
    const cardWidth =
      cols === 1 ? safeW : Math.floor((safeW - GRID_GAP_PX * (cols - 1)) / cols);
    const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
    const panelHeight = resolveScrollPanelHeight(
      panelWidth,
      cols,
      safeW,
      customChartH,
      true
    );
    const cardHeight = panelHeight + CARD_CHROME_H;
    const rows = Math.max(1, Math.ceil((itemLimit ?? cols) / cols));
    return {
      cols,
      rows,
      cardsPerPage: rows * cols,
      cardWidth,
      cardHeight,
      panelWidth,
      panelHeight,
      aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
    };
  }

  // Ctrl+Scroll proportional graph zoom override (applies cleanly to both slides and scroll modes)
  if (input.gridZoom && input.gridZoom > 0) {
    const steps = computeProportionalZoomSteps({
      width: baseW,
      height: safeH,
      maxItems: itemLimit,
      widthSpec: input.widthSpec,
      scrollMode: input.scrollMode,
    });
    const { step } = resolveZoomStepForTarget(input.gridZoom, steps);
    return {
      cols: step.cols,
      rows: step.rows,
      cardsPerPage: input.scrollMode ? step.cols * step.rows : step.capacity,
      cardWidth: step.cardWidth,
      cardHeight: step.cardHeight,
      panelWidth: step.panelWidth,
      panelHeight: step.panelHeight,
      aspectRatio: step.aspectRatio,
    };
  }

  if (layoutMode === "single-col") {
    const cardWidth = safeW;
    const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
    if (input.scrollMode) {
      const panelHeight = resolveScrollPanelHeight(panelWidth, 1, safeW, customChartH);
      const cardHeight = panelHeight + CARD_CHROME_H;
      const rows = Math.max(1, itemLimit ?? 1);
      return {
        cols: 1,
        rows,
        cardsPerPage: rows,
        cardWidth,
        cardHeight,
        panelWidth,
        panelHeight,
        aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
      };
    }
    const idealPanelH =
      customChartH > 0
        ? customChartH
        : Math.max(150, Math.min(280, Math.round(panelWidth / 3.2)));
    const idealCardH = idealPanelH + CARD_CHROME_H;
    const rawRows =
      input.cardsOverride && input.cardsOverride > 0
        ? input.cardsOverride
        : Math.max(1, Math.floor((safeH + GRID_GAP_PX) / (idealCardH + GRID_GAP_PX)));
    const rows = itemLimit ? Math.min(rawRows, itemLimit) : Math.max(1, rawRows);
    const maxFitCardH = Math.floor((safeH - GRID_GAP_PX * (rows - 1)) / rows);
    const panelHeight = Math.max(
      MIN_PANEL_H,
      Math.min(idealPanelH, maxFitCardH - CARD_CHROME_H)
    );
    const cardHeight = panelHeight + CARD_CHROME_H;
    return {
      cols: 1,
      rows,
      cardsPerPage: rows,
      cardWidth,
      cardHeight,
      panelWidth,
      panelHeight,
      aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
    };
  }

  if (layoutMode === "single-row") {
    const parsedRowW =
      input.rowCardWidth && input.rowCardWidth !== "auto"
        ? parseWidthSpec(input.rowCardWidth, {
            allowAuto: false,
            allowFull: false,
            minPx: 280,
            maxPx: 1600,
            minPct: 20,
            maxPct: 100,
          })
        : null;

    let cols: number;
    let cardWidth: number;
    let horizontalScroll = false;

    if (input.customCols && input.customCols > 0) {
      cols = clampColumnCount(input.customCols, 2);
      if (itemLimit) cols = Math.min(cols, itemLimit);
      const naturalW = Math.floor((safeW - GRID_GAP_PX * (cols - 1)) / cols);
      if (parsedRowW) {
        const explicitW =
          parsedRowW.kind === "percent"
            ? Math.floor((safeW * parsedRowW.value) / 100) - GRID_GAP_PX
            : parsedRowW.value;
        if (cols * explicitW + GRID_GAP_PX * (cols - 1) > safeW) {
          cardWidth = Math.max(240, explicitW);
          horizontalScroll = true;
        } else {
          cardWidth = Math.max(240, Math.min(naturalW, explicitW));
        }
      } else {
        cardWidth = naturalW;
      }
    } else if (parsedRowW) {
      if (parsedRowW.kind === "percent") {
        cols = Math.max(1, Math.min(6, Math.round(100 / parsedRowW.value)));
        if (itemLimit) cols = Math.min(cols, itemLimit);
        cardWidth = Math.max(240, Math.floor((safeW * parsedRowW.value) / 100) - GRID_GAP_PX);
        horizontalScroll =
          cols * cardWidth + GRID_GAP_PX * Math.max(0, cols - 1) > safeW;
      } else {
        cardWidth = parsedRowW.value;
        const fitCols = Math.max(
          1,
          Math.floor((safeW + GRID_GAP_PX) / (cardWidth + GRID_GAP_PX))
        );
        const desiredCols = itemLimit ? Math.max(fitCols, itemLimit) : Math.max(fitCols, 1);
        cols = itemLimit ? Math.min(desiredCols, itemLimit) : fitCols;
        horizontalScroll =
          cols * cardWidth + GRID_GAP_PX * Math.max(0, cols - 1) > safeW;
      }
    } else {
      const baseAutoCols = isPortrait
        ? 1
        : safeW >= 1800
        ? 4
        : safeW >= 1150
        ? 3
        : safeW >= 720
        ? 2
        : 1;
      cols = itemLimit ? Math.min(baseAutoCols, itemLimit) : baseAutoCols;
      cardWidth = Math.floor((safeW - GRID_GAP_PX * (cols - 1)) / cols);
    }

    const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
    const maxRowPanelH = Math.max(MIN_PANEL_H, safeH - CARD_CHROME_H);
    const panelHeight =
      customChartH > 0
        ? Math.max(MIN_PANEL_H, Math.min(customChartH, maxRowPanelH))
        : maxRowPanelH;
    const cardHeight = panelHeight + CARD_CHROME_H;
    return {
      cols,
      rows: 1,
      cardsPerPage: horizontalScroll ? Math.max(cols, itemLimit ?? 24) : cols,
      cardWidth,
      cardHeight,
      panelWidth,
      panelHeight,
      aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
      horizontalScroll,
    };
  }

  if (layoutMode === "cols") {
    const cols = clampColumnCount(
      input.customCols,
      isPortrait && safeW < 900 ? 1 : 2
    );
    const cardWidth =
      cols === 1
        ? safeW
        : Math.floor((safeW - GRID_GAP_PX * (cols - 1)) / cols);
    const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
    if (input.scrollMode) {
      const panelHeight = resolveScrollPanelHeight(
        panelWidth,
        cols,
        safeW,
        customChartH
      );
      const cardHeight = panelHeight + CARD_CHROME_H;
      const rows = Math.max(1, Math.ceil((itemLimit ?? cols) / cols));
      return {
        cols,
        rows,
        cardsPerPage: rows * cols,
        cardWidth,
        cardHeight,
        panelWidth,
        panelHeight,
        aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
      };
    }

    const targetCount =
      input.cardsOverride && input.cardsOverride > 0
        ? itemLimit
          ? Math.min(input.cardsOverride, itemLimit)
          : input.cardsOverride
        : 0;
    const idealPanelH =
      customChartH > 0
        ? customChartH
        : Math.round(panelWidth / (cols === 1 ? 3.2 : TARGET_GRAPH_RATIO));
    const idealCardH = idealPanelH + CARD_CHROME_H;
    let rows =
      targetCount > 0
        ? Math.max(1, Math.ceil(targetCount / cols))
        : Math.max(1, Math.floor((safeH + GRID_GAP_PX) / (idealCardH + GRID_GAP_PX)));
    if (itemLimit && targetCount === 0) {
      rows = Math.min(rows, Math.max(1, Math.ceil(itemLimit / cols)));
    }
    const maxFitCardH = Math.floor((safeH - GRID_GAP_PX * (rows - 1)) / rows);
    const panelHeight = Math.max(
      MIN_PANEL_H,
      Math.min(idealPanelH, maxFitCardH - CARD_CHROME_H)
    );
    const cardHeight = panelHeight + CARD_CHROME_H;
    return {
      cols,
      rows,
      cardsPerPage:
        input.cardsOverride && input.cardsOverride > 0
          ? input.cardsOverride
          : cols * rows,
      cardWidth,
      cardHeight,
      panelWidth,
      panelHeight,
      aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
    };
  }

  if (input.scrollMode) {
    const autoCols = isPortrait
      ? safeW < 900
        ? 1
        : 2
      : safeW >= 1400
      ? 3
      : safeW >= 760
      ? 2
      : 1;
    const cols = itemLimit ? Math.min(autoCols, itemLimit) : autoCols;
    const cardWidth =
      cols === 1
        ? safeW
        : Math.floor((safeW - GRID_GAP_PX * (cols - 1)) / cols);
    const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
    const panelHeight = resolveScrollPanelHeight(
      panelWidth,
      cols,
      safeW,
      customChartH
    );
    const cardHeight = panelHeight + CARD_CHROME_H;
    const rows = Math.max(1, Math.ceil((itemLimit ?? cols) / cols));
    return {
      cols,
      rows,
      cardsPerPage: rows * cols,
      cardWidth,
      cardHeight,
      panelWidth,
      panelHeight,
      aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
    };
  }

  if (input.cardsOverride && input.cardsOverride > 0) {
    const targetCount = itemLimit
      ? Math.min(input.cardsOverride, itemLimit)
      : input.cardsOverride;
    let chosen: TvGridLayout | null = null;
    let bestCost = Number.POSITIVE_INFINITY;

    const maxTryCols = Math.min(
      Math.max(1, targetCount),
      maxColsCap
    );
    for (let cols = 1; cols <= maxTryCols; cols++) {
      const rows = Math.max(1, Math.ceil(targetCount / cols));
      const rawCardW = (safeW - GRID_GAP_PX * (cols - 1)) / cols;
      const cardWidth = cols === 1 ? safeW : Math.floor(rawCardW);
      const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
      const idealPanelH =
        customChartH > 0
          ? customChartH
          : Math.round(panelWidth / TARGET_GRAPH_RATIO);
      const maxFitCardH = Math.floor(
        (safeH - GRID_GAP_PX * (rows - 1)) / rows
      );
      const maxFitPanelH = Math.max(MIN_PANEL_H, maxFitCardH - CARD_CHROME_H);
      const panelHeight = Math.min(idealPanelH, maxFitPanelH);
      const cardHeight = panelHeight + CARD_CHROME_H;
      const aspectRatio = panelWidth / Math.max(1, panelHeight);

      const overflowPenalty = rows * cardHeight + GRID_GAP_PX * (rows - 1) > safeH ? 50 : 0;
      const narrowPenalty = cardWidth < targetMinCardW && cols > 1 ? 12 : 0;
      const ratioPenalty = Math.abs(aspectRatio - TARGET_GRAPH_RATIO) * 8;
      const emptySlots = cols * rows - targetCount;
      const cost =
        overflowPenalty +
        narrowPenalty +
        ratioPenalty +
        emptySlots * 0.6 +
        Math.abs(cardWidth - idealBalancedCardW) / 450;

      if (cost < bestCost) {
        bestCost = cost;
        chosen = {
          cols,
          rows,
          cardsPerPage: input.cardsOverride,
          cardWidth,
          cardHeight,
          panelWidth,
          panelHeight,
          aspectRatio: Number(aspectRatio.toFixed(2)),
        };
      }
    }
    if (chosen) return chosen;
  }

  // Auto Best-Fit: pick (cols x rows) that keeps ~7:3 graph panels in the balanced width band
  let bestAuto: TvGridLayout | null = null;
  let bestScore = Number.NEGATIVE_INFINITY;

  const upperCols = itemLimit ? Math.min(maxColsCap, itemLimit) : maxColsCap;
  for (let cols = 1; cols <= upperCols; cols++) {
    const rawCardW = (safeW - GRID_GAP_PX * (cols - 1)) / cols;
    if (cols > 1 && rawCardW < targetMinCardW) {
      continue;
    }
    const cardWidth = cols === 1 ? safeW : Math.floor(rawCardW);
    const panelWidth = Math.max(200, cardWidth - CARD_CHROME_W);
    const idealPanelH =
      customChartH > 0
        ? customChartH
        : Math.round(panelWidth / TARGET_GRAPH_RATIO);
    const idealCardH = idealPanelH + CARD_CHROME_H;

    let rows = Math.max(
      1,
      Math.floor((safeH + GRID_GAP_PX) / (idealCardH + GRID_GAP_PX))
    );
    let panelHeight = idealPanelH;

    // On ultra-short screens (e.g. 1024x600), gently allow 2 rows of slightly wider strips
    // instead of wasting nearly half the screen on a single row.
    if (
      customChartH === 0 &&
      rows === 1 &&
      safeH >= 470 &&
      cols >= 2 &&
      (!itemLimit || itemLimit > cols)
    ) {
      const twoRowCardH = Math.floor((safeH - GRID_GAP_PX) / 2);
      const twoRowPanelH = twoRowCardH - CARD_CHROME_H;
      if (twoRowPanelH >= 145 && panelWidth / twoRowPanelH <= 3.1) {
        rows = 2;
        panelHeight = twoRowPanelH;
      }
    }

    if (itemLimit) {
      rows = Math.min(rows, Math.max(1, Math.ceil(itemLimit / cols)));
    }

    const maxFitCardH = Math.floor((safeH - GRID_GAP_PX * (rows - 1)) / rows);
    panelHeight = Math.max(MIN_PANEL_H, Math.min(panelHeight, maxFitCardH - CARD_CHROME_H));
    const cardHeight = panelHeight + CARD_CHROME_H;
    const cardsPerPage = cols * rows;
    const aspectRatio = panelWidth / Math.max(1, panelHeight);

    const usedW = cols * cardWidth + GRID_GAP_PX * (cols - 1);
    const usedH = rows * cardHeight + GRID_GAP_PX * (rows - 1);
    const areaFill = (usedW * usedH) / (safeW * safeH);
    const widthSweetSpot =
      cardWidth >= 360 && cardWidth <= 510
        ? 1.5
        : -Math.abs(cardWidth - idealBalancedCardW) / 300;
    const ratioFit = -Math.abs(aspectRatio - TARGET_GRAPH_RATIO) * 2.5;
    const score =
      areaFill * 4 +
      widthSweetSpot +
      ratioFit +
      Math.min(cardsPerPage, 16) * 0.12;

    if (score > bestScore) {
      bestScore = score;
      bestAuto = {
        cols,
        rows,
        cardsPerPage,
        cardWidth,
        cardHeight,
        panelWidth,
        panelHeight,
        aspectRatio: Number(aspectRatio.toFixed(2)),
      };
    }
  }

  if (bestAuto) return bestAuto;

  // Ultra-narrow fallback (< 720px)
  const panelWidth = Math.max(200, safeW - CARD_CHROME_W);
  const panelHeight = Math.max(
    MIN_PANEL_H,
    Math.min(
      customChartH > 0 ? customChartH : Math.round(panelWidth / TARGET_GRAPH_RATIO),
      safeH - CARD_CHROME_H
    )
  );
  return {
    cols: 1,
    rows: 1,
    cardsPerPage: 1,
    cardWidth: safeW,
    cardHeight: panelHeight + CARD_CHROME_H,
    panelWidth,
    panelHeight,
    aspectRatio: Number((panelWidth / Math.max(1, panelHeight)).toFixed(2)),
  };
}

export function partitionTargetsForTv(
  targets: Target[],
  cells: MatrixCell[],
  cfg: Pick<TvWallConfig, "groups" | "cardsPerPage"> &
    Partial<
      Pick<
        TvWallConfig,
        | "protocols"
        | "ipVersion"
        | "splitByProtocol"
        | "probes"
        | "probeDisplayMode"
        | "groupByProbe"
        | "spotlightMode"
        | "gridZoom"
      >
    >,
  effectiveCardsPerPage?: number,
  probes: readonly Probe[] = []
): {
  allSummaries: TargetHealthSummary[];
  pinnedAlerts: TargetHealthSummary[];
  highlightItems: TargetHealthSummary[];
  pages: TargetHealthSummary[][];
  slides: TvPageSlide[];
  highlightSlideIdx: number | null;
  totalFiltered: number;
} {
  const groupSet = new Set(cfg.groups);
  const includeUngrouped = groupSet.has(UNGROUPED_GROUP_TOKEN);
  const protocols = cfg.protocols ?? [];
  const ipVersion = cfg.ipVersion ?? "all";
  const selectedProbes = new Set(cfg.probes ?? []);
  const probeDisplayMode: TvProbeDisplayMode = cfg.probeDisplayMode ?? "per-probe";
  const groupByProbe = Boolean(cfg.groupByProbe) && probeDisplayMode === "per-probe";
  const spotlightMode: TvSpotlightMode = cfg.spotlightMode ?? "off";

  const filtered = targets.filter((t) => {
    if (!t.enabled) return false;
    if (groupSet.size > 0) {
      if (!t.group_id) {
        if (!includeUngrouped) return false;
      } else if (!groupSet.has(t.group_id)) {
        return false;
      }
    }
    return matchesProtocolAndIpFilter(t, protocols, ipVersion);
  });

  const cellIndex = new Map<string, MatrixCell>();
  for (const c of cells) {
    cellIndex.set(`${c.target_id}:${c.probe_id}`, c);
  }
  const probeMetaMap = new Map(probes.map((p) => [p.id, p]));

  const summaries: TargetHealthSummary[] = [];
  if (probeDisplayMode === "per-probe") {
    for (const t of filtered) {
      if (probes.length > 0) {
        const assignedSet = new Set(t.probe_ids ?? []);
        const targetProbes = probes.filter(
          (p) =>
            (t.assign_all_probes || assignedSet.has(p.id)) &&
            (selectedProbes.size === 0 || selectedProbes.has(p.id))
        );
        for (const p of targetProbes) {
          summaries.push(
            summarizeTargetForProbe(t, p, cellIndex.get(`${t.id}:${p.id}`))
          );
        }
      } else {
        const tCells = cells.filter(
          (c) =>
            c.target_id === t.id &&
            (selectedProbes.size === 0 || selectedProbes.has(c.probe_id))
        );
        if (tCells.length > 0) {
          const seenPids = new Set<string>();
          for (const c of tCells) {
            if (seenPids.has(c.probe_id)) continue;
            seenPids.add(c.probe_id);
            const knownProbe = probeMetaMap.get(c.probe_id);
            summaries.push(
              summarizeTargetForProbe(
                t,
                knownProbe ?? {
                  id: c.probe_id,
                  name: c.probe_id,
                  location_label: "",
                },
                c
              )
            );
          }
        } else if (selectedProbes.size === 0) {
          summaries.push(summarizeTargetHealth(t, cells));
        }
      }
    }
  } else {
    for (const t of filtered) {
      if (selectedProbes.size > 0) {
        if (probes.length > 0) {
          const assignedSet = new Set(t.probe_ids ?? []);
          const hasMatchingProbe = probes.some(
            (p) =>
              selectedProbes.has(p.id) &&
              (t.assign_all_probes || assignedSet.has(p.id))
          );
          if (!hasMatchingProbe) continue;
        }
        const matchingCells = cells.filter(
          (c) => c.target_id === t.id && selectedProbes.has(c.probe_id)
        );
        if (probes.length === 0 && matchingCells.length === 0) continue;
        summaries.push(buildHealthSummary(t, matchingCells));
      } else {
        summaries.push(summarizeTargetHealth(t, cells));
      }
    }
  }

  const pinnedAlerts = summaries
    .filter((s) => s.isImpaired)
    .sort((a, b) => {
      const rankDiff = statusSeverity(b.worstStatus) - statusSeverity(a.worstStatus);
      if (rankDiff !== 0) return rankDiff;
      if (b.maxLossPct !== a.maxLossPct) return b.maxLossPct - a.maxLossPct;
      return (b.maxP95Ms ?? 0) - (a.maxP95Ms ?? 0);
    });

  const highlightItems =
    spotlightMode === "off"
      ? []
      : summaries
          .filter((s) => {
            const isLossOrDown =
              s.worstStatus === "down" || s.worstStatus === "loss";
            if (!isLossOrDown) return false;
            return spotlightMode === "vip" ? s.isPinnedVip : true;
          })
          .sort((a, b) => {
            const rankDiff = statusSeverity(b.worstStatus) - statusSeverity(a.worstStatus);
            if (rankDiff !== 0) return rankDiff;
            if (a.isPinnedVip !== b.isPinnedVip) return a.isPinnedVip ? -1 : 1;
            if (b.maxLossPct !== a.maxLossPct) return b.maxLossPct - a.maxLossPct;
            return (b.maxP95Ms ?? 0) - (a.maxP95Ms ?? 0);
          });

  // Regular grid pages follow zoom override, fixed cards override, or dynamically computed Best Fit size
  const zoomOverride = cfg.gridZoom ?? 0;
  const resolvedCount =
    zoomOverride > 0 && effectiveCardsPerPage && effectiveCardsPerPage > 0
      ? effectiveCardsPerPage
      : cfg.cardsPerPage > 0
      ? cfg.cardsPerPage
      : effectiveCardsPerPage ?? 12;
  const pageSize = Math.max(1, resolvedCount);
  const pages: TargetHealthSummary[][] = [];
  const slides: TvPageSlide[] = [];

  if (groupByProbe && summaries.length > 0) {
    const sections = groupSummariesByProbe(summaries, probes);
    for (const sec of sections) {
      const secPages: TargetHealthSummary[][] = [];
      for (let i = 0; i < sec.items.length; i += pageSize) {
        const chunk = sec.items.slice(i, i + pageSize);
        secPages.push(chunk);
        pages.push(chunk);
      }
      secPages.forEach((chunk, idx) => {
        slides.push({
          kind: "grid",
          label: `${sec.probeName} ${idx + 1}/${secPages.length}`,
          items: chunk,
        });
      });
    }
  } else if (cfg.splitByProtocol && summaries.length > 0) {
    const sections = groupItemsByProtocol(summaries, (s) => s.target);
    for (const sec of sections) {
      const secPages: TargetHealthSummary[][] = [];
      for (let i = 0; i < sec.items.length; i += pageSize) {
        const chunk = sec.items.slice(i, i + pageSize);
        secPages.push(chunk);
        pages.push(chunk);
      }
      secPages.forEach((chunk, idx) => {
        slides.push({
          kind: "grid",
          label: `${sec.family.slideTitle} ${idx + 1}/${secPages.length}`,
          items: chunk,
        });
      });
    }
  } else {
    for (let i = 0; i < summaries.length; i += pageSize) {
      pages.push(summaries.slice(i, i + pageSize));
    }
    if (pages.length === 0) {
      pages.push([]);
    }
    pages.forEach((p, idx) => {
      slides.push({
        kind: "grid",
        label: `GRID ${idx + 1}/${pages.length}`,
        items: p,
      });
    });
  }

  let highlightSlideIdx: number | null = null;
  if (highlightItems.length > 0) {
    highlightSlideIdx = slides.length;
    const spotlightCap =
      (cfg.gridZoom ?? 0) > 0 && effectiveCardsPerPage && effectiveCardsPerPage > 0
        ? Math.max(1, Math.min(pageSize, 12))
        : Math.max(4, Math.min(pageSize, 12));
    slides.push({
      kind: "highlight",
      label: `SPOTLIGHT (${highlightItems.length})`,
      items: highlightItems.slice(0, spotlightCap),
    });
  }

  return {
    allSummaries: summaries,
    pinnedAlerts,
    highlightItems,
    pages,
    slides,
    highlightSlideIdx,
    totalFiltered: summaries.length,
  };
}
