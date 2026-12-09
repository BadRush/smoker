package db

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestResolveRange(t *testing.T) {
	cases := []struct {
		key       string
		window    time.Duration
		bucketSec int
		source    string
	}{
		{"5m", 5 * time.Minute, 1, "raw"},
		{"15m", 15 * time.Minute, 5, "raw"},
		{"1h", time.Hour, 15, "raw"},
		{"3h", 3 * time.Hour, 30, "raw"},
		{"6h", 6 * time.Hour, 60, "agg_1m"},
		{"12h", 12 * time.Hour, 60, "agg_1m"},
		{"24h", 24 * time.Hour, 60, "agg_1m"},
		{"3d", 3 * 24 * time.Hour, 300, "agg_5m"},
		{"7d", 7 * 24 * time.Hour, 300, "agg_5m"},
		{"30d", 30 * 24 * time.Hour, 3600, "agg_1h"},
		{"1y", 365 * 24 * time.Hour, 21600, "agg_6h"},
		{"unknown", 5 * time.Minute, 1, "raw"},
	}

	for _, tc := range cases {
		got := resolveRange(tc.key)
		if got.window != tc.window || got.bucketSec != tc.bucketSec || got.source != tc.source {
			t.Errorf("resolveRange(%q) = %+v, want {window:%v bucketSec:%d source:%s}",
				tc.key, got, tc.window, tc.bucketSec, tc.source)
		}
	}
}

func TestResolveCompactRange(t *testing.T) {
	cases := []struct {
		key       string
		window    time.Duration
		bucketSec int
		source    string
	}{
		{"15m", 15 * time.Minute, 5, "raw"},
		{"1h", time.Hour, 15, "raw"},
		{"3h", 3 * time.Hour, 60, "agg_1m"},
		{"6h", 6 * time.Hour, 60, "agg_1m"},
		{"12h", 12 * time.Hour, 300, "agg_5m"},
		{"24h", 24 * time.Hour, 300, "agg_5m"},
		{"3d", 3 * 24 * time.Hour, 900, "agg_15m"},
		{"7d", 7 * 24 * time.Hour, 3600, "agg_1h"},
		{"30d", 30 * 24 * time.Hour, 21600, "agg_6h"},
	}

	for _, tc := range cases {
		got := resolveCompactRange(tc.key)
		if got.window != tc.window || got.bucketSec != tc.bucketSec || got.source != tc.source {
			t.Errorf("resolveCompactRange(%q) = %+v, want {window:%v bucketSec:%d source:%s}",
				tc.key, got, tc.window, tc.bucketSec, tc.source)
		}
	}
}

func TestResolveCustomWindowSpec(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		from      time.Time
		to        time.Time
		compact   bool
		bucketSec int
		source    string
	}{
		{"recent_5m_raw_1s", now.Add(-5 * time.Minute), now, false, 1, "raw"},
		{"recent_2h_raw", now.Add(-4 * time.Hour), now.Add(-2 * time.Hour), false, 30, "raw"},
		{"old_2h_past_raw_retention", now.Add(-20 * 24 * time.Hour), now.Add(-20*24*time.Hour + 2*time.Hour), false, 60, "agg_1m"},
		{"day_span_full", now.Add(-36 * time.Hour), now.Add(-12 * time.Hour), false, 60, "agg_1m"},
		{"day_span_compact", now.Add(-36 * time.Hour), now.Add(-12 * time.Hour), true, 300, "agg_5m"},
		{"three_day_span_full", now.Add(-3 * 24 * time.Hour), now, false, 300, "agg_5m"},
		{"three_day_span_compact", now.Add(-3 * 24 * time.Hour), now, true, 900, "agg_15m"},
		{"seven_day_span_compact", now.Add(-7 * 24 * time.Hour), now, true, 3600, "agg_1h"},
		{"thirty_day_span_full", now.Add(-30 * 24 * time.Hour), now, false, 3600, "agg_1h"},
		{"thirty_day_span_compact", now.Add(-30 * 24 * time.Hour), now, true, 21600, "agg_6h"},
		{"ninety_day_span", now.Add(-90 * 24 * time.Hour), now, false, 21600, "agg_6h"},
	}
	for _, tc := range cases {
		got := resolveCustomWindowSpecWithDensity(tc.from, tc.to, now, tc.compact)
		if got.bucketSec != tc.bucketSec || got.source != tc.source {
			t.Errorf("%s: got {bucketSec:%d source:%s}, want {bucketSec:%d source:%s}",
				tc.name, got.bucketSec, got.source, tc.bucketSec, tc.source)
		}
	}
}

func TestBuildSeriesQueryArgsTightTailAndProbeFilter(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	tid := uuid.New()
	pid := uuid.New()

	// agg_1m uses a tight 5m raw tail (not 6h)
	spec1m := resolveRange("24h")
	args1m := buildSeriesQueryArgs(spec1m, []uuid.UUID{tid}, now.Add(-24*time.Hour), now, now, []uuid.UUID{pid})
	if len(args1m) != 6 {
		t.Fatalf("expected 6 args with probe filter for agg_1m, got %d", len(args1m))
	}
	tail1m := args1m[4].(time.Time)
	if !tail1m.Equal(now.Add(-5 * time.Minute)) {
		t.Errorf("agg_1m tailSince = %v, want %v", tail1m, now.Add(-5*time.Minute))
	}

	// agg_5m & agg_15m use a tight 15m raw tail
	spec15m := resolveCompactRange("3d")
	args15m := buildSeriesQueryArgs(spec15m, []uuid.UUID{tid}, now.Add(-72*time.Hour), now, now, nil)
	if len(args15m) != 5 {
		t.Fatalf("expected 5 args without probe filter for agg_15m, got %d", len(args15m))
	}
	tail15m := args15m[4].(time.Time)
	if !tail15m.Equal(now.Add(-15 * time.Minute)) {
		t.Errorf("agg_15m tailSince = %v, want %v", tail15m, now.Add(-15*time.Minute))
	}

	// Historical window ending > 15m ago skips raw scan cleanly (tailSince > until)
	oldUntil := now.Add(-2 * time.Hour)
	argsOld := buildSeriesQueryArgs(spec1m, []uuid.UUID{tid}, oldUntil.Add(-24*time.Hour), oldUntil, now, nil)
	if !argsOld[4].(time.Time).After(oldUntil) {
		t.Errorf("expected historical tailSince > until, got %v <= %v", argsOld[4], oldUntil)
	}

	// SQL probe filter placeholder check across sources
	for _, tc := range []struct {
		spec rangeSpec
		want string
	}{
		{resolveRange("1h"), "AND probe_id = ANY($5)"},
		{resolveRange("24h"), "AND probe_id = ANY($6)"},
		{resolveCompactRange("3d"), "AND probe_id = ANY($6)"},
		{resolveRange("30d"), "AND probe_id = ANY($4)"},
		{resolveRange("1y"), "AND probe_id = ANY($5)"},
	} {
		q := seriesSQLQuery(tc.spec, true, true)
		if !strings.Contains(q, tc.want) {
			t.Errorf("source=%s missing %q in query", tc.spec.source, tc.want)
		}
	}
}
