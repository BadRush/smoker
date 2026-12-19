import { beforeEach, describe, expect, it } from "vitest";
import {
  computeBestFitGrid,
  computeProportionalZoomSteps,
  formatCustomWindowShort,
  loadTvConfigFromStorage,
  parseCustomWindowFromSearch,
  parseTvConfig,
  partitionTargetsForTv,
  resolveTvFlowMode,
  saveTvConfigToStorage,
  selectFocalProbeCell,
  serializeTvConfig,
  stepProportionalGridZoom,
  UNGROUPED_GROUP_TOKEN,
} from "./tv-config";
import type { MatrixCell, Target } from "./api";

function makeTarget(
  id: string,
  name: string,
  groupId: string | null = null,
  pinnedOnTv = false,
  probeType: Target["probe_type"] = "icmp",
  host = "1.1.1.1"
): Target {
  return {
    id,
    group_id: groupId,
    name,
    host,
    probe_type: probeType,
    port_or_path: "",
    interval_sec: 1,
    timeout_ms: 1000,
    enabled: true,
    auto_mtr_on_loss: true,
    mtr_loss_threshold: 3,
    pinned_on_tv: pinnedOnTv,
    latency_warn_ms: 0,
    probe_latency_overrides: {},
    assign_all_probes: true,
    probe_ids: [],
    created_at: "2026-11-15T00:00:00Z",
    updated_at: "2026-11-15T00:00:00Z",
  };
}

function makeCell(
  targetId: string,
  status: MatrixCell["status"],
  lossPct = 0,
  p50: number | null = 10
): MatrixCell {
  return {
    target_id: targetId,
    probe_id: "p1",
    p50_ms: p50,
    p95_ms: p50 !== null ? p50 + 5 : null,
    jitter_ms: 1,
    loss_pct: lossPct,
    sample_count: 10,
    status,
    sparkline: [],
  };
}

