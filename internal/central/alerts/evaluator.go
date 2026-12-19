package alerts

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"smoker/internal/central/auth"
	"smoker/internal/central/db"
	"smoker/internal/central/ha"
	"smoker/internal/central/ingest"
	"smoker/internal/central/wshub"
	"smoker/internal/protocol"
)

const (
	DefaultConfirmCritical = 25 * time.Second
	DefaultConfirmWarn     = 60 * time.Second
)

// AlertStore abstracts persistence operations needed by Evaluator.
type AlertStore interface {
	ListAlertRules(ctx context.Context) ([]db.AlertRule, error)
	ListProbes(ctx context.Context) ([]db.Probe, error)
	ListTargets(ctx context.Context) ([]db.Target, error)
	ListAlertChannels(ctx context.Context) ([]db.AlertChannel, error)
	ListOpenIncidents(ctx context.Context) ([]db.Incident, error)
	UpsertOpenIncident(ctx context.Context, ruleID uuid.UUID, targetID *uuid.UUID, affectedProbes []string, peak float64, severity string, now time.Time, summary string) (db.Incident, bool, bool, error)
	ResolveOpenIncident(ctx context.Context, ruleID uuid.UUID, targetID *uuid.UUID, now time.Time) (*db.Incident, error)
	MarkIncidentNotified(ctx context.Context, id uuid.UUID, notifiedSeverity string, now time.Time, telegramMsgIDs map[string]int64) error
}

// MTRSnapshotStore is an optional extension implemented by db.Store to enrich alerts with bottleneck hops.
type MTRSnapshotStore interface {
	ListMTRSnapshots(ctx context.Context, targetID uuid.UUID, limit int) ([]db.MTRSnapshot, error)
}

// AlertSettingsStore is an optional extension implemented by db.Store to read the global alerting switch.
type AlertSettingsStore interface {
	GetSettings(ctx context.Context) (db.SystemSettings, error)
}

// GroupStore is an optional extension implemented by db.Store to enrich alerts with target group names.
type GroupStore interface {
	ListGroups(ctx context.Context) ([]db.TargetGroup, error)
}

// NotificationRouteStore is an optional extension implemented by db.Store to resolve topic/channel routes.
type NotificationRouteStore interface {
	ListNotificationRoutes(ctx context.Context) ([]db.NotificationRoute, error)
}

// QuorumEvalResult is pure domain output used both in production and deterministic unit tests.
type QuorumEvalResult struct {
	BreachingProbes    []string
	ProbeBreakdown     []ProbeAlertStat
	PeakValue          float64
	EffectiveThreshold float64
	QuorumMet          bool
}

// ResolveProbeWarnMs computes the effective latency warning threshold (ms) for a (Target, Probe) pair
// matching the priority chain used in RollingCache.BuildMatrixCells:
// probe latency override -> target latency_warn_ms -> dynamic Best-Path P25 (max(P25*2, P25+15)) -> timeout_ms * 0.5.
func ResolveProbeWarnMs(target db.Target, probeID uuid.UUID, ws ingest.WindowStats) float64 {
	if target.ProbeLatencyOverrides != nil {
		if ov, ok := target.ProbeLatencyOverrides[probeID.String()]; ok && ov > 0 {
			return float64(ov)
		}
	}
	if target.LatencyWarnMs > 0 {
		return float64(target.LatencyWarnMs)
	}
	if ws.BaselineMs > 0 {
		return math.Round(math.Max(ws.BaselineMs*2.0, ws.BaselineMs+15.0)*100) / 100
	}
	timeout := target.TimeoutMs
	if timeout <= 0 {
		timeout = 1000
	}
	return math.Round(float64(timeout)*0.5*100) / 100
}

type alertStateKey struct {
	ruleID   uuid.UUID
	targetID uuid.UUID
}

type holddownState struct {
	pendingSince  *time.Time
	escalateSince *time.Time
	recoverSince  *time.Time
	inFlight      bool
}

// DetermineSeverity maps rule metric and observed peak value to "critical" or "warn".
func DetermineSeverity(metric string, peak float64) string {
	switch metric {
	case "probe_offline":
		return "critical"
	case "loss_pct":
		if peak >= 50 {
			return "critical"
		}
		return "warn"
	default:
		return "warn"
	}
}

// ResolveConfirmDuration returns the anti-blip confirmation wait duration using standard defaults.
// ConfirmSec == 0 uses Smart Auto defaults (25s for critical/DOWN, 60s for warn/intermittent).
func ResolveConfirmDuration(rule db.AlertRule, severity string) time.Duration {
	return ResolveConfirmDurationWithDefaults(rule, severity, int(DefaultConfirmCritical.Seconds()), int(DefaultConfirmWarn.Seconds()))
}

// ResolveConfirmDurationWithDefaults resolves confirmation wait duration honoring DB system settings
// when rule.ConfirmSec == 0 (Smart Auto).
func ResolveConfirmDurationWithDefaults(rule db.AlertRule, severity string, defaultCriticalSec, defaultWarnSec int) time.Duration {
	if rule.ConfirmSec > 0 {
		return time.Duration(rule.ConfirmSec) * time.Second
	}
	if severity == "critical" {
		if defaultCriticalSec < 0 {
			return DefaultConfirmCritical
		}
		return time.Duration(defaultCriticalSec) * time.Second
	}
	if defaultWarnSec < 0 {
		return DefaultConfirmWarn
	}
	return time.Duration(defaultWarnSec) * time.Second
}

// ResolveEffectiveChannelIDs computes the 3-tier routing priority:
// 1) Explicit channel_ids on the AlertRule
// 2) Default channel_ids configured on the Target's Group
// 3) Empty slice (broadcast to all enabled channels).
func ResolveEffectiveChannelIDs(ruleChannels, groupDefaultChannels []uuid.UUID) []uuid.UUID {
	if len(ruleChannels) > 0 {
		return ruleChannels
	}
	if len(groupDefaultChannels) > 0 {
		return groupDefaultChannels
	}
	return nil
}

func cloneThreadIDPtr(in *int64) *int64 {
	if in == nil || *in <= 0 {
		return nil
	}
	v := *in
	return &v
}

