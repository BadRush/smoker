package db

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

type rangeSpec struct {
	window    time.Duration
	bucketSec int
	source    string // raw | agg_1m | agg_5m | agg_15m | agg_1h | agg_6h
}

// SeriesWindow describes either a rolling preset range (e.g. "3h", "24h", "30d")
// or an explicit custom [From, To] UTC window, with optional compact density
// (for multi-card TV wallboards) and probe_id filtering.
type SeriesWindow struct {
	RangeKey string
	From     *time.Time
	To       *time.Time
	Compact  bool
	ProbeIDs []uuid.UUID
}

func (w SeriesWindow) IsCustom() bool {
	return w.From != nil && w.To != nil
}

func resolveRange(r string) rangeSpec {
	switch r {
	case "15m":
		return rangeSpec{window: 15 * time.Minute, bucketSec: 5, source: "raw"}
	case "1h":
		return rangeSpec{window: time.Hour, bucketSec: 15, source: "raw"}
	case "3h":
		return rangeSpec{window: 3 * time.Hour, bucketSec: 30, source: "raw"}
	case "6h":
		return rangeSpec{window: 6 * time.Hour, bucketSec: 60, source: "agg_1m"}
	case "12h":
		return rangeSpec{window: 12 * time.Hour, bucketSec: 60, source: "agg_1m"}
	case "24h":
		return rangeSpec{window: 24 * time.Hour, bucketSec: 60, source: "agg_1m"}
	case "3d":
		return rangeSpec{window: 3 * 24 * time.Hour, bucketSec: 300, source: "agg_5m"}
	case "7d":
		return rangeSpec{window: 7 * 24 * time.Hour, bucketSec: 300, source: "agg_5m"}
	case "30d":
		return rangeSpec{window: 30 * 24 * time.Hour, bucketSec: 3600, source: "agg_1h"}
	case "1y":
		return rangeSpec{window: 365 * 24 * time.Hour, bucketSec: 21600, source: "agg_6h"}
	default: // "5m"
		return rangeSpec{window: 5 * time.Minute, bucketSec: 1, source: "raw"}
	}
}

// resolveCompactRange selects wallboard-friendly point densities (~120-360 points per card)
// for multi-card /tv grids so 24h, 3d, 7d, and 30d views stay lightweight and fast.
func resolveCompactRange(r string) rangeSpec {
	switch r {
	case "15m":
		return rangeSpec{window: 15 * time.Minute, bucketSec: 5, source: "raw"}
	case "1h":
		return rangeSpec{window: time.Hour, bucketSec: 15, source: "raw"}
	case "3h":
		return rangeSpec{window: 3 * time.Hour, bucketSec: 60, source: "agg_1m"}
	case "6h":
		return rangeSpec{window: 6 * time.Hour, bucketSec: 60, source: "agg_1m"}
	case "12h":
		return rangeSpec{window: 12 * time.Hour, bucketSec: 300, source: "agg_5m"}
	case "24h":
		return rangeSpec{window: 24 * time.Hour, bucketSec: 300, source: "agg_5m"}
	case "3d":
		return rangeSpec{window: 3 * 24 * time.Hour, bucketSec: 900, source: "agg_15m"}
	case "7d":
		return rangeSpec{window: 7 * 24 * time.Hour, bucketSec: 3600, source: "agg_1h"}
	case "30d":
		return rangeSpec{window: 30 * 24 * time.Hour, bucketSec: 21600, source: "agg_6h"}
	case "1y":
		return rangeSpec{window: 365 * 24 * time.Hour, bucketSec: 21600, source: "agg_6h"}
	default: // "5m"
		return rangeSpec{window: 5 * time.Minute, bucketSec: 5, source: "raw"}
	}
}

func resolveCustomWindowSpec(from, to, now time.Time) rangeSpec {
	return resolveCustomWindowSpecWithDensity(from, to, now, false)
}