describe("tv-config helpers", () => {
  beforeEach(() => {
    window.localStorage.clear();
  });

  it("parses and serializes URL query parameters cleanly", () => {
    const cfg = parseTvConfig(
      "?orientation=portrait&groups=g1,g2&rotate=30&cards=8&range=6h&sound=1"
    );
    expect(cfg).toEqual({
      orientation: "portrait",
      groups: ["g1", "g2"],
      probes: [],
      probeDisplayMode: "per-probe",
      groupByProbe: false,
      spotlightMode: "off",
      autoSwitchSpotlight: false,
      protocols: [],
      ipVersion: "all",
      splitByProtocol: false,
      rotateSec: 30,
      cardsPerPage: 8,
      range: "6h",
      sound: true,
      layoutMode: "auto",
      customCols: 0,
      flowMode: "auto",
      widthSpec: "full",
      rowCardWidth: "auto",
      chartHeight: 0,
      gridZoom: 0,
    });

    const qs = serializeTvConfig(cfg);
    expect(qs).toBe(
      "orientation=portrait&groups=g1%2Cg2&rotate=30&cards=8&range=6h&sound=1"
    );

    const probeCfg = parseTvConfig("?probes=p1,p2&probeMode=per-target&groupProbe=1");
    expect(probeCfg.probes).toEqual(["p1", "p2"]);
    expect(probeCfg.probeDisplayMode).toBe("per-target");
    expect(probeCfg.groupByProbe).toBe(true);
    const probeQs = serializeTvConfig(probeCfg);
    expect(probeQs).toContain("probes=p1%2Cp2");
    expect(probeQs).toContain("probeMode=per-target");
    expect(probeQs).toContain("groupProbe=1");

    const spotlightCfg = parseTvConfig("?spotlight=vip&autoSwitch=1");
    expect(spotlightCfg.spotlightMode).toBe("vip");
    expect(spotlightCfg.autoSwitchSpotlight).toBe(true);
    expect(serializeTvConfig(spotlightCfg)).toContain("spotlight=vip");
    expect(serializeTvConfig(spotlightCfg)).toContain("autoSwitch=1");

    // autoSwitch cannot stay enabled when spotlight=off
    const offCfg = parseTvConfig("?spotlight=off&autoSwitch=1");
    expect(offCfg.spotlightMode).toBe("off");
    expect(offCfg.autoSwitchSpotlight).toBe(false);

    const layoutCfg = parseTvConfig(
      "?layout=single-row&cols=3&flow=slides&width=960px&rowW=480px&chartH=260"
    );
    expect(layoutCfg.layoutMode).toBe("single-row");
    expect(layoutCfg.customCols).toBe(3);
    expect(layoutCfg.flowMode).toBe("slides");
    expect(layoutCfg.widthSpec).toBe("960px");
    expect(layoutCfg.rowCardWidth).toBe("480px");
    expect(layoutCfg.chartHeight).toBe(260);
    const layoutQs = serializeTvConfig(layoutCfg);
    expect(layoutQs).toContain("layout=single-row");
    expect(layoutQs).toContain("cols=3");
    expect(layoutQs).toContain("flow=slides");
    expect(layoutQs).toContain("width=960px");
    expect(layoutQs).toContain("rowW=480px");
    expect(layoutQs).toContain("chartH=260");

    saveTvConfigToStorage(layoutCfg);
    expect(loadTvConfigFromStorage()).toEqual(layoutCfg);

    const protoCfg = parseTvConfig(
      "?groups=ungrouped,g-custom&protocols=icmp,dns&ip=ipv6&split=protocol"
    );
    expect(protoCfg.groups).toEqual(["ungrouped", "g-custom"]);
    expect(protoCfg.protocols).toEqual(["icmp", "dns"]);
    expect(protoCfg.ipVersion).toBe("ipv6");
    expect(protoCfg.splitByProtocol).toBe(true);
    expect(serializeTvConfig(protoCfg)).toContain("protocols=icmp%2Cdns");
    expect(serializeTvConfig(protoCfg)).toContain("ip=ipv6");
    expect(serializeTvConfig(protoCfg)).toContain("split=protocol");
  });

  it("falls back to safe defaults on invalid query values and keeps rotation static by default", () => {
    const fresh = parseTvConfig("");
    expect(fresh.rotateSec).toBe(0);

    const cfg = parseTvConfig("?orientation=weird&rotate=999&cards=3&range=99y");
    expect(cfg.orientation).toBe("landscape");
    expect(cfg.rotateSec).toBe(0);
    expect(cfg.cardsPerPage).toBe(0);
    expect(cfg.range).toBe("3h");
    expect(cfg.sound).toBe(false);
    expect(serializeTvConfig(cfg)).toContain("cards=auto");
    expect(serializeTvConfig(cfg)).toContain("rotate=0");

    const autoParsed = parseTvConfig("?cards=auto");
    expect(autoParsed.cardsPerPage).toBe(0);
  });

  it("computes balanced ~7:3 best-fit grids across 1024x768, 1024x600, 1920x1080, and portrait", () => {
    const xga = computeBestFitGrid({
      width: 1004,
      height: 676,
      orientation: "landscape",
    });
    expect(xga.cols).toBe(2);
    expect(xga.rows).toBe(2);
    expect(xga.cardsPerPage).toBe(4);
    expect(xga.aspectRatio).toBeGreaterThanOrEqual(2.0);
    expect(xga.aspectRatio).toBeLessThanOrEqual(2.7);
    expect(xga.rows * xga.cardHeight + 10 * (xga.rows - 1)).toBeLessThanOrEqual(676);

    const netbook1024 = computeBestFitGrid({
      width: 1004,
      height: 508,
      orientation: "landscape",
    });
    expect(netbook1024.cols).toBe(2);
    expect(netbook1024.rows).toBe(2);
    expect(netbook1024.cardsPerPage).toBe(4);
    expect(netbook1024.rows * netbook1024.cardHeight + 10).toBeLessThanOrEqual(508);

    const fhd = computeBestFitGrid({
      width: 1900,
      height: 988,
      orientation: "landscape",
    });
    expect(fhd.cols).toBe(4);
    expect(fhd.rows).toBe(3);
    expect(fhd.cardsPerPage).toBe(12);
    expect(fhd.aspectRatio).toBeGreaterThanOrEqual(2.1);
    expect(fhd.aspectRatio).toBeLessThanOrEqual(2.6);
    expect(fhd.rows * fhd.cardHeight + 10 * (fhd.rows - 1)).toBeLessThanOrEqual(988);

    const portrait = computeBestFitGrid({
      width: 1060,
      height: 1828,
      orientation: "portrait",
    });
    expect(portrait.cols).toBe(2);
    expect(portrait.rows).toBeGreaterThanOrEqual(5);
    expect(portrait.aspectRatio).toBeGreaterThanOrEqual(2.0);
    expect(portrait.aspectRatio).toBeLessThanOrEqual(2.6);

    const manualSix = computeBestFitGrid({
      width: 1900,
      height: 988,
      orientation: "landscape",
      cardsOverride: 6,
    });
    expect(manualSix.cols).toBe(3);
    expect(manualSix.rows).toBe(2);
    expect(manualSix.cardsPerPage).toBe(6);
    expect(manualSix.aspectRatio).toBeGreaterThanOrEqual(2.1);
    expect(manualSix.aspectRatio).toBeLessThanOrEqual(2.6);

    // Narrow portrait (<900px) uses 1 column cleanly downwards; wider portrait allows 2 cols
    const narrowPortrait = computeBestFitGrid({
      width: 720,
      height: 1200,
      orientation: "portrait",
      scrollMode: true,
    });
    expect(narrowPortrait.cols).toBe(1);
    expect(narrowPortrait.cardWidth).toBe(720);
    expect(narrowPortrait.panelHeight).toBeGreaterThanOrEqual(190);

    // Single-col full removes 1120px cap and spans entire effective stage width
    const fullSingleCol = computeBestFitGrid({
      width: 1900,
      height: 988,
      orientation: "landscape",
      layoutMode: "single-col",
      scrollMode: true,
    });
    expect(fullSingleCol.cols).toBe(1);
    expect(fullSingleCol.cardWidth).toBe(1900);
    expect(fullSingleCol.panelHeight).toBeGreaterThanOrEqual(200);

    // Single-row landscape forces 1 horizontal row with full height utilization
    const singleRow = computeBestFitGrid({
      width: 1280,
      height: 640,
      orientation: "landscape",
      layoutMode: "single-row",
      customCols: 2,
    });
    expect(singleRow.rows).toBe(1);
    expect(singleRow.cols).toBe(2);
    expect(singleRow.panelHeight).toBeGreaterThan(300);

    // Explicit rowCardWidth triggers horizontalScroll when exceeding container width
    const singleRowScroll = computeBestFitGrid({
      width: 1000,
      height: 600,
      orientation: "landscape",
      layoutMode: "single-row",
      rowCardWidth: "480px",
      maxItems: 5,
    });
    expect(singleRowScroll.rows).toBe(1);
    expect(singleRowScroll.cardWidth).toBe(480);
    expect(singleRowScroll.horizontalScroll).toBe(true);

    // Custom widthSpec + chartHeight constraints
    const customBox = computeBestFitGrid({
      width: 1900,
      height: 988,
      orientation: "landscape",
      layoutMode: "single-col",
      widthSpec: "960px",
      chartHeight: 280,
      scrollMode: true,
    });
    expect(customBox.cols).toBe(1);
    expect(customBox.cardWidth).toBe(960);
    expect(customBox.panelHeight).toBe(280);
  });

  it("resolves flow mode automatically from orientation and layout preset", () => {
    expect(
      resolveTvFlowMode(
        { orientation: "landscape", layoutMode: "auto", flowMode: "auto" },
        1280,
        720
      )
    ).toBe("slides");
    expect(
      resolveTvFlowMode(
        { orientation: "portrait", layoutMode: "auto", flowMode: "auto" },
        720,
        1280
      )
    ).toBe("scroll");
    expect(
      resolveTvFlowMode(
        { orientation: "landscape", layoutMode: "single-col", flowMode: "auto" },
        1280,
        720
      )
    ).toBe("scroll");
    expect(
      resolveTvFlowMode(
        { orientation: "landscape", layoutMode: "single-row", flowMode: "auto" },
        1280,
        720
      )
    ).toBe("slides");
    expect(
      resolveTvFlowMode(
        { orientation: "portrait", layoutMode: "single-col", flowMode: "slides" },
        720,
        1280
      )
    ).toBe("slides");
  });

  it("selects worst impaired probe or preferred probe cleanly", () => {
    const c1 = makeCell("t1", "healthy", 0, 12);
    c1.probe_id = "p-jkt";
    const c2 = makeCell("t1", "degraded", 0, 120);
    c2.probe_id = "p-sg";
    const c3 = makeCell("t1", "loss", 20, 45);
    c3.probe_id = "p-tyo";

    expect(selectFocalProbeCell([c1, c2, c3])?.probe_id).toBe("p-tyo");
    expect(selectFocalProbeCell([c1, c2, c3], "p-jkt")?.probe_id).toBe("p-jkt");
  });

  it("pins down/loss/degraded targets in severity order and paginates cards", () => {
    const targets = [
      makeTarget("t1", "Healthy DNS", "g1"),
      makeTarget("t2", "Degraded Edge", "g1"),
      makeTarget("t3", "Down Core", "g1"),
      makeTarget("t4", "Lossy Link", "g2"),
    ];
    const cells = [
      makeCell("t1", "healthy", 0, 8),
      makeCell("t2", "degraded", 0, 180),
      makeCell("t3", "down", 100, null),
      makeCell("t4", "loss", 25, 40),
    ];

    // Default spotlightMode="off" keeps pinnedAlerts for header count but omits SPOTLIGHT slide
    const offRes = partitionTargetsForTv(targets, cells, {
      groups: [],
      cardsPerPage: 2,
    });
    expect(offRes.pinnedAlerts.map((a) => a.target.id)).toEqual(["t3", "t4", "t2"]);
    expect(offRes.highlightItems).toEqual([]);
    expect(offRes.highlightSlideIdx).toBeNull();
    expect(offRes.slides.length).toBe(2);

    // spotlightMode="all" creates dedicated SPOTLIGHT slide with down/loss hosts only (ignores degraded/yellow)
    const res = partitionTargetsForTv(targets, cells, {
      groups: [],
      cardsPerPage: 2,
      spotlightMode: "all",
    });

    expect(res.pinnedAlerts.map((a) => a.target.id)).toEqual(["t3", "t4", "t2"]);
    expect(res.highlightItems.map((h) => h.target.id)).toEqual(["t3", "t4"]);
    expect(res.pages.length).toBe(2);
    expect(res.pages[0].length).toBe(2);
    expect(res.pages[1].length).toBe(2);
    expect(res.slides.length).toBe(3); // 2 regular grid slides + 1 highlight slide
    expect(res.slides[0].kind).toBe("grid");
    expect(res.slides[2].kind).toBe("highlight");
    expect(res.highlightSlideIdx).toBe(2);

    const g1Only = partitionTargetsForTv(targets, cells, {
      groups: ["g1"],
      cardsPerPage: 4,
    });
    expect(g1Only.totalFiltered).toBe(3);
    expect(g1Only.pinnedAlerts.map((a) => a.target.id)).toEqual(["t3", "t2"]);
  });

  it("includes only VIP pinned targets that are down/loss on the highlight slide when spotlightMode is 'vip'", () => {
    const targets = [
      makeTarget("t1", "VIP Healthy DNS", "g1", true),
      makeTarget("t2", "VIP Degraded Edge", "g1", true),
      makeTarget("t3", "VIP Lossy Transit", "g1", true),
      makeTarget("t4", "Regular Host Down", "g1", false),
    ];
    const cells = [
      makeCell("t1", "healthy", 0, 8),
      makeCell("t2", "degraded", 0, 180),
      makeCell("t3", "loss", 20, 45),
      makeCell("t4", "down", 100, null),
    ];
    const res = partitionTargetsForTv(targets, cells, {
      groups: [],
      cardsPerPage: 6,
      spotlightMode: "vip",
    });
    // pinnedAlerts tracks all anomalies (down, loss, degraded) for manual inspection
    expect(res.pinnedAlerts.map((a) => a.target.id)).toEqual(["t4", "t3", "t2"]);
    // highlightItems in 'vip' mode only includes VIP targets that are down or loss
    expect(res.highlightItems.map((h) => h.target.id)).toEqual(["t3"]);
    expect(res.slides[0].kind).toBe("grid");
    expect(res.slides[1].kind).toBe("highlight");
    expect(res.highlightSlideIdx).toBe(1);

    // When all VIP targets are healthy or only degraded (yellow), no Spotlight slide is created
    const healthyVipRes = partitionTargetsForTv(
      [targets[0], targets[1], targets[3]],
      [cells[0], cells[1], cells[3]],
      {
        groups: [],
        cardsPerPage: 6,
        spotlightMode: "vip",
      }
    );
    expect(healthyVipRes.highlightItems).toEqual([]);
    expect(healthyVipRes.highlightSlideIdx).toBeNull();
    expect(healthyVipRes.slides.length).toBe(1);
  });

  it("supports ungrouped targets, protocol focus filtering, and separate protocol slides", () => {
    const targets = [
      makeTarget("t-ungrouped", "Custom Cloudflare", null, false, "icmp", "1.1.1.1"),
      makeTarget("t-icmp6", "Google DNSv6", "g-v6", false, "icmp6", "2001:4860:4860::8888"),
      makeTarget("t-dns1", "CF Query", "g-dns", false, "dns", "1.1.1.1"),
      makeTarget("t-dns2", "Google Query", "g-dns", false, "dns", "8.8.8.8"),
      makeTarget("t-http", "Cloudflare Edge", "g-apps", false, "http", "https://1.1.1.1/cdn-cgi/trace"),
    ];
    const cells = targets.map((t) => makeCell(t.id, "healthy", 0, 10));

    // Selecting "ungrouped" includes targets where group_id === null
    const ungroupedOnly = partitionTargetsForTv(targets, cells, {
      groups: [UNGROUPED_GROUP_TOKEN],
      cardsPerPage: 4,
    });
    expect(ungroupedOnly.totalFiltered).toBe(1);
    expect(ungroupedOnly.slides[0].items.map((it) => it.target.id)).toEqual(["t-ungrouped"]);

    // Filtering by protocol family ("dns") + IPv4 keeps only DNS v4 queries
    const dnsOnly = partitionTargetsForTv(targets, cells, {
      groups: [],
      protocols: ["dns"],
      ipVersion: "ipv4",
      cardsPerPage: 4,
    });
    expect(dnsOnly.totalFiltered).toBe(2);
    expect(dnsOnly.slides[0].items.map((it) => it.target.id)).toEqual(["t-dns1", "t-dns2"]);

    // Splitting slides by protocol separates ICMP, DNS Query, and HTTP onto distinct slides
    const splitRes = partitionTargetsForTv(targets, cells, {
      groups: [],
      splitByProtocol: true,
      cardsPerPage: 1,
    });
    expect(splitRes.slides.map((s) => s.label)).toEqual([
      "ICMP 1/2",
      "ICMP 2/2",
      "DNS QUERY 1/2",
      "DNS QUERY 2/2",
      "HTTP 1/1",
    ]);
  });

  it("expands targets into separate per-probe cards by default, filters probes, and supports grouping slides by probe", () => {
    const probes = [
      {
        id: "p1",
        name: "Probe-JKT",
        location_label: "Jakarta",
        isp_asn: "AS1",
        is_local: true,
        status: "online" as const,
        pending_backlog_count: 0,
        clock_offset_ms: 0,
        last_seen_at: null,
        agent_version: "1.0.0",
        created_at: "",
      },
      {
        id: "p2",
        name: "Probe-SGP",
        location_label: "Singapore",
        isp_asn: "AS2",
        is_local: false,
        status: "online" as const,
        pending_backlog_count: 0,
        clock_offset_ms: 0,
        last_seen_at: null,
        agent_version: "1.0.0",
        created_at: "",
      },
    ];
    const tWeb = makeTarget("t-web", "e1-vhp.com", null, false, "http", "https://e1-vhp.com");
    const tCustom = {
      ...makeTarget("t-sgp", "SGP Only", null, false, "icmp", "1.1.1.1"),
      assign_all_probes: false,
      probe_ids: ["p2"],
    };
    const cells: MatrixCell[] = [
      { ...makeCell("t-web", "healthy", 0, 12), probe_id: "p1" },
      // Notice: t-web on p2 has NO cell yet (newly added target) -> card must still be generated
      { ...makeCell("t-sgp", "loss", 25, 18), probe_id: "p2" },
    ];

    // Default per-probe mode keeps e1-vhp.com cards side-by-side (p1, p2) then SGP Only (p2)
    const expanded = partitionTargetsForTv(
      [tWeb, tCustom],
      cells,
      { groups: [], cardsPerPage: 12, probeDisplayMode: "per-probe", groupByProbe: false },
      12,
      probes
    );
    expect(expanded.totalFiltered).toBe(3);
    expect(
      expanded.allSummaries.map((s) => `${s.target.name}@${s.focalProbeName}`)
    ).toEqual([
      "e1-vhp.com@Probe-JKT",
      "e1-vhp.com@Probe-SGP",
      "SGP Only@Probe-SGP",
    ]);
    // Only SGP Only@Probe-SGP is impaired
    expect(expanded.pinnedAlerts.map((s) => `${s.target.name}@${s.focalProbeName}`)).toEqual([
      "SGP Only@Probe-SGP",
    ]);

    // Grouping slides by probe splits Probe-JKT and Probe-SGP slides cleanly (no auto-spotlight by default)
    const grouped = partitionTargetsForTv(
      [tWeb, tCustom],
      cells,
      { groups: [], cardsPerPage: 12, probeDisplayMode: "per-probe", groupByProbe: true },
      12,
      probes
    );
    expect(grouped.slides.map((s) => s.label)).toEqual([
      "Probe-JKT 1/1",
      "Probe-SGP 1/1",
    ]);
    expect(grouped.slides[1].items.map((it) => it.target.name)).toEqual([
      "e1-vhp.com",
      "SGP Only",
    ]);

    // Filtering to Probe-JKT only omits SGP-only target and p2 cards
    const filteredProbe = partitionTargetsForTv(
      [tWeb, tCustom],
      cells,
      { groups: [], probes: ["p1"], cardsPerPage: 12, probeDisplayMode: "per-probe" },
      12,
      probes
    );
    expect(filteredProbe.allSummaries.map((s) => `${s.target.name}@${s.focalProbeName}`)).toEqual([
      "e1-vhp.com@Probe-JKT",
    ]);
  });

  it("supports 3d and 30d ranges and parses/formats custom historical date windows without persisting them", () => {
    expect(parseTvConfig("?range=3d").range).toBe("3d");
    expect(parseTvConfig("?range=30d").range).toBe("30d");

    const from = 1794902400;
    const to = 1794988800;
    expect(parseCustomWindowFromSearch(`?from=${from}&to=${to}`)).toEqual({
      fromSec: from,
      toSec: to,
    });
    // Rejects invalid reversed or too-short windows
    expect(parseCustomWindowFromSearch(`?from=${to}&to=${from}`)).toBeNull();
    expect(parseCustomWindowFromSearch(`?from=${from}&to=${from + 10}`)).toBeNull();
    expect(parseCustomWindowFromSearch("?range=3h")).toBeNull();

    const formatted = formatCustomWindowShort(from, to);
    expect(formatted).toMatch(/\d{2}\s+[A-Z][a-z]{2}\s+\d{2}:\d{2}\s+–\s+\d{2}\s+[A-Z][a-z]{2}\s+\d{2}:\d{2}/);
  });

  it("auto-adapts desktop multi-column/slides TV presets to proportional 1-col scroll on portrait mobile and max 2-col scroll on landscape phone", () => {
    // Smartphone portrait (390x700) with aggressive desktop preset (4 cols + slides + 960px width)
    expect(
      resolveTvFlowMode(
        { orientation: "landscape", layoutMode: "cols", flowMode: "slides" },
        374,
        660
      )
    ).toBe("scroll");

    const phonePortrait = computeBestFitGrid({
      width: 374,
      height: 660,
      orientation: "landscape",
      layoutMode: "cols",
      customCols: 4,
      widthSpec: "75%",
      scrollMode: true,
      maxItems: 8,
    });
    expect(phonePortrait.cols).toBe(1);
    expect(phonePortrait.cardWidth).toBe(374);
    expect(phonePortrait.panelHeight).toBeGreaterThanOrEqual(150);
    expect(phonePortrait.panelHeight).toBeLessThanOrEqual(182);
    expect(phonePortrait.aspectRatio).toBeGreaterThanOrEqual(1.85);
    expect(phonePortrait.aspectRatio).toBeLessThanOrEqual(2.35);

    // Compact Android portrait (344px stage on 360px screen)
    const compactPhone = computeBestFitGrid({
      width: 344,
      height: 620,
      orientation: "landscape",
      layoutMode: "auto",
      scrollMode: true,
      maxItems: 6,
    });
    expect(compactPhone.cols).toBe(1);
    expect(compactPhone.panelHeight).toBeGreaterThanOrEqual(150);
    expect(compactPhone.panelHeight).toBeLessThanOrEqual(170);

    // Landscape phone (760x360) caps desktop 4-col preset to 2 comfortable scrollable columns
    expect(
      resolveTvFlowMode(
        { orientation: "landscape", layoutMode: "cols", flowMode: "slides" },
        760,
        360
      )
    ).toBe("scroll");

    const landscapePhone = computeBestFitGrid({
      width: 760,
      height: 360,
      orientation: "landscape",
      layoutMode: "cols",
      customCols: 4,
      scrollMode: true,
      maxItems: 6,
    });
    expect(landscapePhone.cols).toBe(2);
    expect(landscapePhone.panelHeight).toBeGreaterThanOrEqual(144);
    expect(landscapePhone.panelHeight).toBeLessThanOrEqual(172);
  });

  it("generates proportional landscape zoom steps (1x1 to viewport/target max) and round-trips gridZoom query", () => {
    const fhdSteps = computeProportionalZoomSteps({
      width: 1900,
      height: 988,
      maxItems: 24,
      scrollMode: false,
    });
    expect(fhdSteps.length).toBeGreaterThanOrEqual(6);
    expect(fhdSteps[0].cols).toBe(1);
    expect(fhdSteps[0].rows).toBe(1);
    expect(fhdSteps[0].capacity).toBe(1);
    for (const s of fhdSteps) {
      expect(s.aspectRatio).toBeGreaterThanOrEqual(1.95);
      expect(s.aspectRatio).toBeLessThanOrEqual(3.25);
      if (s.cols > 1) {
        expect(s.cardWidth).toBeGreaterThanOrEqual(280);
      }
      expect(s.panelHeight).toBeGreaterThanOrEqual(105);
    }

    // Stops cleanly once all filtered targets fit on 1 screen
    const cappedNine = computeProportionalZoomSteps({
      width: 1900,
      height: 988,
      maxItems: 9,
      scrollMode: false,
    });
    expect(cappedNine[cappedNine.length - 1].capacity).toBe(9);
    expect(cappedNine[cappedNine.length - 1].cols).toBe(3);
    expect(cappedNine[cappedNine.length - 1].rows).toBe(3);

    // Portrait monitors keep ~7:3 rectangular plot height without stretching vertically
    const portraitSteps = computeProportionalZoomSteps({
      width: 1060,
      height: 1820,
      maxItems: 12,
      scrollMode: false,
    });
    expect(portraitSteps[0].aspectRatio).toBeGreaterThanOrEqual(1.95);

    // Stepping Zoom In / Out from Auto reaches 1x1 fullscreen
    const zoomedOutMax = stepProportionalGridZoom(0, 1, {
      width: 1900,
      height: 988,
      orientation: "landscape",
      maxItems: 9,
      scrollMode: false,
    });
    expect(zoomedOutMax.step.cols).toBeGreaterThanOrEqual(2);

    const singleGrid = computeBestFitGrid({
      width: 1900,
      height: 988,
      orientation: "landscape",
      maxItems: 9,
      gridZoom: 1,
    });
    expect(singleGrid.cols).toBe(1);
    expect(singleGrid.rows).toBe(1);
    expect(singleGrid.cardsPerPage).toBe(1);
    expect(singleGrid.aspectRatio).toBeCloseTo(2.33, 1);

    // Stepping out increases card density smoothly in scroll mode too
    const scrollMaxIn = stepProportionalGridZoom(2, -1, {
      width: 1900,
      height: 988,
      orientation: "landscape",
      maxItems: 9,
      scrollMode: true,
    });
    expect(scrollMaxIn.step.cols).toBe(1);
    expect(scrollMaxIn.step.aspectRatio).toBeGreaterThanOrEqual(1.95);

    // Query round-trip with ?gridZoom= without colliding with ?zoom=<target>
    const parsedZoom = parseTvConfig("?zoom=t-1&gridZoom=4&cards=12");
    expect(parsedZoom.gridZoom).toBe(4);
    expect(parsedZoom.cardsPerPage).toBe(12);
    const qs = serializeTvConfig(parsedZoom);
    expect(qs).toContain("gridZoom=4");
    expect(qs).not.toMatch(/(?:^|&)zoom=/);

    // 4K viewport must cap zoom step capacity at 64 to stay consistent with clampGridZoom
    const steps4k = computeProportionalZoomSteps({
      width: 3840,
      height: 2160,
      maxItems: 100,
      scrollMode: false,
    });
    expect(steps4k.length).toBeGreaterThan(0);
    expect(steps4k.every((s) => s.capacity <= 64)).toBe(true);
  });
});