func dedupeDeliveryTargets(in []ResolvedDeliveryTarget) []ResolvedDeliveryTarget {
	if len(in) <= 1 {
		return in
	}
	type dKey struct {
		channelID   uuid.UUID
		hasOverride bool
		threadID    int64
	}
	idxByKey := make(map[dKey]int, len(in))
	out := make([]ResolvedDeliveryTarget, 0, len(in))
	for _, dt := range in {
		if dt.ChannelID == uuid.Nil {
			continue
		}
		k := dKey{channelID: dt.ChannelID}
		if dt.ThreadIDOverride != nil && *dt.ThreadIDOverride > 0 {
			k.hasOverride = true
			k.threadID = *dt.ThreadIDOverride
		}
		if idx, exists := idxByKey[k]; exists {
			// If duplicate routes point to the same (channel, thread), prefer broader severity ("all" > "inherit" > "critical").
			if out[idx].SeverityFilter == "critical" && dt.SeverityFilter != "critical" {
				out[idx].SeverityFilter = dt.SeverityFilter
			} else if out[idx].SeverityFilter == "inherit" && dt.SeverityFilter == "all" {
				out[idx].SeverityFilter = "all"
			}
			continue
		}
		idxByKey[k] = len(out)
		out = append(out, dt)
	}
	return out
}

// ResolveDeliveryTargets computes deterministic notification destinations in priority order:
// 1) Enabled Target-scoped notification routes matching targetID
// 2) Enabled Group-scoped notification routes matching groupID
// 3) Explicit AlertRule.ChannelIDs or legacy TargetGroup.DefaultChannelIDs
// 4) Enabled Default-scoped notification routes
// 5) Empty slice (fallback to all enabled channels).
func ResolveDeliveryTargets(
	targetID *uuid.UUID,
	groupID *uuid.UUID,
	ruleChannels []uuid.UUID,
	groupDefaultChannels []uuid.UUID,
	routes []db.NotificationRoute,
) []ResolvedDeliveryTarget {
	if targetID != nil && *targetID != uuid.Nil {
		var matched []ResolvedDeliveryTarget
		for _, r := range routes {
			if !r.Enabled || r.ScopeType != "target" || r.TargetID == nil || *r.TargetID != *targetID {
				continue
			}
			matched = append(matched, ResolvedDeliveryTarget{
				ChannelID:        r.ChannelID,
				ThreadIDOverride: cloneThreadIDPtr(r.TelegramThreadID),
				SeverityFilter:   r.SeverityFilter,
			})
		}
		if len(matched) > 0 {
			return dedupeDeliveryTargets(matched)
		}
	}

	if groupID != nil && *groupID != uuid.Nil {
		var matched []ResolvedDeliveryTarget
		for _, r := range routes {
			if !r.Enabled || r.ScopeType != "group" || r.GroupID == nil || *r.GroupID != *groupID {
				continue
			}
			matched = append(matched, ResolvedDeliveryTarget{
				ChannelID:        r.ChannelID,
				ThreadIDOverride: cloneThreadIDPtr(r.TelegramThreadID),
				SeverityFilter:   r.SeverityFilter,
			})
		}
		if len(matched) > 0 {
			return dedupeDeliveryTargets(matched)
		}
	}

	if legacy := ResolveEffectiveChannelIDs(ruleChannels, groupDefaultChannels); len(legacy) > 0 {
		out := make([]ResolvedDeliveryTarget, 0, len(legacy))
		for _, chID := range legacy {
			out = append(out, ResolvedDeliveryTarget{
				ChannelID:      chID,
				SeverityFilter: "inherit",
			})
		}
		return dedupeDeliveryTargets(out)
	}

	var defaults []ResolvedDeliveryTarget
	for _, r := range routes {
		if !r.Enabled || r.ScopeType != "default" {
			continue
		}
		defaults = append(defaults, ResolvedDeliveryTarget{
			ChannelID:        r.ChannelID,
			ThreadIDOverride: cloneThreadIDPtr(r.TelegramThreadID),
			SeverityFilter:   r.SeverityFilter,
		})
	}
	if len(defaults) > 0 {
		return dedupeDeliveryTargets(defaults)
	}

	return nil
}

// EvaluateTargetQuorum evaluates how many probes violate a rule's threshold over the sample window.
func EvaluateTargetQuorum(
	rule db.AlertRule,
	probeStats map[string]ingest.WindowStats,
) QuorumEvalResult {
	return EvaluateTargetQuorumWithMinSamples(rule, probeStats, 1)
}

// EvaluateTargetQuorumWithMinSamples enforces a minimum collected sample guard per probe before triggering
// and adaptively clamps required quorum when only 1 active probe is present.
func EvaluateTargetQuorumWithMinSamples(
	rule db.AlertRule,
	probeStats map[string]ingest.WindowStats,
	minSamples int,
) QuorumEvalResult {
	return evaluateTargetQuorumWithThresholds(rule, probeStats, minSamples, nil)
}

func evaluateTargetQuorumWithThresholds(
	rule db.AlertRule,
	probeStats map[string]ingest.WindowStats,
	minSamples int,
	perProbeThresholds map[string]float64,
) QuorumEvalResult {
	if minSamples < 1 {
		minSamples = 1
	}
	var breaching []string
	var peak float64
	var effThresh float64
	statByProbe := make(map[string]ProbeAlertStat)

	for probeName, st := range probeStats {
		if st.SampleCount == 0 || st.SampleCount < minSamples {
			continue
		}
		var val float64
		switch rule.Metric {
		case "latency_p95":
			val = st.P95Ms
		case "loss_pct":
			val = st.LossPct
		case "jitter":
			val = st.AvgJitterMs
		case "baseline_spike_pct":
			val = st.BaselineSpikePct
		default:
			continue
		}

		threshold := rule.ThresholdValue
		if perProbeThresholds != nil && rule.Metric == "latency_p95" && threshold <= 0 {
			if overrideThresh, ok := perProbeThresholds[probeName]; ok && overrideThresh > 0 {
				threshold = overrideThresh
			}
		}

		if val >= threshold {
			breaching = append(breaching, probeName)
			statByProbe[probeName] = ProbeAlertStat{
				ProbeName:        probeName,
				LossPct:          st.LossPct,
				P50Ms:            st.P50Ms,
				P95Ms:            st.P95Ms,
				LastRTTMs:        st.LastRTTMs,
				AvgJitterMs:      st.AvgJitterMs,
				BaselineMs:       st.BaselineMs,
				BaselineSpikePct: st.BaselineSpikePct,
			}
			if val > peak {
				peak = val
			}
			if threshold > effThresh {
				effThresh = threshold
			}
		}
	}
	sort.Strings(breaching)
	breakdown := make([]ProbeAlertStat, 0, len(breaching))
	for _, name := range breaching {
		breakdown = append(breakdown, statByProbe[name])
	}

	effectiveQuorum := rule.QuorumMinProbes
	if len(probeStats) > 0 && len(probeStats) < effectiveQuorum {
		effectiveQuorum = len(probeStats)
	}
	if effectiveQuorum < 1 {
		effectiveQuorum = 1
	}
	if effThresh <= 0 {
		effThresh = rule.ThresholdValue
	}

	return QuorumEvalResult{
		BreachingProbes:    breaching,
		ProbeBreakdown:     breakdown,
		PeakValue:          peak,
		EffectiveThreshold: effThresh,
		QuorumMet:          len(breaching) >= effectiveQuorum,
	}
}