func resolveCustomWindowSpecWithDensity(from, to, now time.Time, compact bool) rangeSpec {
	span := to.Sub(from)
	if span < time.Minute {
		span = time.Minute
	}
	// Raw 1s samples default to 14d retention; keep a 1-day safety margin before falling back to agg_1m.
	withinRaw := from.After(now.Add(-13 * 24 * time.Hour))

	if compact {
		switch {
		case span <= 15*time.Minute && withinRaw:
			return rangeSpec{window: span, bucketSec: 5, source: "raw"}
		case span <= time.Hour && withinRaw:
			return rangeSpec{window: span, bucketSec: 15, source: "raw"}
		case span <= 6*time.Hour:
			return rangeSpec{window: span, bucketSec: 60, source: "agg_1m"}
		case span <= 24*time.Hour:
			return rangeSpec{window: span, bucketSec: 300, source: "agg_5m"}
		case span <= 3*24*time.Hour:
			return rangeSpec{window: span, bucketSec: 900, source: "agg_15m"}
		case span <= 14*24*time.Hour:
			return rangeSpec{window: span, bucketSec: 3600, source: "agg_1h"}
		default:
			return rangeSpec{window: span, bucketSec: 21600, source: "agg_6h"}
		}
	}

	switch {
	case span <= 10*time.Minute && withinRaw:
		return rangeSpec{window: span, bucketSec: 1, source: "raw"}
	case span <= 15*time.Minute && withinRaw:
		return rangeSpec{window: span, bucketSec: 5, source: "raw"}
	case span <= time.Hour && withinRaw:
		return rangeSpec{window: span, bucketSec: 15, source: "raw"}
	case span <= 3*time.Hour && withinRaw:
		return rangeSpec{window: span, bucketSec: 30, source: "raw"}
	case span <= 24*time.Hour:
		return rangeSpec{window: span, bucketSec: 60, source: "agg_1m"}
	case span <= 7*24*time.Hour:
		return rangeSpec{window: span, bucketSec: 300, source: "agg_5m"}
	case span <= 60*24*time.Hour:
		return rangeSpec{window: span, bucketSec: 3600, source: "agg_1h"}
	default:
		return rangeSpec{window: span, bucketSec: 21600, source: "agg_6h"}
	}
}