type Evaluator struct {
	store         AlertStore
	cache         *ingest.RollingCache
	hub           *wshub.Hub
	notifier      *Notifier
	aesKey        []byte
	now                func() time.Time
	syncDispatch       bool
	publicBaseURL      string
	shareSigningSecret string
	roleProvider       ha.RoleProvider

	mu         sync.Mutex
	states     map[alertStateKey]*holddownState
	dispatchWG sync.WaitGroup
}

func NewEvaluator(store AlertStore, cache *ingest.RollingCache, hub *wshub.Hub, notifier *Notifier, aesKey []byte, nowFn func() time.Time) *Evaluator {
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Evaluator{
		store:    store,
		cache:    cache,
		hub:      hub,
		notifier: notifier,
		aesKey:   aesKey,
		now:      nowFn,
		states:   make(map[alertStateKey]*holddownState),
	}
}

func (e *Evaluator) SetSyncDispatch(sync bool) {
	e.syncDispatch = sync
}

func (e *Evaluator) SetPublicBaseURL(baseURL string) {
	e.mu.Lock()
	e.publicBaseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	e.mu.Unlock()
}

func (e *Evaluator) getPublicBaseURL() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.publicBaseURL
}

func (e *Evaluator) SetShareSigningSecret(secret string) {
	e.shareSigningSecret = strings.TrimSpace(secret)
}

func (e *Evaluator) buildAlertGraphURL(
	baseURL string,
	mode string,
	ttlHours int,
	targetID *uuid.UUID,
	now time.Time,
	resolvedStart *time.Time,
	resolvedEnd *time.Time,
) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" || targetID == nil || *targetID == uuid.Nil {
		return ""
	}
	if strings.EqualFold(strings.TrimSpace(mode), "dashboard") || e.shareSigningSecret == "" {
		return ""
	}
	var expUnix int64
	if ttlHours > 0 {
		expUnix = now.UTC().Add(time.Duration(ttlHours) * time.Hour).Unix()
	}
	var fromSec, toSec int64
	if resolvedStart != nil && resolvedEnd != nil {
		start := resolvedStart.UTC().Add(-15 * time.Minute)
		end := resolvedEnd.UTC().Add(15 * time.Minute)
		if end.Sub(start) > 30*24*time.Hour {
			start = end.Add(-30 * 24 * time.Hour)
		}
		if end.After(start) {
			fromSec = start.Unix()
			toSec = end.Unix()
		}
	}
	tok, err := auth.SignShareToken(e.shareSigningSecret, auth.ShareTokenClaims{
		TargetID:  *targetID,
		ExpiresAt: expUnix,
		FromSec:   fromSec,
		ToSec:     toSec,
	})
	if err != nil {
		return ""
	}
	return base + "/share/" + tok
}

func (e *Evaluator) SetRoleProvider(rp ha.RoleProvider) {
	e.mu.Lock()
	e.roleProvider = rp
	e.mu.Unlock()
}

func (e *Evaluator) isPrimary() bool {
	e.mu.Lock()
	rp := e.roleProvider
	e.mu.Unlock()
	if rp == nil {
		return true
	}
	return rp.IsPrimary()
}

func (e *Evaluator) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !e.isPrimary() {
				e.pruneStates(nil)
				continue
			}
			if err := e.EvaluateOnce(ctx); err != nil {
				slog.Warn("alert evaluation cycle failed", "err", err)
			}
		}
	}
}

func (e *Evaluator) stateForLocked(key alertStateKey) *holddownState {
	st, ok := e.states[key]
	if !ok {
		st = &holddownState{}
		e.states[key] = st
	}
	return st
}

func (e *Evaluator) resetRecover(key alertStateKey) {
	e.mu.Lock()
	if st, ok := e.states[key]; ok {
		st.recoverSince = nil
	}
	e.mu.Unlock()
}

func (e *Evaluator) resetPendingAndEscalate(key alertStateKey) {
	e.mu.Lock()
	if st, ok := e.states[key]; ok {
		st.pendingSince = nil
		st.escalateSince = nil
	}
	e.mu.Unlock()
}

func (e *Evaluator) resetPending(key alertStateKey) {
	e.mu.Lock()
	if st, ok := e.states[key]; ok {
		st.pendingSince = nil
	}
	e.mu.Unlock()
}

func (e *Evaluator) resetEscalate(key alertStateKey) {
	e.mu.Lock()
	if st, ok := e.states[key]; ok {
		st.escalateSince = nil
	}
	e.mu.Unlock()
}

func (e *Evaluator) checkOrStartPending(key alertStateKey, now time.Time, confirmDur time.Duration) (bool, time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.stateForLocked(key)
	st.escalateSince = nil
	if st.pendingSince == nil {
		tCopy := now
		st.pendingSince = &tCopy
	}
	started := *st.pendingSince
	return now.Sub(started) >= confirmDur, started
}

func (e *Evaluator) checkOrStartEscalate(key alertStateKey, now time.Time, confirmDur time.Duration) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.stateForLocked(key)
	if st.escalateSince == nil {
		tCopy := now
		st.escalateSince = &tCopy
	}
	return now.Sub(*st.escalateSince) >= confirmDur
}

func (e *Evaluator) checkOrStartRecover(key alertStateKey, now time.Time, recoverDur time.Duration) (bool, time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.stateForLocked(key)
	if st.recoverSince == nil {
		tCopy := now
		st.recoverSince = &tCopy
	}
	started := *st.recoverSince
	return now.Sub(started) >= recoverDur, started
}

// Wait blocks until all in-flight async notification dispatches finish or ctx expires.
func (e *Evaluator) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		e.dispatchWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Evaluator) isInFlight(key alertStateKey) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if st, ok := e.states[key]; ok {
		return st.inFlight
	}
	return false
}

func (e *Evaluator) tryAcquireDispatch(key alertStateKey) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, ok := e.states[key]
	if !ok {
		st = &holddownState{}
		e.states[key] = st
	}
	if st.inFlight {
		return false
	}
	st.inFlight = true
	return true
}

func (e *Evaluator) releaseDispatch(key alertStateKey) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if st, ok := e.states[key]; ok {
		st.inFlight = false
	}
}

func (e *Evaluator) pruneStates(active map[alertStateKey]bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for k, st := range e.states {
		if !active[k] && !st.inFlight {
			delete(e.states, k)
		}
	}
}

// ClearIncidentState resets in-memory anti-blip / anti-flap holddown state for a manually closed incident.
func (e *Evaluator) ClearIncidentState(ruleID uuid.UUID, targetID *uuid.UUID) {
	tid := uuid.Nil
	if targetID != nil {
		tid = *targetID
	}
	key := alertStateKey{ruleID: ruleID, targetID: tid}
	e.mu.Lock()
	defer e.mu.Unlock()
	if st, ok := e.states[key]; ok {
		st.pendingSince = nil
		st.escalateSince = nil
		st.recoverSince = nil
		if !st.inFlight {
			delete(e.states, key)
		}
	}
}

func (e *Evaluator) EvaluateOnce(ctx context.Context) error {
	effectiveBaseURL := e.getPublicBaseURL()
	effectiveTimezone := ""
	effectiveAlertLinkMode := "share"
	effectiveShareTTLHours := 168
	defaultCritSec := int(DefaultConfirmCritical.Seconds())
	defaultWarnSec := int(DefaultConfirmWarn.Seconds())

	if ss, ok := e.store.(AlertSettingsStore); ok {
		st, err := ss.GetSettings(ctx)
		if err != nil {
			return err
		}
		if !st.AlertingEnabled {
			e.pruneStates(nil)
			return nil
		}
		if base := strings.TrimRight(strings.TrimSpace(st.PublicBaseURL), "/"); base != "" {
			effectiveBaseURL = base
		}
		if tz := strings.TrimSpace(st.AlertTimezone); tz != "" {
			effectiveTimezone = tz
		}
		if mode := strings.ToLower(strings.TrimSpace(st.AlertLinkMode)); mode == "share" || mode == "dashboard" {
			effectiveAlertLinkMode = mode
		}
		if st.ShareLinkTTLHours > 0 || st.AlertLinkMode != "" || !st.UpdatedAt.IsZero() {
			if st.ShareLinkTTLHours >= 0 {
				effectiveShareTTLHours = st.ShareLinkTTLHours
			}
		}
		if st.DefaultConfirmCriticalSec > 0 || st.DefaultConfirmWarnSec > 0 || !st.UpdatedAt.IsZero() {
			if st.DefaultConfirmCriticalSec >= 0 {
				defaultCritSec = st.DefaultConfirmCriticalSec
			}
			if st.DefaultConfirmWarnSec >= 0 {
				defaultWarnSec = st.DefaultConfirmWarnSec
			}
		}
	}

	rules, err := e.store.ListAlertRules(ctx)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		e.pruneStates(nil)
		return nil
	}

	probes, err := e.store.ListProbes(ctx)
	if err != nil {
		return err
	}
	targets, err := e.store.ListTargets(ctx)
	if err != nil {
		return err
	}
	openList, err := e.store.ListOpenIncidents(ctx)
	if err != nil {
		return err
	}
	groupsByID := make(map[uuid.UUID]db.TargetGroup)
	if gs, ok := e.store.(GroupStore); ok {
		if groups, err := gs.ListGroups(ctx); err == nil {
			for _, g := range groups {
				groupsByID[g.ID] = g
			}
		}
	}
	var routes []db.NotificationRoute
	if rs, ok := e.store.(NotificationRouteStore); ok {
		if loaded, err := rs.ListNotificationRoutes(ctx); err == nil {
			routes = loaded
		} else {
			slog.Warn("list notification routes failed", "err", err)
		}
	}

	openByKey := make(map[alertStateKey]db.Incident, len(openList))
	for _, inc := range openList {
		tid := uuid.Nil
		if inc.TargetID != nil {
			tid = *inc.TargetID
		}
		openByKey[alertStateKey{ruleID: inc.RuleID, targetID: tid}] = inc
	}

	now := e.now()
	activeKeys := make(map[alertStateKey]bool)

	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}

		if rule.Metric == "probe_offline" {
			key := alertStateKey{ruleID: rule.ID, targetID: uuid.Nil}
			activeKeys[key] = true
			existingOpen, isOpen := openByKey[key]
			e.evalProbeOffline(ctx, rule, probes, routes, key, existingOpen, isOpen, now, effectiveBaseURL, effectiveTimezone, defaultCritSec, defaultWarnSec)
			continue
		}

		for _, target := range targets {
			if !target.Enabled || !target.AlertsEnabled {
				continue
			}
			if rule.TargetID != nil && *rule.TargetID != target.ID {
				continue
			}
			if rule.TargetID == nil && rule.GroupID != nil && (target.GroupID == nil || *target.GroupID != *rule.GroupID) {
				continue
			}

			key := alertStateKey{ruleID: rule.ID, targetID: target.ID}
			activeKeys[key] = true
			existingOpen, isOpen := openByKey[key]

			assigned := make(map[uuid.UUID]bool, len(target.ProbeIDs))
			for _, pid := range target.ProbeIDs {
				assigned[pid] = true
			}

			probeStats := make(map[string]ingest.WindowStats)
			var perProbeThresholds map[string]float64
			useAutoBestPath := rule.Metric == "latency_p95" && rule.ThresholdValue <= 0
			if useAutoBestPath {
				perProbeThresholds = make(map[string]float64)
			}
			window := time.Duration(rule.DurationSec) * time.Second
			assignedCount := 0
			onlineCount := 0
			reportingCount := 0

			for _, p := range probes {
				if !target.AssignAllProbes && !assigned[p.ID] {
					continue
				}
				assignedCount++
				if p.Status == "offline" {
					continue
				}
				onlineCount++
				ws := e.cache.WindowStats(target.ID, p.ID, window, now)
				if ws.SampleCount > 0 {
					reportingCount++
				}
				probeStats[p.Name] = ws
				if useAutoBestPath {
					perProbeThresholds[p.Name] = ResolveProbeWarnMs(target, p.ID, ws)
				}
			}

			effectiveRule := rule
			if onlineCount > 0 && onlineCount < effectiveRule.QuorumMinProbes {
				effectiveRule.QuorumMinProbes = onlineCount
			} else if onlineCount == 0 && assignedCount > 0 && assignedCount < effectiveRule.QuorumMinProbes {
				effectiveRule.QuorumMinProbes = assignedCount
			}
			if effectiveRule.QuorumMinProbes < 1 {
				effectiveRule.QuorumMinProbes = 1
			}

			intervalSec := target.IntervalSec
			if intervalSec < 1 {
				intervalSec = 1
			}
			expectedSamples := rule.DurationSec / intervalSec
			minSamples := 3
			if expectedSamples < minSamples {
				minSamples = expectedSamples
				if minSamples < 1 {
					minSamples = 1
				}
			}

			res := evaluateTargetQuorumWithThresholds(effectiveRule, probeStats, minSamples, perProbeThresholds)
			currentProbes := make([]ProbeAlertStat, 0, len(probeStats))
			for pName, ws := range probeStats {
				if ws.SampleCount == 0 {
					continue
				}
				currentProbes = append(currentProbes, ProbeAlertStat{
					ProbeName:        pName,
					LossPct:          ws.LossPct,
					P50Ms:            ws.P50Ms,
					P95Ms:            ws.P95Ms,
					LastRTTMs:        ws.LastRTTMs,
					AvgJitterMs:      ws.AvgJitterMs,
					BaselineMs:       ws.BaselineMs,
					BaselineSpikePct: ws.BaselineSpikePct,
				})
			}
			sort.Slice(currentProbes, func(i, j int) bool {
				return currentProbes[i].ProbeName < currentProbes[j].ProbeName
			})

			groupName := ""
			var groupDefaultChannels []uuid.UUID
			if target.GroupID != nil {
				if grp, ok := groupsByID[*target.GroupID]; ok {
					groupName = grp.Name
					groupDefaultChannels = grp.DefaultChannelIDs
				}
			}
			tid := target.ID
			effectiveChannels := ResolveEffectiveChannelIDs(rule.ChannelIDs, groupDefaultChannels)
			deliveryTargets := ResolveDeliveryTargets(&tid, target.GroupID, rule.ChannelIDs, groupDefaultChannels, routes)
			isMuted := target.MutedUntil != nil && now.Before(*target.MutedUntil)
			e.reconcileIncidentState(ctx, incidentEvalInput{
				rule:                 rule,
				channelIDs:           effectiveChannels,
				deliveryTargets:      deliveryTargets,
				publicBaseURL:        effectiveBaseURL,
				alertLinkMode:        effectiveAlertLinkMode,
				shareLinkTTLHours:    effectiveShareTTLHours,
				timezone:             effectiveTimezone,
				defaultConfirmCrit:   defaultCritSec,
				defaultConfirmWarn:   defaultWarnSec,
				targetID:             &tid,
				targetName:           target.Name,
				targetHost:           target.Host,
				targetProtocol:       formatTargetProtocol(target.ProbeType, target.PortOrPath),
				groupName:            groupName,
				muted:                isMuted,
				key:                  key,
				existingOpen:         existingOpen,
				isOpen:               isOpen,
				breached:             res.QuorumMet,
				breachingProbes:      res.BreachingProbes,
				probeBreakdown:       res.ProbeBreakdown,
				currentProbes:        currentProbes,
				peakVal:              res.PeakValue,
				effectiveThresh:      res.EffectiveThreshold,
				effectiveQuorum:      effectiveRule.QuorumMinProbes,
				totalProbes:          onlineCount,
				onlineProbes:         onlineCount,
				canResolve:           onlineCount > 0 && reportingCount > 0,
				resolvedSummary:      "Connection restored after ",
				now:                  now,
			})
		}
	}

	e.pruneStates(activeKeys)
	return nil
}