func buildProbeFilterSet(probeIDs []uuid.UUID) map[uuid.UUID]bool {
	if len(probeIDs) == 0 {
		return nil
	}
	set := make(map[uuid.UUID]bool, len(probeIDs))
	for _, pid := range probeIDs {
		if pid != uuid.Nil {
			set[pid] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func initTargetProbeSeries(target Target, probes []Probe, probeFilter map[uuid.UUID]bool) ([]*ProbeSeries, map[uuid.UUID]*ProbeSeries) {
	assignedSet := make(map[uuid.UUID]bool, len(target.ProbeIDs))
	for _, pid := range target.ProbeIDs {
		assignedSet[pid] = true
	}

	seriesMap := make(map[uuid.UUID]*ProbeSeries, len(probes))
	ordered := make([]*ProbeSeries, 0, len(probes))
	for _, p := range probes {
		if !target.AssignAllProbes && !assignedSet[p.ID] {
			continue
		}
		if len(probeFilter) > 0 && !probeFilter[p.ID] {
			continue
		}
		ps := &ProbeSeries{
			ProbeID:       p.ID,
			ProbeName:     p.Name,
			LocationLabel: p.LocationLabel,
			Timestamps:    make([]int64, 0),
			MinMs:         make([]*float64, 0),
			P25Ms:         make([]*float64, 0),
			P50Ms:         make([]*float64, 0),
			P75Ms:         make([]*float64, 0),
			P95Ms:         make([]*float64, 0),
			MaxMs:         make([]*float64, 0),
			JitterMs:      make([]*float64, 0),
			LossPct:       make([]float64, 0),
		}
		seriesMap[p.ID] = ps
		ordered = append(ordered, ps)
	}
	return ordered, seriesMap
}

func seriesSQLQuery(spec rangeSpec, batch bool, hasProbeFilter bool) string {
	targetFilter := "target_id = $%d"
	if batch {
		targetFilter = "target_id = ANY($%d)"
	}
	probeClause := func(argPos int) string {
		if !hasProbeFilter {
			return ""
		}
		return fmt.Sprintf(" AND probe_id = ANY($%d)", argPos)
	}

	switch spec.source {
	case "raw":
		where := fmt.Sprintf(targetFilter, 2) + " AND time >= $3 AND time <= $4" + probeClause(5)
		return fmt.Sprintf(`
			WITH buckets AS (
				SELECT
					target_id,
					time_bucket($1::interval, time) AS ts,
					probe_id,
					MIN(rtt_us) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS min_us,
					MAX(rtt_us) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS max_us,
					AVG(jitter_us) FILTER (WHERE NOT is_loss) AS avg_jitter_us,
					COUNT(*) AS sample_count,
					COUNT(*) FILTER (WHERE is_loss) AS loss_count,
					percentile_agg(rtt_us::DOUBLE PRECISION) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS pct
				FROM ping_samples
				WHERE %s
				GROUP BY target_id, ts, probe_id
			)
			SELECT
				target_id,
				probe_id,
				EXTRACT(EPOCH FROM ts)::BIGINT AS unix_sec,
				CASE WHEN min_us IS NOT NULL THEN min_us / 1000.0 END,
				CASE WHEN pct IS NOT NULL THEN approx_percentile(0.25, pct) / 1000.0 END,
				CASE WHEN pct IS NOT NULL THEN approx_percentile(0.50, pct) / 1000.0 END,
				CASE WHEN pct IS NOT NULL THEN approx_percentile(0.75, pct) / 1000.0 END,
				CASE WHEN pct IS NOT NULL THEN approx_percentile(0.95, pct) / 1000.0 END,
				CASE WHEN max_us IS NOT NULL THEN max_us / 1000.0 END,
				CASE WHEN avg_jitter_us IS NOT NULL THEN avg_jitter_us / 1000.0 END,
				CASE WHEN sample_count > 0 THEN (loss_count::DOUBLE PRECISION * 100.0) / sample_count ELSE 0 END
			FROM buckets
			ORDER BY target_id ASC, probe_id ASC, ts ASC
		`, where)
	case "agg_1m", "agg_5m":
		histWhere := fmt.Sprintf(targetFilter, 2) + " AND bucket >= $3 AND bucket <= $4" + probeClause(6)
		rawWhere := fmt.Sprintf(targetFilter, 2) + " AND time >= $5 AND time <= $4" + probeClause(6)
		return fmt.Sprintf(`
			WITH hist AS (
				SELECT
					target_id,
					probe_id,
					bucket AS ts,
					CASE WHEN min_us IS NOT NULL THEN min_us / 1000.0 END AS min_ms,
					CASE WHEN pct_agg IS NOT NULL THEN approx_percentile(0.25, pct_agg) / 1000.0 END AS p25_ms,
					CASE WHEN pct_agg IS NOT NULL THEN approx_percentile(0.50, pct_agg) / 1000.0 END AS p50_ms,
					CASE WHEN pct_agg IS NOT NULL THEN approx_percentile(0.75, pct_agg) / 1000.0 END AS p75_ms,
					CASE WHEN pct_agg IS NOT NULL THEN approx_percentile(0.95, pct_agg) / 1000.0 END AS p95_ms,
					CASE WHEN max_us IS NOT NULL THEN max_us / 1000.0 END AS max_ms,
					CASE WHEN (sample_count - loss_count) > 0 THEN (sum_jitter_us::DOUBLE PRECISION / (sample_count - loss_count)) / 1000.0 END AS jitter_ms,
					CASE WHEN sample_count > 0 THEN (loss_count::DOUBLE PRECISION * 100.0) / sample_count ELSE 0 END AS loss_pct
				FROM %s
				WHERE %s
			),
			raw_buckets AS (
				SELECT
					target_id,
					probe_id,
					time_bucket($1::interval, time) AS ts,
					MIN(rtt_us) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS min_us,
					MAX(rtt_us) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS max_us,
					AVG(jitter_us) FILTER (WHERE NOT is_loss) AS avg_jitter_us,
					COUNT(*) AS sample_count,
					COUNT(*) FILTER (WHERE is_loss) AS loss_count,
					percentile_agg(rtt_us::DOUBLE PRECISION) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS pct
				FROM ping_samples
				WHERE %s
				GROUP BY target_id, probe_id, ts
			),
			tail AS (
				SELECT
					r.target_id,
					r.probe_id,
					r.ts,
					CASE WHEN r.min_us IS NOT NULL THEN r.min_us / 1000.0 END AS min_ms,
					CASE WHEN r.pct IS NOT NULL THEN approx_percentile(0.25, r.pct) / 1000.0 END AS p25_ms,
					CASE WHEN r.pct IS NOT NULL THEN approx_percentile(0.50, r.pct) / 1000.0 END AS p50_ms,
					CASE WHEN r.pct IS NOT NULL THEN approx_percentile(0.75, r.pct) / 1000.0 END AS p75_ms,
					CASE WHEN r.pct IS NOT NULL THEN approx_percentile(0.95, r.pct) / 1000.0 END AS p95_ms,
					CASE WHEN r.max_us IS NOT NULL THEN r.max_us / 1000.0 END AS max_ms,
					CASE WHEN r.avg_jitter_us IS NOT NULL THEN r.avg_jitter_us / 1000.0 END AS jitter_ms,
					CASE WHEN r.sample_count > 0 THEN (r.loss_count::DOUBLE PRECISION * 100.0) / r.sample_count ELSE 0 END AS loss_pct
				FROM raw_buckets r
				WHERE NOT EXISTS (
					SELECT 1 FROM hist h
					WHERE h.target_id = r.target_id AND h.probe_id = r.probe_id AND h.ts = r.ts
				)
			),
			merged AS (
				SELECT * FROM hist
				UNION ALL
				SELECT * FROM tail
			)
			SELECT
				target_id,
				probe_id,
				EXTRACT(EPOCH FROM ts)::BIGINT AS unix_sec,
				min_ms, p25_ms, p50_ms, p75_ms, p95_ms, max_ms, jitter_ms, loss_pct
			FROM merged
			ORDER BY target_id ASC, probe_id ASC, ts ASC
		`, spec.source, histWhere, rawWhere)
	case "agg_15m":
		histWhere := fmt.Sprintf(targetFilter, 2) + " AND bucket >= $3 AND bucket <= $4" + probeClause(6)
		rawWhere := fmt.Sprintf(targetFilter, 2) + " AND time >= $5 AND time <= $4" + probeClause(6)
		return fmt.Sprintf(`
			WITH rolled AS (
				SELECT
					target_id,
					probe_id,
					time_bucket($1::interval, bucket) AS ts,
					MIN(min_us) AS min_us,
					MAX(max_us) AS max_us,
					SUM(sum_jitter_us) AS sum_jitter_us,
					SUM(sample_count) AS sample_count,
					SUM(loss_count) AS loss_count,
					rollup(pct_agg) AS pct
				FROM agg_5m
				WHERE %s
				GROUP BY target_id, probe_id, ts
			),
			hist AS (
				SELECT
					target_id,
					probe_id,
					ts,
					CASE WHEN min_us IS NOT NULL THEN min_us / 1000.0 END AS min_ms,
					CASE WHEN pct IS NOT NULL THEN approx_percentile(0.25, pct) / 1000.0 END AS p25_ms,
					CASE WHEN pct IS NOT NULL THEN approx_percentile(0.50, pct) / 1000.0 END AS p50_ms,
					CASE WHEN pct IS NOT NULL THEN approx_percentile(0.75, pct) / 1000.0 END AS p75_ms,
					CASE WHEN pct IS NOT NULL THEN approx_percentile(0.95, pct) / 1000.0 END AS p95_ms,
					CASE WHEN max_us IS NOT NULL THEN max_us / 1000.0 END AS max_ms,
					CASE WHEN (sample_count - loss_count) > 0 THEN (sum_jitter_us::DOUBLE PRECISION / (sample_count - loss_count)) / 1000.0 END AS jitter_ms,
					CASE WHEN sample_count > 0 THEN (loss_count::DOUBLE PRECISION * 100.0) / sample_count ELSE 0 END AS loss_pct
				FROM rolled
			),
			raw_buckets AS (
				SELECT
					target_id,
					probe_id,
					time_bucket($1::interval, time) AS ts,
					MIN(rtt_us) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS min_us,
					MAX(rtt_us) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS max_us,
					AVG(jitter_us) FILTER (WHERE NOT is_loss) AS avg_jitter_us,
					COUNT(*) AS sample_count,
					COUNT(*) FILTER (WHERE is_loss) AS loss_count,
					percentile_agg(rtt_us::DOUBLE PRECISION) FILTER (WHERE NOT is_loss AND rtt_us IS NOT NULL) AS pct
				FROM ping_samples
				WHERE %s
				GROUP BY target_id, probe_id, ts
			),
			tail AS (
				SELECT
					r.target_id,
					r.probe_id,
					r.ts,
					CASE WHEN r.min_us IS NOT NULL THEN r.min_us / 1000.0 END AS min_ms,
					CASE WHEN r.pct IS NOT NULL THEN approx_percentile(0.25, r.pct) / 1000.0 END AS p25_ms,
					CASE WHEN r.pct IS NOT NULL THEN approx_percentile(0.50, r.pct) / 1000.0 END AS p50_ms,
					CASE WHEN r.pct IS NOT NULL THEN approx_percentile(0.75, r.pct) / 1000.0 END AS p75_ms,
					CASE WHEN r.pct IS NOT NULL THEN approx_percentile(0.95, r.pct) / 1000.0 END AS p95_ms,
					CASE WHEN r.max_us IS NOT NULL THEN r.max_us / 1000.0 END AS max_ms,
					CASE WHEN r.avg_jitter_us IS NOT NULL THEN r.avg_jitter_us / 1000.0 END AS jitter_ms,
					CASE WHEN r.sample_count > 0 THEN (r.loss_count::DOUBLE PRECISION * 100.0) / r.sample_count ELSE 0 END AS loss_pct
				FROM raw_buckets r
				WHERE NOT EXISTS (
					SELECT 1 FROM hist h
					WHERE h.target_id = r.target_id AND h.probe_id = r.probe_id AND h.ts = r.ts
				)
			),
			merged AS (
				SELECT * FROM hist
				UNION ALL
				SELECT * FROM tail
			)
			SELECT
				target_id,
				probe_id,
				EXTRACT(EPOCH FROM ts)::BIGINT AS unix_sec,
				min_ms, p25_ms, p50_ms, p75_ms, p95_ms, max_ms, jitter_ms, loss_pct
			FROM merged
			ORDER BY target_id ASC, probe_id ASC, ts ASC
		`, histWhere, rawWhere)
	case "agg_1h":
		where := fmt.Sprintf(targetFilter, 1) + " AND bucket >= $2 AND bucket <= $3" + probeClause(4)
		return fmt.Sprintf(`
			SELECT
				target_id,
				probe_id,
				EXTRACT(EPOCH FROM bucket)::BIGINT AS unix_sec,
				CASE WHEN min_us IS NOT NULL THEN min_us / 1000.0 END,
				CASE WHEN pct_agg IS NOT NULL THEN approx_percentile(0.25, pct_agg) / 1000.0 END,
				CASE WHEN pct_agg IS NOT NULL THEN approx_percentile(0.50, pct_agg) / 1000.0 END,
				CASE WHEN pct_agg IS NOT NULL THEN approx_percentile(0.75, pct_agg) / 1000.0 END,
				CASE WHEN pct_agg IS NOT NULL THEN approx_percentile(0.95, pct_agg) / 1000.0 END,
				CASE WHEN max_us IS NOT NULL THEN max_us / 1000.0 END,
				CASE WHEN (sample_count - loss_count) > 0 THEN (sum_jitter_us::DOUBLE PRECISION / (sample_count - loss_count)) / 1000.0 END,
				CASE WHEN sample_count > 0 THEN (loss_count::DOUBLE PRECISION * 100.0) / sample_count ELSE 0 END
			FROM %s
			WHERE %s
			ORDER BY target_id ASC, probe_id ASC, bucket ASC
		`, spec.source, where)
	default: // "agg_6h"
		where := fmt.Sprintf(targetFilter, 2) + " AND bucket >= $3 AND bucket <= $4" + probeClause(5)
		return fmt.Sprintf(`
			WITH rolled AS (
				SELECT
					target_id,
					time_bucket($1::interval, bucket) AS ts,
					probe_id,
					MIN(min_us) AS min_us,
					MAX(max_us) AS max_us,
					SUM(sum_jitter_us) AS sum_jitter_us,
					SUM(sample_count) AS sample_count,
					SUM(loss_count) AS loss_count,
					rollup(pct_agg) AS pct
				FROM agg_1h
				WHERE %s
				GROUP BY target_id, ts, probe_id
			)
			SELECT
				target_id,
				probe_id,
				EXTRACT(EPOCH FROM ts)::BIGINT AS unix_sec,
				CASE WHEN min_us IS NOT NULL THEN min_us / 1000.0 END,
				CASE WHEN pct IS NOT NULL THEN approx_percentile(0.25, pct) / 1000.0 END,
				CASE WHEN pct IS NOT NULL THEN approx_percentile(0.50, pct) / 1000.0 END,
				CASE WHEN pct IS NOT NULL THEN approx_percentile(0.75, pct) / 1000.0 END,
				CASE WHEN pct IS NOT NULL THEN approx_percentile(0.95, pct) / 1000.0 END,
				CASE WHEN max_us IS NOT NULL THEN max_us / 1000.0 END,
				CASE WHEN (sample_count - loss_count) > 0 THEN (sum_jitter_us::DOUBLE PRECISION / (sample_count - loss_count)) / 1000.0 END,
				CASE WHEN sample_count > 0 THEN (loss_count::DOUBLE PRECISION * 100.0) / sample_count ELSE 0 END
			FROM rolled
			ORDER BY target_id ASC, probe_id ASC, ts ASC
		`, where)
	}
}

func buildSeriesQueryArgs(spec rangeSpec, targetParam any, since, until, nowUTC time.Time, probeIDs []uuid.UUID) []any {
	var args []any
	switch spec.source {
	case "raw", "agg_6h":
		args = []any{fmt.Sprintf("%d seconds", spec.bucketSec), targetParam, since, until}
	case "agg_1m", "agg_5m", "agg_15m":
		// Tight raw tail window matching each continuous aggregate's refresh cadence:
		// agg_1m refreshes every 1m (5m tail), agg_5m/agg_15m refresh every 5m (15m tail).
		// This eliminates the previous 6h raw scan while keeping live edges gap-free.
		tailLookback := 15 * time.Minute
		if spec.source == "agg_1m" {
			tailLookback = 5 * time.Minute
		}
		var tailSince time.Time
		if until.Before(nowUTC.Add(-tailLookback)) {
			tailSince = until.Add(time.Second) // makes time >= $5 AND time <= $4 vacuously false
		} else {
			tailSince = nowUTC.Add(-tailLookback)
			if since.After(tailSince) {
				tailSince = since
			}
		}
		args = []any{fmt.Sprintf("%d seconds", spec.bucketSec), targetParam, since, until, tailSince}
	default: // "agg_1h"
		args = []any{targetParam, since, until}
	}
	if len(probeIDs) > 0 {
		args = append(args, probeIDs)
	}
	return args
}

func resolveWindowQueryParams(win SeriesWindow, defaultRange string, nowUTC time.Time) (rangeKey string, spec rangeSpec, since, until time.Time, fromUnix, toUnix *int64) {
	if win.IsCustom() {
		since = win.From.UTC()
		until = win.To.UTC()
		spec = resolveCustomWindowSpecWithDensity(since, until, nowUTC, win.Compact)
		fSec := since.Unix()
		tSec := until.Unix()
		return "custom", spec, since, until, &fSec, &tSec
	}
	rangeKey = win.RangeKey
	if rangeKey == "" {
		rangeKey = defaultRange
	}
	if win.Compact {
		spec = resolveCompactRange(rangeKey)
	} else {
		spec = resolveRange(rangeKey)
	}
	until = nowUTC
	since = nowUTC.Add(-spec.window)
	return rangeKey, spec, since, until, nil, nil
}

func (s *Store) QueryTargetSeries(ctx context.Context, targetID uuid.UUID, rangeKey string) (TargetSeriesResponse, error) {
	return s.QueryTargetSeriesWindow(ctx, targetID, SeriesWindow{RangeKey: rangeKey})
}

func (s *Store) QueryTargetSeriesWindow(ctx context.Context, targetID uuid.UUID, win SeriesWindow) (TargetSeriesResponse, error) {
	target, err := s.GetTarget(ctx, targetID)
	if err != nil {
		return TargetSeriesResponse{}, err
	}

	nowUTC := time.Now().UTC()
	rangeKey, spec, since, until, fromUnix, toUnix := resolveWindowQueryParams(win, "5m", nowUTC)

	probes, err := s.ListProbes(ctx)
	if err != nil {
		return TargetSeriesResponse{}, err
	}

	probeFilter := buildProbeFilterSet(win.ProbeIDs)
	ordered, seriesMap := initTargetProbeSeries(target, probes, probeFilter)
	query := seriesSQLQuery(spec, false, len(probeFilter) > 0)
	args := buildSeriesQueryArgs(spec, targetID, since, until, nowUTC, win.ProbeIDs)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return TargetSeriesResponse{}, fmt.Errorf("query series (%s): %w", spec.source, err)
	}
	defer rows.Close()

	if err := scanSeriesRows(rows, func(_ uuid.UUID, pid uuid.UUID) (*ProbeSeries, bool) {
		ps, ok := seriesMap[pid]
		return ps, ok
	}); err != nil {
		return TargetSeriesResponse{}, err
	}

	outSeries := make([]ProbeSeries, 0, len(ordered))
	for _, ps := range ordered {
		outSeries = append(outSeries, *ps)
	}

	return TargetSeriesResponse{
		Target:    target,
		Range:     rangeKey,
		BucketSec: spec.bucketSec,
		FromUnix:  fromUnix,
		ToUnix:    toUnix,
		Series:    outSeries,
	}, nil
}

// QueryBatchTargetSeries fetches quantile time-series across multiple enabled targets in one query for TV wallboards.
func (s *Store) QueryBatchTargetSeries(ctx context.Context, targetIDs []uuid.UUID, rangeKey string) (BatchSeriesResponse, error) {
	return s.QueryBatchTargetSeriesWindow(ctx, targetIDs, SeriesWindow{RangeKey: rangeKey})
}

// QueryBatchTargetSeriesWindow fetches quantile time-series across multiple enabled targets for either a rolling preset or custom [From, To] window.
func (s *Store) QueryBatchTargetSeriesWindow(ctx context.Context, targetIDs []uuid.UUID, win SeriesWindow) (BatchSeriesResponse, error) {
	nowUTC := time.Now().UTC()
	rangeKey, spec, since, until, fromUnix, toUnix := resolveWindowQueryParams(win, "3h", nowUTC)

	result := BatchSeriesResponse{
		Range:     rangeKey,
		BucketSec: spec.bucketSec,
		FromUnix:  fromUnix,
		ToUnix:    toUnix,
		Targets:   make(map[string][]ProbeSeries),
	}

	allTargets, err := s.ListTargets(ctx)
	if err != nil {
		return result, err
	}
	probes, err := s.ListProbes(ctx)
	if err != nil {
		return result, err
	}

	wanted := make(map[uuid.UUID]bool, len(targetIDs))
	for _, id := range targetIDs {
		wanted[id] = true
	}
	probeFilter := buildProbeFilterSet(win.ProbeIDs)

	type targetBucket struct {
		ordered []*ProbeSeries
		byProbe map[uuid.UUID]*ProbeSeries
	}
	filteredIDs := make([]uuid.UUID, 0, len(allTargets))
	targetMap := make(map[uuid.UUID]*targetBucket)

	for _, t := range allTargets {
		if !t.Enabled {
			continue
		}
		if len(wanted) > 0 && !wanted[t.ID] {
			continue
		}
		ordered, byProbe := initTargetProbeSeries(t, probes, probeFilter)
		targetMap[t.ID] = &targetBucket{ordered: ordered, byProbe: byProbe}
		filteredIDs = append(filteredIDs, t.ID)
	}

	if len(filteredIDs) == 0 {
		return result, nil
	}

	query := seriesSQLQuery(spec, true, len(probeFilter) > 0)
	args := buildSeriesQueryArgs(spec, filteredIDs, since, until, nowUTC, win.ProbeIDs)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return result, fmt.Errorf("query batch series (%s): %w", spec.source, err)
	}
	defer rows.Close()

	if err := scanSeriesRows(rows, func(tid, pid uuid.UUID) (*ProbeSeries, bool) {
		tb, ok := targetMap[tid]
		if !ok {
			return nil, false
		}
		ps, ok := tb.byProbe[pid]
		return ps, ok
	}); err != nil {
		return result, err
	}

	for tid, tb := range targetMap {
		out := make([]ProbeSeries, 0, len(tb.ordered))
		for _, ps := range tb.ordered {
			out = append(out, *ps)
		}
		result.Targets[tid.String()] = out
	}
	return result, nil
}

type seriesScanner interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

func scanSeriesRows(rows seriesScanner, lookup func(tid, pid uuid.UUID) (*ProbeSeries, bool)) error {
	for rows.Next() {
		var tid, pid uuid.UUID
		var ts int64
		var minMs, p25Ms, p50Ms, p75Ms, p95Ms, maxMs, jitterMs *float64
		var lossPct float64
		if err := rows.Scan(&tid, &pid, &ts, &minMs, &p25Ms, &p50Ms, &p75Ms, &p95Ms, &maxMs, &jitterMs, &lossPct); err != nil {
			return err
		}
		ps, ok := lookup(tid, pid)
		if !ok {
			continue
		}
		ps.Timestamps = append(ps.Timestamps, ts)
		ps.MinMs = append(ps.MinMs, minMs)
		ps.P25Ms = append(ps.P25Ms, p25Ms)
		ps.P50Ms = append(ps.P50Ms, p50Ms)
		ps.P75Ms = append(ps.P75Ms, p75Ms)
		ps.P95Ms = append(ps.P95Ms, p95Ms)
		ps.MaxMs = append(ps.MaxMs, maxMs)
		ps.JitterMs = append(ps.JitterMs, jitterMs)
		ps.LossPct = append(ps.LossPct, lossPct)
	}
	return rows.Err()
}