func formatTargetProtocol(probeType, portOrPath string) string {
	pt := strings.ToLower(strings.TrimSpace(probeType))
	extra := strings.TrimSpace(portOrPath)
	switch pt {
	case "icmp":
		return "ICMP"
	case "icmp6":
		return "ICMPv6"
	case "tcp":
		if extra != "" {
			return "TCP :" + extra
		}
		return "TCP"
	case "tcp6":
		if extra != "" {
			return "TCPv6 :" + extra
		}
		return "TCPv6"
	case "http":
		return "HTTP"
	case "http6":
		return "HTTPv6"
	case "dns":
		return "DNS"
	case "dns6":
		return "DNSv6"
	default:
		return strings.ToUpper(pt)
	}
}

type incidentEvalInput struct {
	rule               db.AlertRule
	channelIDs         []uuid.UUID
	deliveryTargets    []ResolvedDeliveryTarget
	publicBaseURL      string
	alertLinkMode      string
	shareLinkTTLHours  int
	timezone           string
	defaultConfirmCrit int
	defaultConfirmWarn int
	targetID           *uuid.UUID
	targetName      string
	targetHost      string
	targetProtocol  string
	groupName       string
	muted           bool
	key             alertStateKey
	existingOpen    db.Incident
	isOpen          bool
	breached        bool
	breachingProbes []string
	probeBreakdown  []ProbeAlertStat
	currentProbes   []ProbeAlertStat
	peakVal         float64
	effectiveThresh float64
	effectiveQuorum int
	totalProbes     int
	onlineProbes    int
	canResolve      bool
	resolvedSummary string
	now             time.Time
}

func (e *Evaluator) reconcileIncidentState(ctx context.Context, in incidentEvalInput) {
	now := in.now

	if in.breached {
		// Any recurring breach cancels an in-progress recovery hold-down (anti-flapping).
		e.resetRecover(in.key)

		if in.muted {
			if !in.isOpen {
				e.resetPendingAndEscalate(in.key)
				return
			}
			return
		}

		severity := DetermineSeverity(in.rule.Metric, in.peakVal)
		currentVal := in.peakVal
		upsertPeak := in.peakVal

		startedAt := now
		if !in.isOpen {
			confirmDur := ResolveConfirmDurationWithDefaults(in.rule, severity, in.defaultConfirmCrit, in.defaultConfirmWarn)
			confirmed, started := e.checkOrStartPending(in.key, now, confirmDur)
			if !confirmed {
				return
			}
			startedAt = started
		} else if in.existingOpen.Severity == "warn" && severity == "critical" {
			confirmDur := ResolveConfirmDurationWithDefaults(in.rule, "critical", in.defaultConfirmCrit, in.defaultConfirmWarn)
			if confirmDur > 0 {
				if !e.checkOrStartEscalate(in.key, now, confirmDur) {
					// Hold down critical escalation until confirmed; keep open incident as warn.
					severity = "warn"
					upsertPeak = in.existingOpen.PeakValue
					if currentVal < 50 && currentVal > upsertPeak {
						upsertPeak = currentVal
					}
					if in.existingOpen.LastNotifiedAt != nil &&
						(in.rule.CooldownSec == 0 || in.existingOpen.AcknowledgedAt != nil || now.Sub(*in.existingOpen.LastNotifiedAt) < time.Duration(in.rule.CooldownSec)*time.Second) {
						return
					}
					currentVal = upsertPeak
				} else if !e.syncDispatch && e.isInFlight(in.key) {
					return
				} else {
					e.resetEscalate(in.key)
				}
			}
		} else {
			e.resetEscalate(in.key)
		}

		if !e.syncDispatch && e.isInFlight(in.key) {
			return
		}
		e.resetPending(in.key)

		msgThresh := in.effectiveThresh
		if msgThresh <= 0 {
			msgThresh = in.rule.ThresholdValue
		}

		condMsg := AlertMessage{
			Metric:    in.rule.Metric,
			Value:     currentVal,
			Threshold: msgThresh,
		}
		summary := fmt.Sprintf("%s · %s", formatPlainCondition(condMsg), strings.Join(in.breachingProbes, ", "))
		inc, isNew, escalated, err := e.store.UpsertOpenIncident(ctx, in.rule.ID, in.targetID, in.breachingProbes, upsertPeak, severity, startedAt, summary)
		if err != nil {
			slog.Warn("upsert incident failed", "err", err)
			return
		}

		needsInitial := isNew || inc.LastNotifiedAt == nil
		needsEscalation := !needsInitial && (escalated || (inc.Severity == "critical" && inc.NotifiedSeverity != "critical"))
		needsReminder := !needsInitial && !needsEscalation &&
			in.rule.CooldownSec > 0 &&
			inc.AcknowledgedAt == nil &&
			(inc.LastNotifiedAt == nil || now.Sub(*inc.LastNotifiedAt) >= time.Duration(in.rule.CooldownSec)*time.Second)

		shouldNotify := needsInitial || needsEscalation || needsReminder
		if !shouldNotify {
			return
		}

		msgStatus := "FIRING"
		if needsEscalation {
			msgStatus = "ESCALATED"
		}
		var elapsedSec int64
		if !isNew && (needsEscalation || needsReminder) {
			elapsedSec = int64(now.Sub(inc.StartedAt).Seconds())
			if elapsedSec < 0 {
				elapsedSec = 0
			}
		}

		var mtrBottleneck string
		if in.targetID != nil {
			if mtrStore, ok := e.store.(MTRSnapshotStore); ok {
				if snaps, err := mtrStore.ListMTRSnapshots(ctx, *in.targetID, 5); err == nil && len(snaps) > 0 {
					mtrBottleneck = SummarizeMTRBottleneck(snaps, inc.StartedAt)
				}
			}
		}

		replyMap := make(map[string]int64, len(inc.TelegramMessageIDs))
		for k, v := range inc.TelegramMessageIDs {
			replyMap[k] = v
		}

		graphURL := e.buildAlertGraphURL(in.publicBaseURL, in.alertLinkMode, in.shareLinkTTLHours, in.targetID, now, nil, nil)

		e.dispatch(ctx, in.key, now, needsInitial && !isNew, AlertMessage{
			IncidentID:       inc.ID,
			IncidentSeverity: inc.Severity,
			Status:           msgStatus,
			Severity:         inc.Severity,
			RuleName:         in.rule.Name,
			TargetID:         in.targetID,
			TargetName:       in.targetName,
			TargetHost:       in.targetHost,
			TargetProtocol:   in.targetProtocol,
			GroupName:        in.groupName,
			Metric:           in.rule.Metric,
			Value:            currentVal,
			PeakValue:        inc.PeakValue,
			Threshold:        msgThresh,
			QuorumCount:      len(in.breachingProbes),
			QuorumRequired:   in.effectiveQuorum,
			TotalProbes:      in.totalProbes,
			OnlineProbes:     in.onlineProbes,
			AffectedProbes:   in.breachingProbes,
			ProbeBreakdown:   in.probeBreakdown,
			CurrentProbes:    in.currentProbes,
			MTRBottleneck:    mtrBottleneck,
			IsReminder:       needsReminder,
			DashboardBaseURL: in.publicBaseURL,
			GraphURL:         graphURL,
			Timezone:         in.timezone,
			ReplyToByChannel: replyMap,
			Summary:          summary,
			StartedAt:        inc.StartedAt.Format(time.RFC3339),
			DurationSec:      elapsedSec,
			Timestamp:        now.Format(time.RFC3339),
			ChannelIDs:       in.channelIDs,
			DeliveryTargets:  in.deliveryTargets,
		})
		if e.hub != nil && in.targetID != nil {
			e.hub.BroadcastUI("matrix", protocol.LiveEvent{
				Type:    "incident_update",
				Channel: "matrix",
				Data:    inc,
			})
		}
		return
	}

	// Any unconfirmed pending blip resets quietly without alerting or creating DB incidents.
	e.resetPendingAndEscalate(in.key)

	if !in.canResolve {
		e.resetRecover(in.key)
		return
	}
	if !in.isOpen {
		e.resetRecover(in.key)
		return
	}

	recoverDur := time.Duration(in.rule.RecoverSec) * time.Second
	resolveAt := now
	if recoverDur > 0 {
		confirmed, started := e.checkOrStartRecover(in.key, now, recoverDur)
		if !confirmed {
			return
		}
		resolveAt = started
	}
	if !e.syncDispatch && e.isInFlight(in.key) {
		return
	}
	e.resetRecover(in.key)

	if resolveAt.Before(in.existingOpen.StartedAt) {
		resolveAt = in.existingOpen.StartedAt
	}
	resolved, err := e.store.ResolveOpenIncident(ctx, in.rule.ID, in.targetID, resolveAt)
	if err != nil || resolved == nil {
		return
	}

	wasNotified := resolved.LastNotifiedAt != nil || len(resolved.TelegramMessageIDs) > 0
	if wasNotified {
		durSec := int64(resolveAt.Sub(resolved.StartedAt).Seconds())
		if durSec < 0 {
			durSec = 0
		}
		var mtrBottleneck string
		if in.targetID != nil {
			if mtrStore, ok := e.store.(MTRSnapshotStore); ok {
				if snaps, err := mtrStore.ListMTRSnapshots(ctx, *in.targetID, 5); err == nil && len(snaps) > 0 {
					mtrBottleneck = SummarizeMTRBottleneck(snaps, resolved.StartedAt)
				}
			}
		}
		resolvedThresh := in.effectiveThresh
		if resolvedThresh <= 0 {
			resolvedThresh = in.rule.ThresholdValue
		}
		replyMap := make(map[string]int64, len(resolved.TelegramMessageIDs))
		for k, v := range resolved.TelegramMessageIDs {
			replyMap[k] = v
		}
		resolvedStart := resolved.StartedAt
		resolvedEnd := resolveAt
		graphURL := e.buildAlertGraphURL(in.publicBaseURL, in.alertLinkMode, in.shareLinkTTLHours, in.targetID, now, &resolvedStart, &resolvedEnd)

		e.dispatch(ctx, in.key, now, false, AlertMessage{
			IncidentID:         resolved.ID,
			IncidentSeverity:   resolved.Severity,
			PartialInitialOnly: resolved.LastNotifiedAt == nil,
			Status:             "RESOLVED",
			Severity:           "ok",
			RuleName:           in.rule.Name,
			TargetID:           in.targetID,
			TargetName:         in.targetName,
			TargetHost:         in.targetHost,
			TargetProtocol:     in.targetProtocol,
			GroupName:          in.groupName,
			Metric:             in.rule.Metric,
			Value:              in.peakVal,
			PeakValue:          resolved.PeakValue,
			Threshold:          resolvedThresh,
			QuorumCount:        len(resolved.AffectedProbes),
			QuorumRequired:     in.effectiveQuorum,
			TotalProbes:        in.totalProbes,
			OnlineProbes:       in.onlineProbes,
			AffectedProbes:     resolved.AffectedProbes,
			CurrentProbes:      in.currentProbes,
			MTRBottleneck:      mtrBottleneck,
			DashboardBaseURL:   in.publicBaseURL,
			GraphURL:           graphURL,
			Timezone:           in.timezone,
			ReplyToByChannel:   replyMap,
			Summary:            in.resolvedSummary + FormatDurationSLA(durSec),
			StartedAt:          resolved.StartedAt.Format(time.RFC3339),
			ResolvedAt:         resolveAt.Format(time.RFC3339),
			DurationSec:        durSec,
			Timestamp:          now.Format(time.RFC3339),
			ChannelIDs:         in.channelIDs,
			DeliveryTargets:    in.deliveryTargets,
		})
	}
	if e.hub != nil && in.targetID != nil {
		e.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    resolved,
		})
	}
}

func (e *Evaluator) evalProbeOffline(
	ctx context.Context,
	rule db.AlertRule,
	probes []db.Probe,
	routes []db.NotificationRoute,
	key alertStateKey,
	existingOpen db.Incident,
	isOpen bool,
	now time.Time,
	publicBaseURL string,
	timezone string,
	defaultCritSec int,
	defaultWarnSec int,
) {
	var offlineNames []string
	var maxOfflineSec float64
	onlineCount := 0
	statByProbe := make(map[string]ProbeAlertStat)
	for _, p := range probes {
		if p.Status != "offline" {
			onlineCount++
			continue
		}
		var sec float64
		if p.LastSeenAt != nil {
			sec = now.Sub(*p.LastSeenAt).Seconds()
		} else {
			sec = now.Sub(p.CreatedAt).Seconds()
		}
		if sec >= float64(rule.DurationSec) {
			offlineNames = append(offlineNames, p.Name)
			statByProbe[p.Name] = ProbeAlertStat{
				ProbeName:  p.Name,
				OfflineSec: sec,
			}
			if sec > maxOfflineSec {
				maxOfflineSec = sec
			}
		}
	}
	sort.Strings(offlineNames)
	breakdown := make([]ProbeAlertStat, 0, len(offlineNames))
	for _, name := range offlineNames {
		breakdown = append(breakdown, statByProbe[name])
	}

	effectiveQuorum := rule.QuorumMinProbes
	if len(probes) > 0 && len(probes) < effectiveQuorum {
		effectiveQuorum = len(probes)
	}
	if effectiveQuorum < 1 {
		effectiveQuorum = 1
	}

	deliveryTargets := ResolveDeliveryTargets(nil, nil, rule.ChannelIDs, nil, routes)

	e.reconcileIncidentState(ctx, incidentEvalInput{
		rule:               rule,
		channelIDs:         rule.ChannelIDs,
		deliveryTargets:    deliveryTargets,
		publicBaseURL:      publicBaseURL,
		timezone:           timezone,
		defaultConfirmCrit: defaultCritSec,
		defaultConfirmWarn: defaultWarnSec,
		targetID:           nil,
		targetName:         "Monitoring Probes",
		key:                key,
		existingOpen:       existingOpen,
		isOpen:             isOpen,
		breached:           len(offlineNames) >= effectiveQuorum,
		breachingProbes:    offlineNames,
		probeBreakdown:     breakdown,
		peakVal:            maxOfflineSec,
		effectiveQuorum:    effectiveQuorum,
		totalProbes:        len(probes),
		onlineProbes:       onlineCount,
		canResolve:         true,
		resolvedSummary:    "Probes back online after ",
		now:                now,
	})
}

func (e *Evaluator) dispatch(ctx context.Context, key alertStateKey, now time.Time, isInitialRetry bool, msg AlertMessage) {
	if e.syncDispatch {
		e.sendToMatchingChannels(ctx, now, isInitialRetry, msg)
		return
	}
	if !e.tryAcquireDispatch(key) {
		return
	}
	e.dispatchWG.Add(1)
	go func() {
		defer e.dispatchWG.Done()
		defer e.releaseDispatch(key)
		dCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		e.sendToMatchingChannels(dCtx, now, isInitialRetry, msg)
	}()
}

func channelHasPriorDelivery(msg AlertMessage, chKey string) bool {
	if msg.ReplyToByChannel == nil {
		return false
	}
	return msg.ReplyToByChannel[chKey] > 0 ||
		msg.ReplyToByChannel["fired:"+chKey] > 0 ||
		msg.ReplyToByChannel["esc:"+chKey] > 0
}

func effectiveSeverityFilter(channelFilter, routeFilter string) string {
	switch strings.ToLower(strings.TrimSpace(routeFilter)) {
	case "all":
		return "all"
	case "critical":
		return "critical"
	default:
		return channelFilter
	}
}

func deliveryStateKey(channelID uuid.UUID, channelDefaultThreadID int64, threadOverride *int64) (effectiveThreadID int64, stateKey string) {
	effectiveThreadID = channelDefaultThreadID
	if threadOverride != nil && *threadOverride > 0 {
		effectiveThreadID = *threadOverride
		if *threadOverride != channelDefaultThreadID {
			return effectiveThreadID, fmt.Sprintf("%s#t%d", channelID.String(), effectiveThreadID)
		}
	}
	return effectiveThreadID, channelID.String()
}

func deliveryAcceptsAlert(severityFilter, chKey string, msg AlertMessage) bool {
	if msg.Status == "TEST" || msg.Severity == "test" {
		return true
	}
	if (msg.Status == "RESOLVED" || msg.Severity == "ok") && msg.PartialInitialOnly {
		return channelHasPriorDelivery(msg, chKey)
	}
	filter := strings.ToLower(strings.TrimSpace(severityFilter))
	if filter != "critical" {
		return true
	}
	if msg.Status == "RESOLVED" || msg.Severity == "ok" {
		if channelHasPriorDelivery(msg, chKey) {
			return true
		}
		if msg.IncidentSeverity != "" {
			return msg.IncidentSeverity == "critical"
		}
		return DetermineSeverity(msg.Metric, msg.PeakValue) == "critical"
	}
	return resolveEffectiveSeverity(msg) == "critical"
}

func channelAcceptsAlert(ch db.AlertChannel, msg AlertMessage) bool {
	return deliveryAcceptsAlert(ch.SeverityFilter, ch.ID.String(), msg)
}

type deliveryPlan struct {
	channel        db.AlertChannel
	threadOverride *int64
	severityFilter string
}

func (e *Evaluator) sendToMatchingChannels(ctx context.Context, now time.Time, isInitialRetry bool, msg AlertMessage) {
	channels, err := e.store.ListAlertChannels(ctx)
	if err != nil {
		slog.Warn("list alert channels failed", "err", err)
		return
	}

	channelsByID := make(map[uuid.UUID]db.AlertChannel, len(channels))
	for _, ch := range channels {
		channelsByID[ch.ID] = ch
	}

	var plans []deliveryPlan
	if len(msg.DeliveryTargets) > 0 {
		plans = make([]deliveryPlan, 0, len(msg.DeliveryTargets))
		for _, dt := range msg.DeliveryTargets {
			ch, ok := channelsByID[dt.ChannelID]
			if !ok || !ch.Enabled {
				continue
			}
			plans = append(plans, deliveryPlan{
				channel:        ch,
				threadOverride: dt.ThreadIDOverride,
				severityFilter: effectiveSeverityFilter(ch.SeverityFilter, dt.SeverityFilter),
			})
		}
	} else {
		var allowed map[uuid.UUID]bool
		if len(msg.ChannelIDs) > 0 {
			allowed = make(map[uuid.UUID]bool, len(msg.ChannelIDs))
			for _, id := range msg.ChannelIDs {
				allowed[id] = true
			}
		}
		plans = make([]deliveryPlan, 0, len(channels))
		for _, ch := range channels {
			if !ch.Enabled {
				continue
			}
			if allowed != nil && !allowed[ch.ID] {
				continue
			}
			plans = append(plans, deliveryPlan{
				channel:        ch,
				severityFilter: ch.SeverityFilter,
			})
		}
	}

	sevLevel := int64(1)
	if resolveEffectiveSeverity(msg) == "critical" {
		sevLevel = 2
	}

	secretsByID := make(map[uuid.UUID]ChannelSecret, len(plans))
	failedDecrypt := make(map[uuid.UUID]bool)
	sentDedupe := make(map[string]bool, len(plans))

	newMsgIDs := make(map[string]int64)
	failed := 0

	for _, plan := range plans {
		ch := plan.channel
		sec, hasSec := secretsByID[ch.ID]
		if !hasSec {
			if failedDecrypt[ch.ID] {
				failed++
				continue
			}
			plain, err := auth.DecryptAESGCM(e.aesKey, ch.ConfigEncrypted)
			if err != nil {
				slog.Warn("decrypt channel config failed", "channel_id", ch.ID, "err", err)
				failedDecrypt[ch.ID] = true
				failed++
				continue
			}
			if err := json.Unmarshal(plain, &sec); err != nil {
				failedDecrypt[ch.ID] = true
				failed++
				continue
			}
			secretsByID[ch.ID] = sec
		}

		effectiveThreadID := sec.ThreadID
		chKey := ch.ID.String()
		if ch.Type == "telegram" {
			effectiveThreadID, chKey = deliveryStateKey(ch.ID, sec.ThreadID, plan.threadOverride)
		}

		if sentDedupe[chKey] {
			continue
		}
		if !deliveryAcceptsAlert(plan.severityFilter, chKey, msg) {
			continue
		}
		sentDedupe[chKey] = true

		firedKey := "fired:" + chKey
		escKey := "esc:" + chKey
		sevKey := "sev:" + chKey
		var replyToID, firedDone, escDone, sevDone int64
		if msg.ReplyToByChannel != nil {
			replyToID = msg.ReplyToByChannel[chKey]
			firedDone = msg.ReplyToByChannel[firedKey]
			escDone = msg.ReplyToByChannel[escKey]
			sevDone = msg.ReplyToByChannel[sevKey]
		}
		perChMsg := msg
		// If retrying an initial FIRING alert that already succeeded on this destination, skip duplicate send
		// unless severity escalated from warn -> critical before all destinations succeeded.
		if isInitialRetry && msg.Status == "FIRING" && (replyToID > 0 || firedDone > 0) {
			if sevLevel <= 1 || sevDone >= 2 {
				continue
			}
			perChMsg.Status = "ESCALATED"
		}
		// If retrying an ESCALATED alert that already succeeded on this destination, skip duplicate send.
		if perChMsg.Status == "ESCALATED" && (escDone > 0 || sevDone >= 2) {
			continue
		}

		var sendErr error
		switch ch.Type {
		case "telegram":
			// Only thread onto existing message when this is a follow-up (ESCALATED, reminder, or RESOLVED).
			effectiveReplyID := replyToID
			if perChMsg.Status == "FIRING" && perChMsg.DurationSec == 0 {
				effectiveReplyID = 0
			}
			var sentID int64
			sentID, sendErr = e.notifier.SendTelegramWithReply(ctx, sec.BotToken, sec.ChatID, effectiveThreadID, effectiveReplyID, perChMsg)
			if sendErr == nil && sentID > 0 && replyToID == 0 && perChMsg.Status != "RESOLVED" {
				newMsgIDs[chKey] = sentID
			}
		case "webhook":
			sendErr = e.notifier.SendWebhook(ctx, sec.WebhookURL, perChMsg)
		default:
			continue
		}

		if sendErr != nil {
			slog.Warn("send alert failed", "channel_type", ch.Type, "channel_id", ch.ID, "thread_id", effectiveThreadID, "err", sendErr)
			failed++
			continue
		}
		if perChMsg.Status == "FIRING" {
			newMsgIDs[firedKey] = 1
		} else if perChMsg.Status == "ESCALATED" {
			newMsgIDs[escKey] = 1
		}
		if perChMsg.Status != "RESOLVED" && sevLevel > sevDone {
			newMsgIDs[sevKey] = sevLevel
		}
	}

	if msg.IncidentID != uuid.Nil && msg.Status != "RESOLVED" {
		merged := make(map[string]int64)
		for k, v := range msg.ReplyToByChannel {
			merged[k] = v
		}
		for k, v := range newMsgIDs {
			merged[k] = v
		}
		if failed == 0 {
			_ = e.store.MarkIncidentNotified(ctx, msg.IncidentID, msg.Severity, now, merged)
		} else if len(newMsgIDs) > 0 {
			_ = e.store.MarkIncidentNotified(ctx, msg.IncidentID, "", time.Time{}, merged)
		}
	}
}
