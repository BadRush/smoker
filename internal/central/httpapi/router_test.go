package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"smoker/internal/central/alerts"
	"smoker/internal/central/auth"
	"smoker/internal/central/config"
	"smoker/internal/central/db"
	"smoker/internal/central/ha"
	"smoker/internal/central/ingest"
	"smoker/internal/central/wshub"
	"smoker/internal/protocol"
)

type fakeHub struct {
	updatedProbes   []db.Probe
	broadcastEvents []protocol.LiveEvent
	tvAllowUnauth   *bool
	tvKioskToken    *string
	runtimeStats    wshub.HubRuntimeStats
}

func (h *fakeHub) HandleProbeWS(http.ResponseWriter, *http.Request) {}
func (h *fakeHub) HandleLiveWS(http.ResponseWriter, *http.Request)  {}
func (h *fakeHub) SyncAllProbes(context.Context)                    {}
func (h *fakeHub) UpdateProbeMeta(probe db.Probe) {
	h.updatedProbes = append(h.updatedProbes, probe)
}
func (h *fakeHub) SendRunMTR(context.Context, db.Target, *uuid.UUID) ([]string, error) {
	return nil, nil
}
func (h *fakeHub) BroadcastUI(_ string, ev protocol.LiveEvent) {
	h.broadcastEvents = append(h.broadcastEvents, ev)
}
func (h *fakeHub) SetNocTVAllowUnauth(allow bool) {
	h.tvAllowUnauth = &allow
}
func (h *fakeHub) SetNocTVKioskToken(token string) {
	h.tvKioskToken = &token
}
func (h *fakeHub) RuntimeStats() wshub.HubRuntimeStats {
	return h.runtimeStats
}

type fakeIncidentStateClearer struct {
	cleared []struct {
		ruleID   uuid.UUID
		targetID *uuid.UUID
	}
}

func (c *fakeIncidentStateClearer) ClearIncidentState(ruleID uuid.UUID, targetID *uuid.UUID) {
	c.cleared = append(c.cleared, struct {
		ruleID   uuid.UUID
		targetID *uuid.UUID
	}{ruleID: ruleID, targetID: targetID})
}

type fakeStore struct {
	adminHash        string
	groups           []db.TargetGroup
	batchSeriesCalls int
	lastBatchIDs     []uuid.UUID
	lastBatchWin     db.SeriesWindow
	targets          []db.Target
	probes           []db.Probe
	alertRules         []db.AlertRule
	alertChannels      []db.AlertChannel
	notificationRoutes []db.NotificationRoute
	incidents          []db.Incident
	brandName        string
	alertingDisabled bool
	settings         *db.SystemSettings
	tvPresets        []db.TVPreset
	clusterDBStats   db.ClusterDBStats
}

func (f *fakeStore) GetClusterDBStats(context.Context, int64) (db.ClusterDBStats, error) {
	return f.clusterDBStats, nil
}

func (f *fakeStore) Ping(context.Context) error { return nil }
func (f *fakeStore) GetAdminByUsername(_ context.Context, u string) (db.AdminUser, error) {
	if u != "admin" {
		return db.AdminUser{}, db.ErrNotFound
	}
	return db.AdminUser{Username: "admin", PasswordHash: f.adminHash}, nil
}
func (f *fakeStore) UpdateAdminPassword(context.Context, string, string) error { return nil }
func (f *fakeStore) ListProbes(context.Context) ([]db.Probe, error)           { return f.probes, nil }
func (f *fakeStore) CreateProbe(_ context.Context, name, loc, isp, _ string) (db.Probe, error) {
	p := db.Probe{
		ID:            uuid.New(),
		Name:          name,
		LocationLabel: loc,
		ISPAsn:        isp,
		Status:        "offline",
		CreatedAt:     time.Now().UTC(),
	}
	f.probes = append(f.probes, p)
	return p, nil
}
func (f *fakeStore) UpdateProbe(_ context.Context, id uuid.UUID, name, loc, isp string) (db.Probe, error) {
	for i, p := range f.probes {
		if p.ID == id {
			p.Name = name
			p.LocationLabel = loc
			p.ISPAsn = isp
			f.probes[i] = p
			return p, nil
		}
	}
	return db.Probe{}, db.ErrNotFound
}
func (f *fakeStore) RotateProbeToken(context.Context, uuid.UUID, string) (db.Probe, error) {
	return db.Probe{}, nil
}
func (f *fakeStore) DeleteProbe(_ context.Context, id uuid.UUID) error {
	var blocking []string
	for _, t := range f.targets {
		if !t.AssignAllProbes {
			for _, pid := range t.ProbeIDs {
				if pid == id {
					blocking = append(blocking, t.Name)
					break
				}
			}
		}
	}
	if len(blocking) > 0 {
		return &db.ProbeInUseError{TargetNames: blocking}
	}
	return nil
}
func (f *fakeStore) ListGroups(context.Context) ([]db.TargetGroup, error) {
	if f.groups == nil {
		return []db.TargetGroup{}, nil
	}
	return f.groups, nil
}
func (f *fakeStore) CreateGroup(_ context.Context, name string, parentID *uuid.UUID, desc string, sortOrder int, defaultChannelIDs []uuid.UUID) (db.TargetGroup, error) {
	if defaultChannelIDs == nil {
		defaultChannelIDs = []uuid.UUID{}
	}
	g := db.TargetGroup{
		ID:                uuid.New(),
		ParentID:          parentID,
		Name:              name,
		Description:       desc,
		SortOrder:         sortOrder,
		DefaultChannelIDs: defaultChannelIDs,
		CreatedAt:         time.Now().UTC(),
	}
	f.groups = append(f.groups, g)
	return g, nil
}
func (f *fakeStore) UpdateGroup(_ context.Context, id uuid.UUID, name string, parentID *uuid.UUID, desc string, sortOrder int, defaultChannelIDs []uuid.UUID) (db.TargetGroup, error) {
	if defaultChannelIDs == nil {
		defaultChannelIDs = []uuid.UUID{}
	}
	for i, g := range f.groups {
		if g.ID == id {
			g.Name = name
			g.ParentID = parentID
			g.Description = desc
			g.SortOrder = sortOrder
			g.DefaultChannelIDs = defaultChannelIDs
			f.groups[i] = g
			return g, nil
		}
	}
	return db.TargetGroup{}, db.ErrNotFound
}
func (f *fakeStore) DeleteGroup(ctx context.Context, id uuid.UUID) error {
	return f.DeleteGroupWithReassign(ctx, id, nil)
}
func (f *fakeStore) DeleteGroupWithReassign(_ context.Context, id uuid.UUID, reassignTo *uuid.UUID) error {
	idx := -1
	for i, g := range f.groups {
		if g.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return db.ErrNotFound
	}
	if reassignTo != nil {
		foundDest := false
		for _, g := range f.groups {
			if g.ID == *reassignTo {
				foundDest = true
				break
			}
		}
		if !foundDest {
			return db.ErrNotFound
		}
	}
	for i := range f.targets {
		if f.targets[i].GroupID != nil && *f.targets[i].GroupID == id {
			if reassignTo != nil {
				cp := *reassignTo
				f.targets[i].GroupID = &cp
			} else {
				f.targets[i].GroupID = nil
			}
		}
	}
	f.groups = append(f.groups[:idx], f.groups[idx+1:]...)
	return nil
}
func (f *fakeStore) SetGroupTargets(_ context.Context, groupID uuid.UUID, targetIDs []uuid.UUID) (int64, error) {
	found := false
	for _, g := range f.groups {
		if g.ID == groupID {
			found = true
			break
		}
	}
	if !found {
		return 0, db.ErrNotFound
	}
	want := make(map[uuid.UUID]bool, len(targetIDs))
	for _, tid := range targetIDs {
		want[tid] = true
	}
	var assigned int64
	for i := range f.targets {
		if want[f.targets[i].ID] {
			cp := groupID
			f.targets[i].GroupID = &cp
			assigned++
		} else if f.targets[i].GroupID != nil && *f.targets[i].GroupID == groupID {
			f.targets[i].GroupID = nil
		}
	}
	return assigned, nil
}
func (f *fakeStore) SetGroupMute(_ context.Context, groupID uuid.UUID, mutedUntil *time.Time) (int64, error) {
	found := false
	for _, g := range f.groups {
		if g.ID == groupID {
			found = true
			break
		}
	}
	if !found {
		return 0, db.ErrNotFound
	}
	var updated int64
	for i := range f.targets {
		if f.targets[i].GroupID != nil && *f.targets[i].GroupID == groupID {
			f.targets[i].MutedUntil = mutedUntil
			updated++
		}
	}
	return updated, nil
}
func (f *fakeStore) SetGroupAlertingEnabled(_ context.Context, groupID uuid.UUID, enabled bool) (int64, error) {
	found := false
	for _, g := range f.groups {
		if g.ID == groupID {
			found = true
			break
		}
	}
	if !found {
		return 0, db.ErrNotFound
	}
	var updated int64
	targetInGroup := make(map[uuid.UUID]bool)
	for i := range f.targets {
		if f.targets[i].GroupID != nil && *f.targets[i].GroupID == groupID {
			f.targets[i].AlertsEnabled = enabled
			targetInGroup[f.targets[i].ID] = true
			updated++
		}
	}
	if !enabled {
		now := time.Now().UTC()
		for j, inc := range f.incidents {
			if inc.Status == "open" && inc.TargetID != nil && targetInGroup[*inc.TargetID] {
				inc.Status = "resolved"
				inc.ResolvedAt = &now
				f.incidents[j] = inc
			}
		}
	}
	return updated, nil
}
func (f *fakeStore) ListTargets(context.Context) ([]db.Target, error) {
	return f.targets, nil
}
func (f *fakeStore) GetTarget(_ context.Context, id uuid.UUID) (db.Target, error) {
	for _, t := range f.targets {
		if t.ID == id {
			return t, nil
		}
	}
	return db.Target{}, db.ErrNotFound
}
func (f *fakeStore) CreateTarget(_ context.Context, in db.TargetInput) (db.Target, error) {
	probeIDs := in.ProbeIDs
	if probeIDs == nil {
		probeIDs = []uuid.UUID{}
	}
	overrides := in.ProbeLatencyOverrides
	if overrides == nil {
		overrides = map[string]int{}
	}
	t := db.Target{
		ID:                    uuid.New(),
		Name:                  in.Name,
		Host:                  in.Host,
		ProbeType:             in.ProbeType,
		IntervalSec:           in.IntervalSec,
		TimeoutMs:             in.TimeoutMs,
		Enabled:               in.Enabled,
		AlertsEnabled:         in.AlertsEnabled,
		AssignAllProbes:       in.AssignAllProbes,
		ProbeIDs:              probeIDs,
		ProbeLatencyOverrides: overrides,
		CreatedAt:             time.Now().UTC(),
		UpdatedAt:             time.Now().UTC(),
	}
	f.targets = append(f.targets, t)
	return t, nil
}
func (f *fakeStore) UpdateTarget(_ context.Context, id uuid.UUID, in db.TargetInput) (db.Target, error) {
	for i, existing := range f.targets {
		if existing.ID == id {
			probeIDs := in.ProbeIDs
			if probeIDs == nil {
				probeIDs = []uuid.UUID{}
			}
			existing.Name = in.Name
			existing.Host = in.Host
			existing.ProbeType = in.ProbeType
			existing.Enabled = in.Enabled
			existing.AlertsEnabled = in.AlertsEnabled
			existing.AssignAllProbes = in.AssignAllProbes
			existing.ProbeIDs = probeIDs
			existing.ProbeLatencyOverrides = in.ProbeLatencyOverrides
			f.targets[i] = existing
			if !in.AlertsEnabled {
				now := time.Now().UTC()
				for j, inc := range f.incidents {
					if inc.Status == "open" && inc.TargetID != nil && *inc.TargetID == id {
						inc.Status = "resolved"
						inc.ResolvedAt = &now
						f.incidents[j] = inc
					}
				}
			}
			return existing, nil
		}
	}
	return db.Target{}, db.ErrNotFound
}
func (f *fakeStore) SetTargetMute(_ context.Context, id uuid.UUID, mutedUntil *time.Time) (db.Target, error) {
	for i, existing := range f.targets {
		if existing.ID == id {
			existing.MutedUntil = mutedUntil
			f.targets[i] = existing
			return existing, nil
		}
	}
	return db.Target{}, db.ErrNotFound
}
func (f *fakeStore) DeleteTarget(context.Context, uuid.UUID) error { return nil }
func (f *fakeStore) SeedPublicMonitors(context.Context, bool) (db.SeedResult, error) {
	return db.SeedResult{GroupsCreated: 2, TargetsCreated: 18}, nil
}
func (f *fakeStore) QueryTargetSeries(ctx context.Context, id uuid.UUID, rangeKey string) (db.TargetSeriesResponse, error) {
	return f.QueryTargetSeriesWindow(ctx, id, db.SeriesWindow{RangeKey: rangeKey})
}
func (f *fakeStore) QueryTargetSeriesWindow(_ context.Context, id uuid.UUID, win db.SeriesWindow) (db.TargetSeriesResponse, error) {
	rangeKey := win.RangeKey
	if rangeKey == "" {
		rangeKey = "5m"
	}
	var fromUnix, toUnix *int64
	if win.IsCustom() {
		rangeKey = "custom"
		fSec := win.From.Unix()
		tSec := win.To.Unix()
		fromUnix = &fSec
		toUnix = &tSec
	}
	for _, tgt := range f.targets {
		if tgt.ID == id {
			series := make([]db.ProbeSeries, 0, len(f.probes))
			for _, p := range f.probes {
				series = append(series, db.ProbeSeries{
					ProbeID:       p.ID,
					ProbeName:     p.Name,
					LocationLabel: p.LocationLabel,
				})
			}
			return db.TargetSeriesResponse{
				Target:    tgt,
				Range:     rangeKey,
				BucketSec: 1,
				FromUnix:  fromUnix,
				ToUnix:    toUnix,
				Series:    series,
			}, nil
		}
	}
	return db.TargetSeriesResponse{}, nil
}
func (f *fakeStore) QueryBatchTargetSeries(ctx context.Context, ids []uuid.UUID, rangeKey string) (db.BatchSeriesResponse, error) {
	return f.QueryBatchTargetSeriesWindow(ctx, ids, db.SeriesWindow{RangeKey: rangeKey})
}
func (f *fakeStore) QueryBatchTargetSeriesWindow(_ context.Context, ids []uuid.UUID, win db.SeriesWindow) (db.BatchSeriesResponse, error) {
	f.batchSeriesCalls++
	f.lastBatchIDs = append([]uuid.UUID(nil), ids...)
	f.lastBatchWin = win
	rangeKey := win.RangeKey
	if rangeKey == "" {
		rangeKey = "3h"
	}
	var fromUnix, toUnix *int64
	if win.IsCustom() {
		rangeKey = "custom"
		fSec := win.From.Unix()
		tSec := win.To.Unix()
		fromUnix = &fSec
		toUnix = &tSec
	}
	want := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	out := make(map[string][]db.ProbeSeries)
	for _, tgt := range f.targets {
		if !tgt.Enabled {
			continue
		}
		if len(want) > 0 && !want[tgt.ID] {
			continue
		}
		out[tgt.ID.String()] = []db.ProbeSeries{}
	}
	return db.BatchSeriesResponse{
		Range:     rangeKey,
		BucketSec: 30,
		FromUnix:  fromUnix,
		ToUnix:    toUnix,
		Targets:   out,
	}, nil
}
func (f *fakeStore) ListMTRSnapshots(context.Context, uuid.UUID, int) ([]db.MTRSnapshot, error) {
	return []db.MTRSnapshot{}, nil
}
func (f *fakeStore) ListAlertRules(context.Context) ([]db.AlertRule, error) { return f.alertRules, nil }
func (f *fakeStore) CreateAlertRule(_ context.Context, in db.AlertRuleInput) (db.AlertRule, error) {
	chIDs := in.ChannelIDs
	if chIDs == nil {
		chIDs = []uuid.UUID{}
	}
	r := db.AlertRule{
		ID:              uuid.New(),
		Name:            in.Name,
		TargetID:        in.TargetID,
		GroupID:         in.GroupID,
		Metric:          in.Metric,
		ThresholdValue:  in.ThresholdValue,
		DurationSec:     in.DurationSec,
		QuorumMinProbes: in.QuorumMinProbes,
		CooldownSec:     in.CooldownSec,
		ConfirmSec:      in.ConfirmSec,
		RecoverSec:      in.RecoverSec,
		ChannelIDs:      chIDs,
		Enabled:         in.Enabled,
		CreatedAt:       time.Now().UTC(),
	}
	f.alertRules = append(f.alertRules, r)
	return r, nil
}
func (f *fakeStore) UpdateAlertRule(_ context.Context, id uuid.UUID, in db.AlertRuleInput) (db.AlertRule, error) {
	for i, existing := range f.alertRules {
		if existing.ID == id {
			chIDs := in.ChannelIDs
			if chIDs == nil {
				chIDs = []uuid.UUID{}
			}
			existing.Name = in.Name
			existing.TargetID = in.TargetID
			existing.GroupID = in.GroupID
			existing.Metric = in.Metric
			existing.ThresholdValue = in.ThresholdValue
			existing.DurationSec = in.DurationSec
			existing.QuorumMinProbes = in.QuorumMinProbes
			existing.CooldownSec = in.CooldownSec
			existing.ConfirmSec = in.ConfirmSec
			existing.RecoverSec = in.RecoverSec
			existing.ChannelIDs = chIDs
			existing.Enabled = in.Enabled
			f.alertRules[i] = existing
			return existing, nil
		}
	}
	return db.AlertRule{}, db.ErrNotFound
}
func (f *fakeStore) DeleteAlertRule(context.Context, uuid.UUID) error { return nil }
func (f *fakeStore) ListAlertChannels(context.Context) ([]db.AlertChannel, error) {
	return f.alertChannels, nil
}
func (f *fakeStore) GetAlertChannel(_ context.Context, id uuid.UUID) (db.AlertChannel, error) {
	for _, ch := range f.alertChannels {
		if ch.ID == id {
			return ch, nil
		}
	}
	return db.AlertChannel{}, db.ErrNotFound
}
func (f *fakeStore) CreateAlertChannel(_ context.Context, chType, name string, enc []byte, hint, severityFilter string, enabled bool) (db.AlertChannel, error) {
	if severityFilter == "" {
		severityFilter = "all"
	}
	ch := db.AlertChannel{
		ID:              uuid.New(),
		Type:            chType,
		Name:            name,
		ConfigEncrypted: enc,
		ConfigHint:      hint,
		SeverityFilter:  severityFilter,
		Enabled:         enabled,
		CreatedAt:       time.Now().UTC(),
	}
	f.alertChannels = append(f.alertChannels, ch)
	return ch, nil
}
func (f *fakeStore) UpdateAlertChannel(_ context.Context, id uuid.UUID, name string, enc []byte, hint, severityFilter string, enabled bool) (db.AlertChannel, error) {
	for i, ch := range f.alertChannels {
		if ch.ID == id {
			ch.Name = name
			ch.ConfigEncrypted = enc
			ch.ConfigHint = hint
			if severityFilter != "" {
				ch.SeverityFilter = severityFilter
			}
			ch.Enabled = enabled
			f.alertChannels[i] = ch
			return ch, nil
		}
	}
	return db.AlertChannel{}, db.ErrNotFound
}
func (f *fakeStore) DeleteAlertChannel(_ context.Context, id uuid.UUID) (db.DeleteChannelResult, error) {
	idx := -1
	for i, ch := range f.alertChannels {
		if ch.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return db.DeleteChannelResult{}, db.ErrNotFound
	}
	res := db.DeleteChannelResult{
		Deleted:           true,
		DisabledRuleNames: []string{},
	}
	for i, g := range f.groups {
		filtered := make([]uuid.UUID, 0, len(g.DefaultChannelIDs))
		removed := false
		for _, cid := range g.DefaultChannelIDs {
			if cid == id {
				removed = true
				continue
			}
			filtered = append(filtered, cid)
		}
		if removed {
			g.DefaultChannelIDs = filtered
			f.groups[i] = g
			res.UpdatedGroupCount++
		}
	}
	for i, r := range f.alertRules {
		filtered := make([]uuid.UUID, 0, len(r.ChannelIDs))
		removed := false
		for _, cid := range r.ChannelIDs {
			if cid == id {
				removed = true
				continue
			}
			filtered = append(filtered, cid)
		}
		if removed {
			r.ChannelIDs = filtered
			if len(filtered) == 0 && r.Enabled {
				r.Enabled = false
				res.DisabledRuleNames = append(res.DisabledRuleNames, r.Name)
			}
			f.alertRules[i] = r
			res.UpdatedRuleCount++
		}
	}
	keptRoutes := make([]db.NotificationRoute, 0, len(f.notificationRoutes))
	for _, nr := range f.notificationRoutes {
		if nr.ChannelID == id {
			res.AffectedRoutesCount++
			continue
		}
		keptRoutes = append(keptRoutes, nr)
	}
	f.notificationRoutes = keptRoutes
	f.alertChannels = append(f.alertChannels[:idx], f.alertChannels[idx+1:]...)
	return res, nil
}
func (f *fakeStore) ListNotificationRoutes(context.Context) ([]db.NotificationRoute, error) {
	if f.notificationRoutes == nil {
		return []db.NotificationRoute{}, nil
	}
	return append([]db.NotificationRoute(nil), f.notificationRoutes...), nil
}
func (f *fakeStore) GetNotificationRoute(_ context.Context, id uuid.UUID) (db.NotificationRoute, error) {
	for _, nr := range f.notificationRoutes {
		if nr.ID == id {
			return nr, nil
		}
	}
	return db.NotificationRoute{}, db.ErrNotFound
}
func (f *fakeStore) CreateNotificationRoute(_ context.Context, in db.NotificationRouteInput) (db.NotificationRoute, error) {
	now := time.Now().UTC()
	nr := db.NotificationRoute{
		ID:               uuid.New(),
		ScopeType:        in.ScopeType,
		TargetID:         in.TargetID,
		GroupID:          in.GroupID,
		ChannelID:        in.ChannelID,
		TelegramThreadID: in.TelegramThreadID,
		TopicLabel:       in.TopicLabel,
		SeverityFilter:   in.SeverityFilter,
		Enabled:          in.Enabled,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	f.notificationRoutes = append(f.notificationRoutes, nr)
	return nr, nil
}
func (f *fakeStore) UpdateNotificationRoute(_ context.Context, id uuid.UUID, in db.NotificationRouteInput) (db.NotificationRoute, error) {
	for i, nr := range f.notificationRoutes {
		if nr.ID == id {
			nr.ScopeType = in.ScopeType
			nr.TargetID = in.TargetID
			nr.GroupID = in.GroupID
			nr.ChannelID = in.ChannelID
			nr.TelegramThreadID = in.TelegramThreadID
			nr.TopicLabel = in.TopicLabel
			nr.SeverityFilter = in.SeverityFilter
			nr.Enabled = in.Enabled
			nr.UpdatedAt = time.Now().UTC()
			f.notificationRoutes[i] = nr
			return nr, nil
		}
	}
	return db.NotificationRoute{}, db.ErrNotFound
}
func (f *fakeStore) DeleteNotificationRoute(_ context.Context, id uuid.UUID) error {
	for i, nr := range f.notificationRoutes {
		if nr.ID == id {
			f.notificationRoutes = append(f.notificationRoutes[:i], f.notificationRoutes[i+1:]...)
			return nil
		}
	}
	return db.ErrNotFound
}
func (f *fakeStore) ListIncidents(context.Context, int) ([]db.Incident, error) {
	return f.incidents, nil
}
func (f *fakeStore) AcknowledgeIncident(_ context.Context, id uuid.UUID, ackBy string, now time.Time) (db.Incident, error) {
	for i, inc := range f.incidents {
		if inc.ID == id && inc.Status == "open" {
			t := now
			inc.AcknowledgedAt = &t
			inc.AcknowledgedBy = ackBy
			f.incidents[i] = inc
			return inc, nil
		}
	}
	return db.Incident{}, db.ErrNotFound
}
func (f *fakeStore) CloseIncidentByID(_ context.Context, id uuid.UUID, closedBy string, now time.Time) (db.Incident, error) {
	for i, inc := range f.incidents {
		if inc.ID == id && inc.Status == "open" {
			t := now
			inc.Status = "resolved"
			inc.ResolvedAt = &t
			inc.Summary = "Manually closed by " + closedBy
			f.incidents[i] = inc
			return inc, nil
		}
	}
	return db.Incident{}, db.ErrNotFound
}
func (f *fakeStore) ClearIncidents(_ context.Context, includeOpen bool) (int64, error) {
	if includeOpen {
		n := int64(len(f.incidents))
		f.incidents = nil
		return n, nil
	}
	kept := make([]db.Incident, 0, len(f.incidents))
	var deleted int64
	for _, inc := range f.incidents {
		if inc.Status == "resolved" {
			deleted++
			continue
		}
		kept = append(kept, inc)
	}
	f.incidents = kept
	return deleted, nil
}
func (f *fakeStore) CountOpenIncidents(context.Context) (int, error) {
	n := 0
	for _, inc := range f.incidents {
		if inc.Status == "open" {
			n++
		}
	}
	return n, nil
}
func (f *fakeStore) ensureSettings() *db.SystemSettings {
	if f.settings == nil {
		f.settings = &db.SystemSettings{
			RawRetentionDays:          14,
			AggRetentionDays:          730,
			DefaultQuorumMin:          2,
			BrandName:                 f.brandName,
			AlertingEnabled:           !f.alertingDisabled,
			DefaultConfirmCriticalSec: 25,
			DefaultConfirmWarnSec:     60,
			DefaultRecoverSec:         45,
			UpdatedAt:                 time.Now().UTC(),
		}
	} else {
		f.settings.BrandName = f.brandName
		f.settings.AlertingEnabled = !f.alertingDisabled
	}
	return f.settings
}
func (f *fakeStore) GetSettings(context.Context) (db.SystemSettings, error) {
	return *f.ensureSettings(), nil
}
func (f *fakeStore) SetAlertingEnabled(_ context.Context, enabled bool) (db.SystemSettings, error) {
	f.alertingDisabled = !enabled
	st := f.ensureSettings()
	st.AlertingEnabled = enabled
	st.UpdatedAt = time.Now().UTC()
	return *st, nil
}
func (f *fakeStore) UpdateSettings(_ context.Context, in db.SettingsUpdateInput) (db.SystemSettings, error) {
	st := f.ensureSettings()
	if in.RawRetentionDays != nil {
		st.RawRetentionDays = *in.RawRetentionDays
	}
	if in.AggRetentionDays != nil {
		st.AggRetentionDays = *in.AggRetentionDays
	}
	if in.DefaultQuorumMin != nil {
		st.DefaultQuorumMin = *in.DefaultQuorumMin
	}
	if in.BrandName != nil {
		st.BrandName = *in.BrandName
		f.brandName = *in.BrandName
	}
	if in.AlertingEnabled != nil {
		st.AlertingEnabled = *in.AlertingEnabled
		f.alertingDisabled = !*in.AlertingEnabled
	}
	if in.PublicBaseURL != nil {
		st.PublicBaseURL = *in.PublicBaseURL
	}
	if in.AlertTimezone != nil {
		st.AlertTimezone = *in.AlertTimezone
	}
	if in.AlertLinkMode != nil {
		st.AlertLinkMode = *in.AlertLinkMode
	}
	if in.ShareLinkTTLHours != nil {
		st.ShareLinkTTLHours = *in.ShareLinkTTLHours
	}
	if in.DefaultConfirmCriticalSec != nil {
		st.DefaultConfirmCriticalSec = *in.DefaultConfirmCriticalSec
	}
	if in.DefaultConfirmWarnSec != nil {
		st.DefaultConfirmWarnSec = *in.DefaultConfirmWarnSec
	}
	if in.DefaultRecoverSec != nil {
		st.DefaultRecoverSec = *in.DefaultRecoverSec
	}
	if in.NocTVAllowUnauth != nil {
		v := *in.NocTVAllowUnauth
		st.NocTVAllowUnauth = &v
	}
	if in.UpdateTVKioskToken {
		st.NocTVKioskTokenEnc = in.NocTVKioskTokenEnc
	}
	st.UpdatedAt = time.Now().UTC()
	return *st, nil
}
func (f *fakeStore) UpdateSettingsAndRetention(ctx context.Context, rawDays, aggDays, defaultQuorum int, brandName string, alertingEnabled *bool) (db.SystemSettings, error) {
	return f.UpdateSettings(ctx, db.SettingsUpdateInput{
		RawRetentionDays: &rawDays,
		AggRetentionDays: &aggDays,
		DefaultQuorumMin: &defaultQuorum,
		BrandName:        &brandName,
		AlertingEnabled:  alertingEnabled,
	})
}
func (f *fakeStore) ListTVPresets(context.Context) ([]db.TVPreset, error) {
	out := make([]db.TVPreset, 0, len(f.tvPresets))
	for _, p := range f.tvPresets {
		if p.IsDefault {
			out = append(out, p)
		}
	}
	for _, p := range f.tvPresets {
		if !p.IsDefault {
			out = append(out, p)
		}
	}
	return out, nil
}
func (f *fakeStore) CreateTVPreset(_ context.Context, in db.TVPresetInput) (db.TVPreset, error) {
	for _, existing := range f.tvPresets {
		if existing.Slug == in.Slug {
			return db.TVPreset{}, db.ErrConflict
		}
	}
	if in.IsDefault {
		for i := range f.tvPresets {
			f.tvPresets[i].IsDefault = false
		}
	}
	now := time.Now().UTC()
	p := db.TVPreset{
		ID:        uuid.New(),
		Slug:      in.Slug,
		Name:      in.Name,
		Config:    in.Config,
		IsDefault: in.IsDefault,
		CreatedAt: now,
		UpdatedAt: now,
	}
	f.tvPresets = append(f.tvPresets, p)
	return p, nil
}
func (f *fakeStore) UpdateTVPreset(_ context.Context, id uuid.UUID, in db.TVPresetInput) (db.TVPreset, error) {
	for _, existing := range f.tvPresets {
		if existing.ID != id && existing.Slug == in.Slug {
			return db.TVPreset{}, db.ErrConflict
		}
	}
	if in.IsDefault {
		for i := range f.tvPresets {
			if f.tvPresets[i].ID != id {
				f.tvPresets[i].IsDefault = false
			}
		}
	}
	for i, existing := range f.tvPresets {
		if existing.ID == id {
			existing.Slug = in.Slug
			existing.Name = in.Name
			existing.Config = in.Config
			existing.IsDefault = in.IsDefault
			existing.UpdatedAt = time.Now().UTC()
			f.tvPresets[i] = existing
			return existing, nil
		}
	}
	return db.TVPreset{}, db.ErrNotFound
}
func (f *fakeStore) DeleteTVPreset(_ context.Context, id uuid.UUID) error {
	for i, existing := range f.tvPresets {
		if existing.ID == id {
			f.tvPresets = append(f.tvPresets[:i], f.tvPresets[i+1:]...)
			return nil
		}
	}
	return db.ErrNotFound
}

func TestRouterAuthAndTargetValidation(t *testing.T) {
	t.Parallel()
	hash, err := auth.HashPassword("supersecret123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	store := &fakeStore{adminHash: hash}
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
	}
	router := NewRouter(Dependencies{
		Config: cfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		AESKey: auth.DeriveAESKey(cfg.AppEncryptionKey),
	})

	// 1. Unauthenticated protected route -> 401
	req := httptest.NewRequest(http.MethodGet, "/api/targets", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/targets unauth = %d, want 401", rec.Code)
	}

	// 2. Wrong password -> 401
	badLogin := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"wrong"}`))
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badLogin)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("bad login = %d, want 401", badRec.Code)
	}

	// 3. Valid login -> 200 + HttpOnly cookie
	goodLogin := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	goodRec := httptest.NewRecorder()
	router.ServeHTTP(goodRec, goodLogin)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("good login = %d, want 200", goodRec.Code)
	}
	cookies := goodRec.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly session cookie")
	}

	// 4. Validation error -> 400 Problem Details
	invalidTarget := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{"name":"Bad","host":"1.1.1.1","probe_type":"tcp","port_or_path":"notaport"}`))
	invalidTarget.AddCookie(cookies[0])
	invRec := httptest.NewRecorder()
	router.ServeHTTP(invRec, invalidTarget)
	if invRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid target = %d, want 400", invRec.Code)
	}

	// 5. Valid target creation -> 201
	validTarget := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{"name":"Cloudflare","host":"1.1.1.1","probe_type":"icmp"}`))
	validTarget.AddCookie(cookies[0])
	valRec := httptest.NewRecorder()
	router.ServeHTTP(valRec, validTarget)
	if valRec.Code != http.StatusCreated {
		t.Fatalf("valid target = %d, want 201 (%s)", valRec.Code, valRec.Body.String())
	}
	var created db.Target
	if err := json.Unmarshal(valRec.Body.Bytes(), &created); err != nil || created.Name != "Cloudflare" {
		t.Fatalf("unexpected target json: %s", valRec.Body.String())
	}

	// 5b. Valid IPv6 target creation (icmp6) -> 201, and IPv4 literal with icmp6 -> 400
	v6Target := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{"name":"Google DNSv6","host":"2001:4860:4860::8888","probe_type":"icmp6"}`))
	v6Target.AddCookie(cookies[0])
	v6Rec := httptest.NewRecorder()
	router.ServeHTTP(v6Rec, v6Target)
	if v6Rec.Code != http.StatusCreated {
		t.Fatalf("valid icmp6 target = %d, want 201 (%s)", v6Rec.Code, v6Rec.Body.String())
	}

	mismatchV6 := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{"name":"Mismatch","host":"8.8.8.8","probe_type":"icmp6"}`))
	mismatchV6.AddCookie(cookies[0])
	mmRec := httptest.NewRecorder()
	router.ServeHTTP(mmRec, mismatchV6)
	if mmRec.Code != http.StatusBadRequest {
		t.Fatalf("ipv4 literal with icmp6 = %d, want 400", mmRec.Code)
	}

	// 6. Seed public presets -> 200
	presetReq := httptest.NewRequest(http.MethodPost, "/api/targets/presets", nil)
	presetReq.AddCookie(cookies[0])
	presetRec := httptest.NewRecorder()
	router.ServeHTTP(presetRec, presetReq)
	if presetRec.Code != http.StatusOK {
		t.Fatalf("presets = %d, want 200 (%s)", presetRec.Code, presetRec.Body.String())
	}
	var seedRes db.SeedResult
	if err := json.Unmarshal(presetRec.Body.Bytes(), &seedRes); err != nil || seedRes.TargetsCreated != 18 {
		t.Fatalf("unexpected seed result: %s", presetRec.Body.String())
	}
}

func TestTVMatrixEndpointAuthGuard(t *testing.T) {
	hash, _ := auth.HashPassword("supersecret123")
	store := &fakeStore{
		adminHash: hash,
		targets: []db.Target{
			{ID: uuid.New(), Name: "Active Core", Host: "1.1.1.1", ProbeType: "icmp", Enabled: true},
			{ID: uuid.New(), Name: "Paused Lab", Host: "192.0.2.1", ProbeType: "icmp", Enabled: false},
		},
	}

	// Case 1: NocTVAllowUnauth = false rejects unauthenticated request
	lockedCfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-min-32-characters",
		AppEncryptionKey: "test-enc-secret-min-32-characters",
		NocTVAllowUnauth: false,
	}
	lockedRouter := NewRouter(Dependencies{
		Config: lockedCfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		AESKey: auth.DeriveAESKey(lockedCfg.AppEncryptionKey),
	})

	req1 := httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil)
	rec1 := httptest.NewRecorder()
	lockedRouter.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/tv/matrix when NocTVAllowUnauth=false got %d, want 401", rec1.Code)
	}

	// Case 2: NocTVAllowUnauth = true serves read-only snapshot with only enabled targets
	openCfg := lockedCfg
	openCfg.NocTVAllowUnauth = true
	openRouter := NewRouter(Dependencies{
		Config: openCfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		AESKey: auth.DeriveAESKey(openCfg.AppEncryptionKey),
	})

	req2 := httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil)
	rec2 := httptest.NewRecorder()
	openRouter.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/matrix when NocTVAllowUnauth=true got %d, want 200", rec2.Code)
	}
	var payload struct {
		Targets []db.Target `json:"targets"`
		IsAdmin bool        `json:"is_admin"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode tv matrix failed: %v", err)
	}
	if len(payload.Targets) != 1 || payload.Targets[0].Name != "Active Core" || payload.IsAdmin {
		t.Fatalf("expected only 1 enabled target 'Active Core' and is_admin=false, got %+v", payload)
	}

	// Unauthenticated POST /api/targets/{id}/simulate must be rejected (401) even when NocTVAllowUnauth=true
	simReq := httptest.NewRequest(http.MethodPost, "/api/targets/"+payload.Targets[0].ID.String()+"/simulate", bytes.NewBufferString(`{"mode":"high_latency","duration_sec":30}`))
	simRec := httptest.NewRecorder()
	openRouter.ServeHTTP(simRec, simReq)
	if simRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/targets/{id}/simulate got %d, want 401", simRec.Code)
	}

	// Case 3: /api/tv/series follows the same NocTVAllowUnauth guard & enabled-target filter
	serLockedReq := httptest.NewRequest(http.MethodGet, "/api/tv/series?range=3h", nil)
	serLockedRec := httptest.NewRecorder()
	lockedRouter.ServeHTTP(serLockedRec, serLockedReq)
	if serLockedRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/tv/series when NocTVAllowUnauth=false got %d, want 401", serLockedRec.Code)
	}

	serOpenReq := httptest.NewRequest(http.MethodGet, "/api/tv/series?range=3h&ids="+payload.Targets[0].ID.String()+","+store.targets[1].ID.String(), nil)
	serOpenRec := httptest.NewRecorder()
	openRouter.ServeHTTP(serOpenRec, serOpenReq)
	if serOpenRec.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/series when NocTVAllowUnauth=true got %d, want 200", serOpenRec.Code)
	}
	var batchPayload db.BatchSeriesResponse
	if err := json.Unmarshal(serOpenRec.Body.Bytes(), &batchPayload); err != nil {
		t.Fatalf("decode tv batch series failed: %v", err)
	}
	if batchPayload.Range != "3h" || len(batchPayload.Targets) != 1 {
		t.Fatalf("expected range=3h and only 1 enabled target in /api/tv/series, got %+v", batchPayload)
	}

	// Case 4: /api/tv/targets/{id}/mtr follows NocTVAllowUnauth guard
	mtrLockedReq := httptest.NewRequest(http.MethodGet, "/api/tv/targets/"+payload.Targets[0].ID.String()+"/mtr?limit=5", nil)
	mtrLockedRec := httptest.NewRecorder()
	lockedRouter.ServeHTTP(mtrLockedRec, mtrLockedReq)
	if mtrLockedRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/tv/targets/{id}/mtr when NocTVAllowUnauth=false got %d, want 401", mtrLockedRec.Code)
	}

	mtrOpenReq := httptest.NewRequest(http.MethodGet, "/api/tv/targets/"+payload.Targets[0].ID.String()+"/mtr?limit=5", nil)
	mtrOpenRec := httptest.NewRecorder()
	openRouter.ServeHTTP(mtrOpenRec, mtrOpenReq)
	if mtrOpenRec.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/targets/{id}/mtr when NocTVAllowUnauth=true got %d, want 200", mtrOpenRec.Code)
	}
}

func TestUpdateProbeEndpointAndHubSync(t *testing.T) {
	t.Parallel()
	hash, _ := auth.HashPassword("supersecret123")
	localID := uuid.New()
	store := &fakeStore{
		adminHash: hash,
		probes: []db.Probe{
			{
				ID:            localID,
				Name:          "Local Central Probe",
				LocationLabel: "Central Host",
				ISPAsn:        "LOCAL",
				IsLocal:       true,
				Status:        "online",
			},
		},
	}
	hub := &fakeHub{}
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
	}
	router := NewRouter(Dependencies{
		Config: cfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    hub,
		AESKey: auth.DeriveAESKey(cfg.AppEncryptionKey),
	})

	// Unauthenticated -> 401
	unauthReq := httptest.NewRequest(http.MethodPut, "/api/probes/"+localID.String(), bytes.NewBufferString(`{"name":"Renamed"}`))
	unauthRec := httptest.NewRecorder()
	router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated PUT /api/probes/{id} = %d, want 401", unauthRec.Code)
	}

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d", loginRec.Code)
	}
	sessionCookie := loginRec.Result().Cookies()[0]

	// Short/empty name -> 400
	badReq := httptest.NewRequest(http.MethodPut, "/api/probes/"+localID.String(), bytes.NewBufferString(`{"name":"A"}`))
	badReq.AddCookie(sessionCookie)
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("short probe name = %d, want 400", badRec.Code)
	}

	// Non-existent ID -> 404
	missingReq := httptest.NewRequest(http.MethodPut, "/api/probes/"+uuid.NewString(), bytes.NewBufferString(`{"name":"Remote-SGP"}`))
	missingReq.AddCookie(sessionCookie)
	missingRec := httptest.NewRecorder()
	router.ServeHTTP(missingRec, missingReq)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("missing probe = %d, want 404", missingRec.Code)
	}

	// Valid update of local probe -> 200 and updates Hub metadata
	okReq := httptest.NewRequest(http.MethodPut, "/api/probes/"+localID.String(), bytes.NewBufferString(`{"name":"  DC-Jakarta-01  ","location_label":" Cyber1 Jakarta ","isp_asn":"AS7713"}`))
	okReq.AddCookie(sessionCookie)
	okRec := httptest.NewRecorder()
	router.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/probes/{id} = %d (%s), want 200", okRec.Code, okRec.Body.String())
	}
	var updated db.Probe
	if err := json.Unmarshal(okRec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated probe failed: %v", err)
	}
	if updated.Name != "DC-Jakarta-01" || updated.LocationLabel != "Cyber1 Jakarta" || updated.ISPAsn != "AS7713" || !updated.IsLocal {
		t.Fatalf("unexpected updated probe: %+v", updated)
	}
	if len(hub.updatedProbes) != 1 || hub.updatedProbes[0].Name != "DC-Jakarta-01" {
		t.Fatalf("expected Hub.UpdateProbeMeta called with DC-Jakarta-01, got %+v", hub.updatedProbes)
	}
}

func TestTargetSeriesEnrichesWarnThreshold(t *testing.T) {
	pwHash, _ := auth.HashPassword("supersecret123")
	probeID := uuid.New()
	targetID := uuid.New()
	store := &fakeStore{
		adminHash: pwHash,
		probes: []db.Probe{
			{ID: probeID, Name: "Probe-SGP", LocationLabel: "Singapore"},
		},
		targets: []db.Target{
			{
				ID:              targetID,
				Name:            "Google DNS",
				Host:            "8.8.8.8",
				Enabled:         true,
				AssignAllProbes: true,
				LatencyWarnMs:   25,
				TimeoutMs:       1000,
			},
		},
	}
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
	}
	router := NewRouter(Dependencies{
		Config: cfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    &fakeHub{},
		AESKey: auth.DeriveAESKey(cfg.AppEncryptionKey),
	})

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	sessionCookie := loginRec.Result().Cookies()[0]

	req := httptest.NewRequest(http.MethodGet, "/api/targets/"+targetID.String()+"/series?range=5m", nil)
	req.AddCookie(sessionCookie)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/targets/{id}/series = %d, want 200", rec.Code)
	}
	var out db.TargetSeriesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode target series failed: %v", err)
	}
	if len(out.Series) != 1 || out.Series[0].WarnMs == nil || *out.Series[0].WarnMs != 25 {
		t.Fatalf("expected series[0].warn_ms = 25, got %+v", out.Series)
	}
}

func TestTargetPerProbeValidationAndDeleteGuard(t *testing.T) {
	pwHash, _ := auth.HashPassword("supersecret123")
	probeA := uuid.New()
	probeB := uuid.New()
	store := &fakeStore{
		adminHash: pwHash,
		probes: []db.Probe{
			{ID: probeA, Name: "Probe-JKT"},
			{ID: probeB, Name: "Probe-SGP"},
		},
	}
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
	}
	router := NewRouter(Dependencies{
		Config: cfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    &fakeHub{},
		AESKey: auth.DeriveAESKey(cfg.AppEncryptionKey),
	})

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	sessionCookie := loginRec.Result().Cookies()[0]

	// 1. assign_all_probes=false with empty probe_ids -> 400 validation_error
	emptyReq := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{"name":"Edge-Only","host":"1.1.1.1","probe_type":"icmp","assign_all_probes":false,"probe_ids":[]}`))
	emptyReq.AddCookie(sessionCookie)
	emptyRec := httptest.NewRecorder()
	router.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when probe_ids empty, got %d (%s)", emptyRec.Code, emptyRec.Body.String())
	}

	// 2. Deduplicates probe_ids and prunes overrides for unassigned probes
	createBody := `{"name":"Branch-GW","host":"10.20.30.1","probe_type":"icmp","assign_all_probes":false,"probe_ids":["` + probeA.String() + `","` + probeA.String() + `"],"probe_latency_overrides":{"` + probeA.String() + `":45,"` + probeB.String() + `":90}}`
	createReq := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(createBody))
	createReq.AddCookie(sessionCookie)
	createRec := httptest.NewRecorder()
	router.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create target = %d (%s), want 201", createRec.Code, createRec.Body.String())
	}
	var created db.Target
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created target: %v", err)
	}
	if len(created.ProbeIDs) != 1 || created.ProbeIDs[0] != probeA {
		t.Fatalf("expected deduplicated probe_ids [%s], got %+v", probeA, created.ProbeIDs)
	}
	if _, hasB := created.ProbeLatencyOverrides[probeB.String()]; hasB {
		t.Fatalf("expected override for unassigned probeB to be pruned, got %+v", created.ProbeLatencyOverrides)
	}
	if created.ProbeLatencyOverrides[probeA.String()] != 45 {
		t.Fatalf("expected override for probeA = 45, got %+v", created.ProbeLatencyOverrides)
	}

	// 3. Updating target with assign_all_probes=false & empty probe_ids -> 400
	updEmptyReq := httptest.NewRequest(http.MethodPut, "/api/targets/"+created.ID.String(), bytes.NewBufferString(`{"name":"Branch-GW","host":"10.20.30.1","probe_type":"icmp","assign_all_probes":false,"probe_ids":[]}`))
	updEmptyReq.AddCookie(sessionCookie)
	updEmptyRec := httptest.NewRecorder()
	router.ServeHTTP(updEmptyRec, updEmptyReq)
	if updEmptyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on update with empty probe_ids, got %d", updEmptyRec.Code)
	}

	// 4. Deleting probeA while it is the sole assigned probe of active target -> 409 Conflict
	delBlockedReq := httptest.NewRequest(http.MethodDelete, "/api/probes/"+probeA.String(), nil)
	delBlockedReq.AddCookie(sessionCookie)
	delBlockedRec := httptest.NewRecorder()
	router.ServeHTTP(delBlockedRec, delBlockedReq)
	if delBlockedRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict deleting sole active probe, got %d (%s)", delBlockedRec.Code, delBlockedRec.Body.String())
	}
	if !bytes.Contains(delBlockedRec.Body.Bytes(), []byte("Branch-GW")) {
		t.Fatalf("expected conflict message to mention Branch-GW, got %s", delBlockedRec.Body.String())
	}

	// 5. Deleting unassigned probeB succeeds -> 204
	delOkReq := httptest.NewRequest(http.MethodDelete, "/api/probes/"+probeB.String(), nil)
	delOkReq.AddCookie(sessionCookie)
	delOkRec := httptest.NewRecorder()
	router.ServeHTTP(delOkRec, delOkReq)
	if delOkRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 deleting unassigned probeB, got %d", delOkRec.Code)
	}
}

func TestTelegramAlertChannelWithThreadID(t *testing.T) {
	pwHash, _ := auth.HashPassword("supersecret123")
	store := &fakeStore{adminHash: pwHash}
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
	}
	router := NewRouter(Dependencies{
		Config: cfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    &fakeHub{},
		AESKey: auth.DeriveAESKey(cfg.AppEncryptionKey),
	})

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	sessionCookie := loginRec.Result().Cookies()[0]

	// Invalid thread_id -> 400
	badReq := httptest.NewRequest(http.MethodPost, "/api/alerts/channels", bytes.NewBufferString(`{"type":"telegram","name":"NOC Topic","bot_token":"123:ABC","chat_id":"-1001234","thread_id":-5}`))
	badReq.AddCookie(sessionCookie)
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative thread_id, got %d (%s)", badRec.Code, badRec.Body.String())
	}

	// Valid thread_id -> 201 and hint includes thread:<id>
	okReq := httptest.NewRequest(http.MethodPost, "/api/alerts/channels", bytes.NewBufferString(`{"type":"telegram","name":"NOC Topic","bot_token":"123:ABC","chat_id":"-1001234","thread_id":7788}`))
	okReq.AddCookie(sessionCookie)
	okRec := httptest.NewRecorder()
	router.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating telegram channel with thread_id, got %d (%s)", okRec.Code, okRec.Body.String())
	}
	var ch db.AlertChannel
	if err := json.Unmarshal(okRec.Body.Bytes(), &ch); err != nil {
		t.Fatalf("decode created channel: %v", err)
	}
	if ch.ConfigHint != "chat:-1001234 · thread:7788" {
		t.Fatalf("unexpected config_hint: %q", ch.ConfigHint)
	}
	plain, err := auth.DecryptAESGCM(auth.DeriveAESKey(cfg.AppEncryptionKey), store.alertChannels[0].ConfigEncrypted)
	if err != nil {
		t.Fatalf("decrypt secret: %v", err)
	}
	var sec alerts.ChannelSecret
	if err := json.Unmarshal(plain, &sec); err != nil {
		t.Fatalf("unmarshal secret: %v", err)
	}
	if sec.ThreadID != 7788 {
		t.Fatalf("expected stored ThreadID=7788, got %d", sec.ThreadID)
	}

	// Update channel: toggle disabled while preserving bot_token/chat_id/thread_id
	toggleReq := httptest.NewRequest(http.MethodPut, "/api/alerts/channels/"+ch.ID.String(), bytes.NewBufferString(`{"enabled":false}`))
	toggleReq.AddCookie(sessionCookie)
	toggleRec := httptest.NewRecorder()
	router.ServeHTTP(toggleRec, toggleReq)
	if toggleRec.Code != http.StatusOK {
		t.Fatalf("expected 200 toggling channel, got %d (%s)", toggleRec.Code, toggleRec.Body.String())
	}
	var toggled db.AlertChannel
	if err := json.Unmarshal(toggleRec.Body.Bytes(), &toggled); err != nil {
		t.Fatalf("decode toggled channel: %v", err)
	}
	if toggled.Enabled || toggled.Name != "NOC Topic" || toggled.ConfigHint != "chat:-1001234 · thread:7788" {
		t.Fatalf("expected credentials/hint preserved on toggle, got %+v", toggled)
	}

	// Update channel: clear thread_id and rename while keeping bot_token empty
	updReq := httptest.NewRequest(http.MethodPut, "/api/alerts/channels/"+ch.ID.String(), bytes.NewBufferString(`{"name":"NOC Main","chat_id":"-100999","thread_id":null,"enabled":true}`))
	updReq.AddCookie(sessionCookie)
	updRec := httptest.NewRecorder()
	router.ServeHTTP(updRec, updReq)
	if updRec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating channel, got %d (%s)", updRec.Code, updRec.Body.String())
	}
	var updated db.AlertChannel
	if err := json.Unmarshal(updRec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated channel: %v", err)
	}
	if !updated.Enabled || updated.Name != "NOC Main" || updated.ConfigHint != "chat:-100999" {
		t.Fatalf("unexpected updated channel: %+v", updated)
	}

	// Create Global alert rule (target_id=null, group_id=null) with cooldown_sec=0 & channel_ids routing
	rulePayload := `{"name":"Global Packet Loss","metric":"loss_pct","threshold_value":20,"duration_sec":30,"quorum_min_probes":1,"cooldown_sec":0,"channel_ids":["` + ch.ID.String() + `"]}`
	ruleReq := httptest.NewRequest(http.MethodPost, "/api/alerts/rules", bytes.NewBufferString(rulePayload))
	ruleReq.AddCookie(sessionCookie)
	ruleRec := httptest.NewRecorder()
	router.ServeHTTP(ruleRec, ruleReq)
	if ruleRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating global rule, got %d (%s)", ruleRec.Code, ruleRec.Body.String())
	}
	var createdRule db.AlertRule
	if err := json.Unmarshal(ruleRec.Body.Bytes(), &createdRule); err != nil {
		t.Fatalf("decode global rule: %v", err)
	}
	if createdRule.TargetID != nil || createdRule.GroupID != nil || createdRule.CooldownSec != 0 || createdRule.ConfirmSec != 0 || createdRule.RecoverSec != 45 || len(createdRule.ChannelIDs) != 1 || createdRule.ChannelIDs[0] != ch.ID {
		t.Fatalf("unexpected global rule defaults: %+v", createdRule)
	}

	// Update rule with custom hold-down timers (confirm_sec=90, recover_sec=0)
	updRulePayload := `{"name":"Global Packet Loss","metric":"loss_pct","threshold_value":20,"duration_sec":30,"quorum_min_probes":1,"cooldown_sec":0,"confirm_sec":90,"recover_sec":0,"channel_ids":["` + ch.ID.String() + `"]}`
	updRuleReq := httptest.NewRequest(http.MethodPut, "/api/alerts/rules/"+createdRule.ID.String(), bytes.NewBufferString(updRulePayload))
	updRuleReq.AddCookie(sessionCookie)
	updRuleRec := httptest.NewRecorder()
	router.ServeHTTP(updRuleRec, updRuleReq)
	if updRuleRec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating rule timers, got %d (%s)", updRuleRec.Code, updRuleRec.Body.String())
	}
	var updatedRule db.AlertRule
	if err := json.Unmarshal(updRuleRec.Body.Bytes(), &updatedRule); err != nil {
		t.Fatalf("decode updated rule: %v", err)
	}
	if updatedRule.ConfirmSec != 90 || updatedRule.RecoverSec != 0 {
		t.Fatalf("expected confirm_sec=90 recover_sec=0, got %+v", updatedRule)
	}

	// Channel severity_filter: invalid value -> 400, valid 'critical' -> 200
	badFilterReq := httptest.NewRequest(http.MethodPut, "/api/alerts/channels/"+ch.ID.String(), bytes.NewBufferString(`{"severity_filter":"invalid_level"}`))
	badFilterReq.AddCookie(sessionCookie)
	badFilterRec := httptest.NewRecorder()
	router.ServeHTTP(badFilterRec, badFilterReq)
	if badFilterRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid severity_filter, got %d", badFilterRec.Code)
	}

	critFilterReq := httptest.NewRequest(http.MethodPut, "/api/alerts/channels/"+ch.ID.String(), bytes.NewBufferString(`{"severity_filter":"critical"}`))
	critFilterReq.AddCookie(sessionCookie)
	critFilterRec := httptest.NewRecorder()
	router.ServeHTTP(critFilterRec, critFilterReq)
	if critFilterRec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating severity_filter=critical, got %d (%s)", critFilterRec.Code, critFilterRec.Body.String())
	}
	var critCh db.AlertChannel
	if err := json.Unmarshal(critFilterRec.Body.Bytes(), &critCh); err != nil || critCh.SeverityFilter != "critical" {
		t.Fatalf("expected severity_filter=critical, got %+v (err=%v)", critCh, err)
	}

	// Incident Acknowledge & Target Maintenance Mute endpoints
	targetID := uuid.New()
	store.targets = append(store.targets, db.Target{ID: targetID, Name: "Core-Link", Host: "10.0.0.1", ProbeType: "icmp", Enabled: true})
	incID := uuid.New()
	store.incidents = append(store.incidents, db.Incident{
		ID:        incID,
		RuleID:    createdRule.ID,
		TargetID:  &targetID,
		Status:    "open",
		Severity:  "critical",
		StartedAt: time.Now().UTC(),
	})

	ackReq := httptest.NewRequest(http.MethodPost, "/api/alerts/incidents/"+incID.String()+"/ack", nil)
	ackReq.AddCookie(sessionCookie)
	ackRec := httptest.NewRecorder()
	router.ServeHTTP(ackRec, ackReq)
	if ackRec.Code != http.StatusOK {
		t.Fatalf("expected 200 acknowledging open incident, got %d (%s)", ackRec.Code, ackRec.Body.String())
	}
	var ackedInc db.Incident
	if err := json.Unmarshal(ackRec.Body.Bytes(), &ackedInc); err != nil || ackedInc.AcknowledgedAt == nil || ackedInc.AcknowledgedBy != "admin" {
		t.Fatalf("expected acknowledged_at and acknowledged_by=admin, got %+v", ackedInc)
	}

	muteReq := httptest.NewRequest(http.MethodPost, "/api/targets/"+targetID.String()+"/mute", bytes.NewBufferString(`{"duration":"1h"}`))
	muteReq.AddCookie(sessionCookie)
	muteRec := httptest.NewRecorder()
	router.ServeHTTP(muteRec, muteReq)
	if muteRec.Code != http.StatusOK {
		t.Fatalf("expected 200 muting target, got %d (%s)", muteRec.Code, muteRec.Body.String())
	}
	var mutedTarget db.Target
	if err := json.Unmarshal(muteRec.Body.Bytes(), &mutedTarget); err != nil || mutedTarget.MutedUntil == nil {
		t.Fatalf("expected muted_until set on target, got %+v", mutedTarget)
	}

	unmuteReq := httptest.NewRequest(http.MethodPost, "/api/targets/"+targetID.String()+"/mute", bytes.NewBufferString(`{"duration":"off"}`))
	unmuteReq.AddCookie(sessionCookie)
	unmuteRec := httptest.NewRecorder()
	router.ServeHTTP(unmuteRec, unmuteReq)
	if unmuteRec.Code != http.StatusOK {
		t.Fatalf("expected 200 unmuting target, got %d (%s)", unmuteRec.Code, unmuteRec.Body.String())
	}
	var unmutedTarget db.Target
	if err := json.Unmarshal(unmuteRec.Body.Bytes(), &unmutedTarget); err != nil || unmutedTarget.MutedUntil != nil {
		t.Fatalf("expected muted_until cleared on target, got %+v", unmutedTarget)
	}

	// Default target interval_sec when omitted should be 5s, and latency_p95 threshold_value=0 (Auto Best-Path) must be accepted
	tDefReq := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{"name":"Default Interval Node","host":"1.0.0.1","probe_type":"icmp","assign_all_probes":true}`))
	tDefReq.AddCookie(sessionCookie)
	tDefRec := httptest.NewRecorder()
	router.ServeHTTP(tDefRec, tDefReq)
	if tDefRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating target with omitted interval_sec, got %d (%s)", tDefRec.Code, tDefRec.Body.String())
	}
	var defTarget db.Target
	if err := json.Unmarshal(tDefRec.Body.Bytes(), &defTarget); err != nil {
		t.Fatalf("decode default interval target: %v", err)
	}
	if defTarget.IntervalSec != 5 {
		t.Fatalf("expected omitted interval_sec default to 5, got %d", defTarget.IntervalSec)
	}

	autoRttReq := httptest.NewRequest(http.MethodPost, "/api/alerts/rules", bytes.NewBufferString(`{"name":"Auto BestPath RTT","target_id":"`+defTarget.ID.String()+`","metric":"latency_p95","threshold_value":0,"duration_sec":30,"quorum_min_probes":1,"cooldown_sec":0}`))
	autoRttReq.AddCookie(sessionCookie)
	autoRttRec := httptest.NewRecorder()
	router.ServeHTTP(autoRttRec, autoRttReq)
	if autoRttRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating latency_p95 threshold_value=0 rule, got %d (%s)", autoRttRec.Code, autoRttRec.Body.String())
	}
}

func TestAlertingControlsAndTargetOptIn(t *testing.T) {
	t.Parallel()
	pwHash, _ := auth.HashPassword("supersecret123")
	store := &fakeStore{adminHash: pwHash}
	hub := &fakeHub{}
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
	}
	router := NewRouter(Dependencies{
		Config: cfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    hub,
		AESKey: auth.DeriveAESKey(cfg.AppEncryptionKey),
	})

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	sessionCookie := loginRec.Result().Cookies()[0]

	// 1. Toggle global alerting status OFF -> 200, broadcasts incident_update, preserved by PUT /api/settings when omitted
	offReq := httptest.NewRequest(http.MethodPut, "/api/alerts/status", bytes.NewBufferString(`{"alerting_enabled":false}`))
	offReq.AddCookie(sessionCookie)
	offRec := httptest.NewRecorder()
	router.ServeHTTP(offRec, offReq)
	if offRec.Code != http.StatusOK {
		t.Fatalf("expected 200 turning alerting OFF, got %d (%s)", offRec.Code, offRec.Body.String())
	}
	var st db.SystemSettings
	if err := json.Unmarshal(offRec.Body.Bytes(), &st); err != nil || st.AlertingEnabled {
		t.Fatalf("expected alerting_enabled=false, got %+v err=%v", st, err)
	}

	updSetReq := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewBufferString(`{"raw_retention_days":14,"agg_retention_days":365,"default_quorum_min":2,"brand_name":"NOC Lab"}`))
	updSetReq.AddCookie(sessionCookie)
	updSetRec := httptest.NewRecorder()
	router.ServeHTTP(updSetRec, updSetReq)
	if updSetRec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating settings, got %d (%s)", updSetRec.Code, updSetRec.Body.String())
	}
	if err := json.Unmarshal(updSetRec.Body.Bytes(), &st); err != nil || st.AlertingEnabled {
		t.Fatalf("expected omitted alerting_enabled in PUT /api/settings to preserve false, got %+v err=%v", st, err)
	}

	// Bad payload on PUT /api/alerts/status -> 400
	badStatusReq := httptest.NewRequest(http.MethodPut, "/api/alerts/status", bytes.NewBufferString(`{}`))
	badStatusReq.AddCookie(sessionCookie)
	badStatusRec := httptest.NewRecorder()
	router.ServeHTTP(badStatusRec, badStatusReq)
	if badStatusRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when alerting_enabled missing, got %d", badStatusRec.Code)
	}

	// 2. Create Monitoring-Only target (alerts_enabled=false) & default target (alerts_enabled=true)
	monReq := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{"name":"Monitor Only Node","host":"1.1.1.1","probe_type":"icmp","alerts_enabled":false,"assign_all_probes":true}`))
	monReq.AddCookie(sessionCookie)
	monRec := httptest.NewRecorder()
	router.ServeHTTP(monRec, monReq)
	if monRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating monitor-only target, got %d (%s)", monRec.Code, monRec.Body.String())
	}
	var monTarget db.Target
	if err := json.Unmarshal(monRec.Body.Bytes(), &monTarget); err != nil || monTarget.AlertsEnabled {
		t.Fatalf("expected alerts_enabled=false, got %+v err=%v", monTarget, err)
	}

	defReq := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{"name":"Alerted Node","host":"8.8.8.8","probe_type":"icmp","assign_all_probes":true}`))
	defReq.AddCookie(sessionCookie)
	defRec := httptest.NewRecorder()
	router.ServeHTTP(defRec, defReq)
	if defRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating default alerted target, got %d (%s)", defRec.Code, defRec.Body.String())
	}
	var alertedTarget db.Target
	if err := json.Unmarshal(defRec.Body.Bytes(), &alertedTarget); err != nil || !alertedTarget.AlertsEnabled {
		t.Fatalf("expected default alerts_enabled=true, got %+v err=%v", alertedTarget, err)
	}

	// 3. Seed open incidents, manually Close one via POST /api/alerts/incidents/{id}/close, auto-close another via PUT /api/targets/{id}
	inc1 := uuid.New()
	inc2 := uuid.New()
	store.incidents = []db.Incident{
		{ID: inc1, RuleID: uuid.New(), TargetID: &alertedTarget.ID, Status: "open", Severity: "critical", StartedAt: time.Now().UTC()},
		{ID: inc2, RuleID: uuid.New(), TargetID: &alertedTarget.ID, Status: "open", Severity: "warn", StartedAt: time.Now().UTC()},
	}

	closeReq := httptest.NewRequest(http.MethodPost, "/api/alerts/incidents/"+inc1.String()+"/close", nil)
	closeReq.AddCookie(sessionCookie)
	closeRec := httptest.NewRecorder()
	router.ServeHTTP(closeRec, closeReq)
	if closeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 closing open incident, got %d (%s)", closeRec.Code, closeRec.Body.String())
	}
	var closedInc db.Incident
	if err := json.Unmarshal(closeRec.Body.Bytes(), &closedInc); err != nil || closedInc.Status != "resolved" || closedInc.ResolvedAt == nil {
		t.Fatalf("expected closed incident status=resolved, got %+v err=%v", closedInc, err)
	}

	// Closing an already resolved incident -> 404
	closeAgainReq := httptest.NewRequest(http.MethodPost, "/api/alerts/incidents/"+inc1.String()+"/close", nil)
	closeAgainReq.AddCookie(sessionCookie)
	closeAgainRec := httptest.NewRecorder()
	router.ServeHTTP(closeAgainRec, closeAgainReq)
	if closeAgainRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 closing already-resolved incident, got %d", closeAgainRec.Code)
	}

	// Clear resolved only -> removes inc1, leaves open inc2
	clearResReq := httptest.NewRequest(http.MethodDelete, "/api/alerts/incidents?scope=resolved", nil)
	clearResReq.AddCookie(sessionCookie)
	clearResRec := httptest.NewRecorder()
	router.ServeHTTP(clearResRec, clearResReq)
	if clearResRec.Code != http.StatusOK {
		t.Fatalf("expected 200 clearing resolved incidents, got %d (%s)", clearResRec.Code, clearResRec.Body.String())
	}
	if len(store.incidents) != 1 || store.incidents[0].ID != inc2 {
		t.Fatalf("expected only open inc2 remaining, got %+v", store.incidents)
	}

	// Invalid scope -> 400
	badScopeReq := httptest.NewRequest(http.MethodDelete, "/api/alerts/incidents?scope=invalid", nil)
	badScopeReq.AddCookie(sessionCookie)
	badScopeRec := httptest.NewRecorder()
	router.ServeHTTP(badScopeRec, badScopeReq)
	if badScopeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid clear scope, got %d", badScopeRec.Code)
	}

	// Update target to alerts_enabled=false -> auto-closes inc2 and broadcasts incident_update
	beforeEvents := len(hub.broadcastEvents)
	updTargetReq := httptest.NewRequest(http.MethodPut, "/api/targets/"+alertedTarget.ID.String(), bytes.NewBufferString(`{"name":"Alerted Node","host":"8.8.8.8","probe_type":"icmp","alerts_enabled":false,"assign_all_probes":true}`))
	updTargetReq.AddCookie(sessionCookie)
	updTargetRec := httptest.NewRecorder()
	router.ServeHTTP(updTargetRec, updTargetReq)
	if updTargetRec.Code != http.StatusOK {
		t.Fatalf("expected 200 updating target to monitor only, got %d (%s)", updTargetRec.Code, updTargetRec.Body.String())
	}
	if store.incidents[0].Status != "resolved" || len(hub.broadcastEvents) <= beforeEvents {
		t.Fatalf("expected inc2 auto-closed and incident_update broadcast, got inc=%+v events=%d->%d", store.incidents[0], beforeEvents, len(hub.broadcastEvents))
	}

	// Clear all -> empties history completely
	clearAllReq := httptest.NewRequest(http.MethodDelete, "/api/alerts/incidents?scope=all", nil)
	clearAllReq.AddCookie(sessionCookie)
	clearAllRec := httptest.NewRecorder()
	router.ServeHTTP(clearAllRec, clearAllReq)
	if clearAllRec.Code != http.StatusOK || len(store.incidents) != 0 {
		t.Fatalf("expected 200 and 0 incidents after scope=all, got code=%d len=%d", clearAllRec.Code, len(store.incidents))
	}
}

func TestAlertChannelTestMessageIncludesFleetSummary(t *testing.T) {
	t.Parallel()
	var gotText string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotText, _ = body["text"].(string)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":101}}`))
	}))
	defer tgSrv.Close()

	pwHash, _ := auth.HashPassword("supersecret123")
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
	}
	aesKey := auth.DeriveAESKey(cfg.AppEncryptionKey)
	enc, _ := auth.EncryptAESGCM(aesKey, []byte(`{"bot_token":"123:ABC","chat_id":"-1009"}`))
	chID := uuid.New()
	store := &fakeStore{
		adminHash: pwHash,
		probes: []db.Probe{
			{ID: uuid.New(), Name: "Localhost", Status: "online"},
		},
		targets: []db.Target{
			{ID: uuid.New(), Name: "CF", Host: "1.1.1.1", Enabled: true, AlertsEnabled: true},
		},
		alertChannels: []db.AlertChannel{
			{ID: chID, Type: "telegram", Name: "LAB VI", ConfigEncrypted: enc, SeverityFilter: "all", Enabled: true},
		},
	}
	router := NewRouter(Dependencies{
		Config:   cfg,
		Store:    store,
		Cache:    ingest.NewRollingCache(time.Minute),
		Hub:      &fakeHub{},
		Notifier: alerts.NewNotifierWithHTTP(tgSrv.Client(), tgSrv.URL),
		AESKey:   aesKey,
	})

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	sessionCookie := loginRec.Result().Cookies()[0]

	testReq := httptest.NewRequest(http.MethodPost, "/api/alerts/channels/"+chID.String()+"/test", nil)
	testReq.AddCookie(sessionCookie)
	testRec := httptest.NewRecorder()
	router.ServeHTTP(testRec, testReq)
	if testRec.Code != http.StatusOK {
		t.Fatalf("expected 200 sending test notification, got %d (%s)", testRec.Code, testRec.Body.String())
	}
	if !bytes.Contains([]byte(gotText), []byte("Connected · Alerting ON")) ||
		!bytes.Contains([]byte(gotText), []byte("1/1 probe online · 1 active targets (0 open incidents)")) ||
		!bytes.Contains([]byte(gotText), []byte("LAB VI (All severities)")) {
		t.Fatalf("unexpected [TEST] fleet message:\n%s", gotText)
	}
}

func TestTVSecurityHardeningKioskTokenAndPresets(t *testing.T) {
	t.Parallel()
	pwHash, _ := auth.HashPassword("supersecret123")
	targetID := uuid.New()
	store := &fakeStore{
		adminHash: pwHash,
		targets: []db.Target{
			{ID: targetID, Name: "Core-1", Host: "1.1.1.1", ProbeType: "icmp", Enabled: true, AlertsEnabled: true, AssignAllProbes: true},
		},
	}

	// 1. Mode LAN Unauth (no kiosk token): unauthenticated TV manual MTR & simulate both require Admin (401)
	openCfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
		NocTVAllowUnauth: true,
	}
	openRouter := NewRouter(Dependencies{
		Config: openCfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    &fakeHub{},
		AESKey: auth.DeriveAESKey(openCfg.AppEncryptionKey),
	})

	mtr1Req := httptest.NewRequest(http.MethodPost, "/api/tv/targets/"+targetID.String()+"/mtr/run", nil)
	mtr1Rec := httptest.NewRecorder()
	openRouter.ServeHTTP(mtr1Rec, mtr1Req)
	if mtr1Rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/tv/targets/{id}/mtr/run got %d, want 401", mtr1Rec.Code)
	}

	// Historical GET /api/tv/targets/{id}/mtr remains read-only accessible in open TV mode
	mtrGetReq := httptest.NewRequest(http.MethodGet, "/api/tv/targets/"+targetID.String()+"/mtr", nil)
	mtrGetRec := httptest.NewRecorder()
	openRouter.ServeHTTP(mtrGetRec, mtrGetReq)
	if mtrGetRec.Code != http.StatusOK {
		t.Fatalf("unauthenticated GET /api/tv/targets/{id}/mtr got %d, want 200", mtrGetRec.Code)
	}

	// Unauthenticated preset write must fail (401), read succeeds (200)
	unauthCreate := httptest.NewRequest(http.MethodPost, "/api/tv/presets", bytes.NewBufferString(`{"name":"Hack","config":{}}`))
	unauthCreateRec := httptest.NewRecorder()
	openRouter.ServeHTTP(unauthCreateRec, unauthCreate)
	if unauthCreateRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth POST /api/tv/presets got %d, want 401", unauthCreateRec.Code)
	}

	// Login as Admin -> simulate succeeds (200), TV MTR succeeds (202), CRUD presets works, /api/tv/matrix sets is_admin=true
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	openRouter.ServeHTTP(loginRec, loginReq)
	adminCookie := loginRec.Result().Cookies()[0]

	mtrAdminReq := httptest.NewRequest(http.MethodPost, "/api/tv/targets/"+targetID.String()+"/mtr/run", nil)
	mtrAdminReq.AddCookie(adminCookie)
	mtrAdminRec := httptest.NewRecorder()
	openRouter.ServeHTTP(mtrAdminRec, mtrAdminReq)
	if mtrAdminRec.Code != http.StatusAccepted {
		t.Fatalf("admin POST /api/tv/targets/{id}/mtr/run got %d, want 202", mtrAdminRec.Code)
	}

	simAdminReq := httptest.NewRequest(http.MethodPost, "/api/targets/"+targetID.String()+"/simulate", bytes.NewBufferString(`{"mode":"high_latency","duration_sec":30}`))
	simAdminReq.AddCookie(adminCookie)
	simAdminRec := httptest.NewRecorder()
	openRouter.ServeHTTP(simAdminRec, simAdminReq)
	if simAdminRec.Code != http.StatusOK {
		t.Fatalf("admin POST /api/targets/{id}/simulate got %d, want 200", simAdminRec.Code)
	}

	tvAdminReq := httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil)
	tvAdminReq.AddCookie(adminCookie)
	tvAdminRec := httptest.NewRecorder()
	openRouter.ServeHTTP(tvAdminRec, tvAdminReq)
	var adminMatrix struct {
		IsAdmin bool `json:"is_admin"`
	}
	_ = json.Unmarshal(tvAdminRec.Body.Bytes(), &adminMatrix)
	if !adminMatrix.IsAdmin {
		t.Fatalf("expected is_admin=true for admin cookie on /api/tv/matrix")
	}

	createP1 := httptest.NewRequest(http.MethodPost, "/api/tv/presets", bytes.NewBufferString(`{"name":"NOC Main Wall","config":{"range":"3h","layoutMode":"auto"},"is_default":true}`))
	createP1.AddCookie(adminCookie)
	createP1Rec := httptest.NewRecorder()
	openRouter.ServeHTTP(createP1Rec, createP1)
	if createP1Rec.Code != http.StatusCreated {
		t.Fatalf("admin POST /api/tv/presets got %d (%s), want 201", createP1Rec.Code, createP1Rec.Body.String())
	}
	var preset1 db.TVPreset
	_ = json.Unmarshal(createP1Rec.Body.Bytes(), &preset1)
	if preset1.Slug != "noc-main-wall" || !preset1.IsDefault {
		t.Fatalf("unexpected created preset: %+v", preset1)
	}

	listOpen := httptest.NewRequest(http.MethodGet, "/api/tv/presets", nil)
	listOpenRec := httptest.NewRecorder()
	openRouter.ServeHTTP(listOpenRec, listOpen)
	if listOpenRec.Code != http.StatusOK || !bytes.Contains(listOpenRec.Body.Bytes(), []byte("noc-main-wall")) {
		t.Fatalf("GET /api/tv/presets failed: code=%d body=%s", listOpenRec.Code, listOpenRec.Body.String())
	}

	// 2. Kiosk Token Mode: /api/tv/* requires key/cookie, sets smoker_tv_kiosk cookie, cannot access Admin /api/targets
	kioskCfg := openCfg
	kioskCfg.NocTVKioskToken = "kiosk_secret_token_2026"
	kioskRouter := NewRouter(Dependencies{
		Config: kioskCfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    &fakeHub{},
		AESKey: auth.DeriveAESKey(kioskCfg.AppEncryptionKey),
	})

	noKeyReq := httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil)
	noKeyRec := httptest.NewRecorder()
	kioskRouter.ServeHTTP(noKeyRec, noKeyReq)
	if noKeyRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/tv/matrix without kiosk key got %d, want 401", noKeyRec.Code)
	}

	withKeyReq := httptest.NewRequest(http.MethodGet, "/api/tv/matrix?key=kiosk_secret_token_2026", nil)
	withKeyRec := httptest.NewRecorder()
	kioskRouter.ServeHTTP(withKeyRec, withKeyReq)
	if withKeyRec.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/matrix?key=valid got %d, want 200", withKeyRec.Code)
	}
	var kioskCookie *http.Cookie
	for _, c := range withKeyRec.Result().Cookies() {
		if c.Name == auth.TVKioskCookieName {
			kioskCookie = c
		}
	}
	if kioskCookie == nil || !kioskCookie.HttpOnly {
		t.Fatalf("expected HttpOnly smoker_tv_kiosk cookie issued, got %+v", withKeyRec.Result().Cookies())
	}

	// Subsequent request with kiosk cookie only -> 200 on /api/tv/presets, 401 on Admin /api/targets
	cookieTVReq := httptest.NewRequest(http.MethodGet, "/api/tv/presets", nil)
	cookieTVReq.AddCookie(kioskCookie)
	cookieTVRec := httptest.NewRecorder()
	kioskRouter.ServeHTTP(cookieTVRec, cookieTVReq)
	if cookieTVRec.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/presets with kiosk cookie got %d, want 200", cookieTVRec.Code)
	}

	cookieAdminReq := httptest.NewRequest(http.MethodGet, "/api/targets", nil)
	cookieAdminReq.AddCookie(kioskCookie)
	cookieAdminRec := httptest.NewRecorder()
	kioskRouter.ServeHTTP(cookieAdminRec, cookieAdminReq)
	if cookieAdminRec.Code != http.StatusUnauthorized {
		t.Fatalf("kiosk cookie MUST NOT access Admin /api/targets, got %d want 401", cookieAdminRec.Code)
	}
}

func TestSeriesEndpointsSupport3d30dAndCustomDateRange(t *testing.T) {
	t.Parallel()
	pwHash, _ := auth.HashPassword("supersecret123")
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
		NocTVAllowUnauth: true,
	}
	tgtID := uuid.New()
	store := &fakeStore{
		adminHash: pwHash,
		probes:    []db.Probe{{ID: uuid.New(), Name: "Local", Status: "online"}},
		targets:   []db.Target{{ID: tgtID, Name: "Core GW", Host: "10.0.0.1", Enabled: true}},
	}
	router := NewRouter(Dependencies{
		Config: cfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    &fakeHub{},
		AESKey: auth.DeriveAESKey(cfg.AppEncryptionKey),
	})

	// 1. /api/tv/series accepts 3d and 30d presets
	for _, rk := range []string{"3d", "30d"} {
		req := httptest.NewRequest(http.MethodGet, "/api/tv/series?range="+rk+"&ids="+tgtID.String(), nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/tv/series?range=%s got %d (%s), want 200", rk, rec.Code, rec.Body.String())
		}
		var out db.BatchSeriesResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Range != rk {
			t.Fatalf("expected range=%s, got %+v", rk, out)
		}
	}

	// 2. /api/tv/series accepts custom Unix from/to window
	now := time.Now().UTC().Truncate(time.Second)
	fromSec := now.Add(-48 * time.Hour).Unix()
	toSec := now.Add(-24 * time.Hour).Unix()
	customReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/tv/series?from=%d&to=%d&ids=%s", fromSec, toSec, tgtID.String()), nil)
	customRec := httptest.NewRecorder()
	router.ServeHTTP(customRec, customReq)
	if customRec.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/series custom range got %d (%s), want 200", customRec.Code, customRec.Body.String())
	}
	var customOut db.BatchSeriesResponse
	_ = json.Unmarshal(customRec.Body.Bytes(), &customOut)
	if customOut.Range != "custom" || customOut.FromUnix == nil || *customOut.FromUnix != fromSec || customOut.ToUnix == nil || *customOut.ToUnix != toSec {
		t.Fatalf("expected custom range with from=%d to=%d, got %+v", fromSec, toSec, customOut)
	}

	// 3. Invalid custom range (from >= to or missing 'to') -> 400
	for _, badQS := range []string{
		fmt.Sprintf("from=%d&to=%d", toSec, fromSec),
		fmt.Sprintf("from=%d", fromSec),
		"range=99d",
	} {
		badReq := httptest.NewRequest(http.MethodGet, "/api/tv/series?"+badQS, nil)
		badRec := httptest.NewRecorder()
		router.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("GET /api/tv/series?%s got %d, want 400", badQS, badRec.Code)
		}
	}

	// 4. Authenticated /api/targets/{id}/series accepts 3d and RFC3339 custom window
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	sessionCookie := loginRec.Result().Cookies()[0]

	fromRFC := now.Add(-6 * time.Hour).Format(time.RFC3339)
	toRFC := now.Add(-2 * time.Hour).Format(time.RFC3339)
	tgtCustomReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/targets/%s/series?from=%s&to=%s", tgtID.String(), fromRFC, toRFC), nil)
	tgtCustomReq.AddCookie(sessionCookie)
	tgtCustomRec := httptest.NewRecorder()
	router.ServeHTTP(tgtCustomRec, tgtCustomReq)
	if tgtCustomRec.Code != http.StatusOK {
		t.Fatalf("GET /api/targets/{id}/series custom RFC3339 got %d (%s), want 200", tgtCustomRec.Code, tgtCustomRec.Body.String())
	}
	var tgtOut db.TargetSeriesResponse
	_ = json.Unmarshal(tgtCustomRec.Body.Bytes(), &tgtOut)
	if tgtOut.Range != "custom" || tgtOut.FromUnix == nil || tgtOut.ToUnix == nil {
		t.Fatalf("expected custom TargetSeriesResponse with from_unix/to_unix, got %+v", tgtOut)
	}
}

func TestUnifiedSettingsLiveTVSecurityAndGroupOperations(t *testing.T) {
	t.Parallel()

	var tgTexts []string
	mockTG := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if txt, ok := body["text"].(string); ok {
			tgTexts = append(tgTexts, txt)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":99}}`))
	}))
	defer mockTG.Close()

	pwHash, _ := auth.HashPassword("supersecret123")
	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
		NocTVAllowUnauth: true,
		PublicBaseURL:    "https://env-fallback.local",
	}
	aesKey := auth.DeriveAESKey(cfg.AppEncryptionKey)
	hub := &fakeHub{}
	clearer := &fakeIncidentStateClearer{}

	tgt1ID := uuid.New()
	tgt2ID := uuid.New()
	ruleID := uuid.New()
	incID := uuid.New()
	store := &fakeStore{
		adminHash: pwHash,
		probes:    []db.Probe{{ID: uuid.New(), Name: "Local", Status: "online"}},
		targets: []db.Target{
			{ID: tgt1ID, Name: "Core-A", Host: "10.0.0.1", Enabled: true, AlertsEnabled: true},
			{ID: tgt2ID, Name: "Core-B", Host: "10.0.0.2", Enabled: true, AlertsEnabled: true},
		},
		incidents: []db.Incident{
			{ID: incID, RuleID: ruleID, TargetID: &tgt1ID, Status: "open", Severity: "critical", StartedAt: time.Now().UTC()},
		},
	}

	router := NewRouter(Dependencies{
		Config:        cfg,
		Store:         store,
		Cache:         ingest.NewRollingCache(time.Minute),
		Hub:           hub,
		Notifier:      alerts.NewNotifierWithHTTP(mockTG.Client(), mockTG.URL),
		IncidentState: clearer,
		AESKey:        aesKey,
	})

	// Admin login
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d", loginRec.Code)
	}
	cookie := loginRec.Result().Cookies()[0]

	doAuth := func(method, path, body string) *httptest.ResponseRecorder {
		var rdr *bytes.Buffer
		if body != "" {
			rdr = bytes.NewBufferString(body)
		} else {
			rdr = &bytes.Buffer{}
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Validation rejections on PUT /api/settings
	for _, badBody := range []string{
		`{"public_base_url":"ftp://invalid.host"}`,
		`{"alert_timezone":"Mars/Olympus"}`,
		`{"noc_tv_kiosk_token":"short"}`,
		`{"default_confirm_critical_sec":9999}`,
	} {
		rec := doAuth(http.MethodPut, "/api/settings", badBody)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("PUT /api/settings %s got %d, want 400", badBody, rec.Code)
		}
	}

	// 2. Partial PUT /api/settings updates live URL, timezone, hold-down defaults & brand_name
	updRec := doAuth(http.MethodPut, "/api/settings", `{
		"brand_name": "NOC Core Ops",
		"public_base_url": "https://noc.example.org/",
		"alert_timezone": "Asia/Makassar",
		"default_quorum_min": 3,
		"default_confirm_critical_sec": 15,
		"default_confirm_warn_sec": 45,
		"default_recover_sec": 30
	}`)
	if updRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings got %d (%s)", updRec.Code, updRec.Body.String())
	}
	var stResp settingsResponse
	_ = json.Unmarshal(updRec.Body.Bytes(), &stResp)
	if stResp.EffectivePublicBaseURL != "https://noc.example.org" || stResp.EffectiveAlertTimezone != "Asia/Makassar" ||
		stResp.DefaultQuorumMin != 3 || stResp.DefaultConfirmCriticalSec != 15 ||
		stResp.DefaultConfirmWarnSec != 45 || stResp.DefaultRecoverSec != 30 ||
		stResp.RawRetentionDays != 14 {
		t.Fatalf("unexpected settingsResponse: %+v", stResp)
	}

	// 3. Live TV Security: set kiosk token -> /api/tv/matrix immediately requires ?key=
	kioskRec := doAuth(http.MethodPut, "/api/settings", `{"noc_tv_allow_unauth": true, "noc_tv_kiosk_token": "live_kiosk_token_2026"}`)
	if kioskRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings kiosk token got %d (%s)", kioskRec.Code, kioskRec.Body.String())
	}
	var kioskResp settingsResponse
	_ = json.Unmarshal(kioskRec.Body.Bytes(), &kioskResp)
	if !kioskResp.NocTVKioskTokenSet || kioskResp.NocTVKioskTokenHint == "" || strings.Contains(kioskResp.NocTVKioskTokenHint, "live_kiosk_token_2026") {
		t.Fatalf("expected masked kiosk token hint without leaking secret, got %+v", kioskResp)
	}
	if hub.tvKioskToken == nil || *hub.tvKioskToken != "live_kiosk_token_2026" {
		t.Fatalf("expected Hub.SetNocTVKioskToken synced live, got %v", hub.tvKioskToken)
	}

	// Without key -> 401; with valid key -> 200
	tvNoKey := httptest.NewRecorder()
	router.ServeHTTP(tvNoKey, httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil))
	if tvNoKey.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/tv/matrix without key got %d, want 401", tvNoKey.Code)
	}
	tvWithKey := httptest.NewRecorder()
	router.ServeHTTP(tvWithKey, httptest.NewRequest(http.MethodGet, "/api/tv/matrix?key=live_kiosk_token_2026", nil))
	if tvWithKey.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/matrix with live key got %d, want 200", tvWithKey.Code)
	}

	// Turn off noc_tv_allow_unauth -> even valid key is rejected immediately, Hub synced
	offRec := doAuth(http.MethodPut, "/api/settings", `{"noc_tv_allow_unauth": false}`)
	if offRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings noc_tv_allow_unauth=false got %d", offRec.Code)
	}
	if hub.tvAllowUnauth == nil || *hub.tvAllowUnauth {
		t.Fatalf("expected Hub.SetNocTVAllowUnauth(false), got %v", hub.tvAllowUnauth)
	}
	tvBlocked := httptest.NewRecorder()
	router.ServeHTTP(tvBlocked, httptest.NewRequest(http.MethodGet, "/api/tv/matrix?key=live_kiosk_token_2026", nil))
	if tvBlocked.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/tv/matrix when noc_tv_allow_unauth=false got %d, want 401", tvBlocked.Code)
	}

	// Re-enable public TV + clear kiosk token -> open access restored
	clearTokRec := doAuth(http.MethodPut, "/api/settings", `{"noc_tv_allow_unauth": true, "clear_tv_kiosk_token": true}`)
	if clearTokRec.Code != http.StatusOK {
		t.Fatalf("clear_tv_kiosk_token failed: %d", clearTokRec.Code)
	}
	var clearTokResp settingsResponse
	_ = json.Unmarshal(clearTokRec.Body.Bytes(), &clearTokResp)
	if clearTokResp.NocTVKioskTokenSet || clearTokResp.NocTVKioskTokenHint != "" {
		t.Fatalf("expected cleared kiosk token status, got %+v", clearTokResp)
	}
	tvOpen := httptest.NewRecorder()
	router.ServeHTTP(tvOpen, httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil))
	if tvOpen.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/matrix after clearing kiosk token got %d, want 200", tvOpen.Code)
	}

	// 4. Create Telegram channel -> Test delivers live DashboardBaseURL & Timezone
	chRec := doAuth(http.MethodPost, "/api/alerts/channels", `{"type":"telegram","name":"NOC Ops TG","bot_token":"123:XYZ","chat_id":"-100777","severity_filter":"all","enabled":true}`)
	if chRec.Code != http.StatusCreated {
		t.Fatalf("create channel got %d (%s)", chRec.Code, chRec.Body.String())
	}
	var ch db.AlertChannel
	_ = json.Unmarshal(chRec.Body.Bytes(), &ch)

	testChRec := doAuth(http.MethodPost, "/api/alerts/channels/"+ch.ID.String()+"/test", "")
	if testChRec.Code != http.StatusOK {
		t.Fatalf("test channel got %d (%s)", testChRec.Code, testChRec.Body.String())
	}
	if len(tgTexts) != 1 || !strings.Contains(tgTexts[0], `https://noc.example.org`) || !strings.Contains(tgTexts[0], `WITA`) {
		t.Fatalf("expected test telegram to include live URL & WITA timezone, got: %v", tgTexts)
	}

	// 5. Group CRUD with default_channel_ids, bulk targets, group mute, group alerting, and safe delete with reassign
	g1Rec := doAuth(http.MethodPost, "/api/groups", fmt.Sprintf(`{"name":"Core Transit","description":"Tier-1","sort_order":1,"default_channel_ids":[%q]}`, ch.ID.String()))
	if g1Rec.Code != http.StatusCreated {
		t.Fatalf("create group 1 got %d (%s)", g1Rec.Code, g1Rec.Body.String())
	}
	var g1 db.TargetGroup
	_ = json.Unmarshal(g1Rec.Body.Bytes(), &g1)
	if len(g1.DefaultChannelIDs) != 1 || g1.DefaultChannelIDs[0] != ch.ID {
		t.Fatalf("expected group default_channel_ids saved, got %+v", g1)
	}

	g2Rec := doAuth(http.MethodPost, "/api/groups", `{"name":"Backup Group","sort_order":2}`)
	var g2 db.TargetGroup
	_ = json.Unmarshal(g2Rec.Body.Bytes(), &g2)

	// Bulk assign tgt1 & tgt2 into g1
	assignRec := doAuth(http.MethodPut, "/api/groups/"+g1.ID.String()+"/targets", fmt.Sprintf(`{"target_ids":[%q,%q]}`, tgt1ID.String(), tgt2ID.String()))
	if assignRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/groups/{id}/targets got %d (%s)", assignRec.Code, assignRec.Body.String())
	}
	if store.targets[0].GroupID == nil || *store.targets[0].GroupID != g1.ID || store.targets[1].GroupID == nil || *store.targets[1].GroupID != g1.ID {
		t.Fatalf("expected both targets assigned to g1, got %+v", store.targets)
	}

	// Group Mute
	muteRec := doAuth(http.MethodPost, "/api/groups/"+g1.ID.String()+"/mute", `{"duration_min":60}`)
	if muteRec.Code != http.StatusOK {
		t.Fatalf("POST /api/groups/{id}/mute got %d (%s)", muteRec.Code, muteRec.Body.String())
	}
	if store.targets[0].MutedUntil == nil || store.targets[1].MutedUntil == nil {
		t.Fatalf("expected both targets in g1 muted, got %+v", store.targets)
	}

	// Group Alerting OFF -> turns off target alerts AND auto-closes open incident on tgt1
	alertOffRec := doAuth(http.MethodPut, "/api/groups/"+g1.ID.String()+"/alerting", `{"alerts_enabled":false}`)
	if alertOffRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/groups/{id}/alerting got %d (%s)", alertOffRec.Code, alertOffRec.Body.String())
	}
	if store.targets[0].AlertsEnabled || store.incidents[0].Status != "resolved" {
		t.Fatalf("expected group alerting OFF to disable targets and resolve open incidents: targets=%+v inc=%+v", store.targets, store.incidents)
	}

	// 6. Safe Channel Deletion -> removes channel from group default_channel_ids & auto-disables exclusive rule
	store.alertRules = append(store.alertRules, db.AlertRule{
		ID:         uuid.New(),
		Name:       "Exclusive Rule",
		Metric:     "loss_pct",
		ChannelIDs: []uuid.UUID{ch.ID},
		Enabled:    true,
	})
	delChRec := doAuth(http.MethodDelete, "/api/alerts/channels/"+ch.ID.String(), "")
	if delChRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/alerts/channels/{id} got %d (%s), want 200", delChRec.Code, delChRec.Body.String())
	}
	var delRes db.DeleteChannelResult
	_ = json.Unmarshal(delChRec.Body.Bytes(), &delRes)
	if !delRes.Deleted || delRes.UpdatedGroupCount != 1 || delRes.UpdatedRuleCount != 1 || len(delRes.DisabledRuleNames) != 1 || delRes.DisabledRuleNames[0] != "Exclusive Rule" {
		t.Fatalf("unexpected DeleteChannelResult: %+v", delRes)
	}
	if store.alertRules[0].Enabled {
		t.Fatalf("expected exclusive rule auto-disabled on channel delete")
	}

	// 7. Delete Group g1 with reassign_to=g2 -> targets move to g2 instead of becoming ungrouped
	delGrpRec := doAuth(http.MethodDelete, "/api/groups/"+g1.ID.String()+"?reassign_to="+g2.ID.String(), "")
	if delGrpRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/groups/{id}?reassign_to= got %d (%s), want 204", delGrpRec.Code, delGrpRec.Body.String())
	}
	if store.targets[0].GroupID == nil || *store.targets[0].GroupID != g2.ID || store.targets[1].GroupID == nil || *store.targets[1].GroupID != g2.ID {
		t.Fatalf("expected targets reassigned to g2, got %+v", store.targets)
	}

	// 8. Manual close incident triggers IncidentStateClearer.ClearIncidentState
	inc2ID := uuid.New()
	store.incidents = append(store.incidents, db.Incident{
		ID:        inc2ID,
		RuleID:    ruleID,
		TargetID:  &tgt2ID,
		Status:    "open",
		Severity:  "warn",
		StartedAt: time.Now().UTC(),
	})
	closeRec := doAuth(http.MethodPost, "/api/alerts/incidents/"+inc2ID.String()+"/close", "")
	if closeRec.Code != http.StatusOK {
		t.Fatalf("POST /api/alerts/incidents/{id}/close got %d (%s)", closeRec.Code, closeRec.Body.String())
	}
	if len(clearer.cleared) != 1 || clearer.cleared[0].ruleID != ruleID || clearer.cleared[0].targetID == nil || *clearer.cleared[0].targetID != tgt2ID {
		t.Fatalf("expected ClearIncidentState invoked with ruleID & tgt2ID, got %+v", clearer.cleared)
	}
}

func TestShareGraphEndpointsIsolationAndSettings(t *testing.T) {
	hash, err := auth.HashPassword("supersecret123")
	if err != nil {
		t.Fatal(err)
	}
	targetA := uuid.New()
	targetB := uuid.New()
	probeID := uuid.New()

	store := &fakeStore{
		adminHash: hash,
		brandName: "NOC-Corp",
		probes: []db.Probe{
			{ID: probeID, Name: "POP-JKT-01", LocationLabel: "Jakarta", Status: "online"},
		},
		targets: []db.Target{
			{ID: targetA, Name: "Core-A", Host: "1.1.1.1", ProbeType: "icmp", IntervalSec: 5, Enabled: true, AlertsEnabled: true},
			{ID: targetB, Name: "Secret-B", Host: "10.99.0.1", ProbeType: "icmp", IntervalSec: 5, Enabled: true, AlertsEnabled: true},
		},
		settings: &db.SystemSettings{
			RawRetentionDays:  14,
			AggRetentionDays:  730,
			DefaultQuorumMin:  2,
			BrandName:         "NOC-Corp",
			AlertingEnabled:   true,
			PublicBaseURL:     "https://smoker.noc.test",
			AlertLinkMode:     "share",
			ShareLinkTTLHours: 168,
			UpdatedAt:         time.Now().UTC(),
		},
	}

	cfg := config.CentralConfig{
		JWTSecret:        "test-jwt-secret-at-least-32-chars!!",
		AppEncryptionKey: "test-aes-secret-at-least-32-chars!!",
		CookieSecure:     "false",
	}
	router := NewRouter(Dependencies{
		Config: cfg,
		Store:  store,
		Cache:  ingest.NewRollingCache(time.Minute),
		Hub:    &fakeHub{},
		AESKey: auth.DeriveAESKey(cfg.AppEncryptionKey),
	})

	// 1. Unauthenticated cannot create share links
	unauthCreate := httptest.NewRequest(http.MethodPost, "/api/targets/"+targetA.String()+"/share-link", nil)
	unauthCreateRec := httptest.NewRecorder()
	router.ServeHTTP(unauthCreateRec, unauthCreate)
	if unauthCreateRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth POST /api/targets/{id}/share-link got %d, want 401", unauthCreateRec.Code)
	}

	// 2. Login as Admin & mint share link for targetA with custom incident window
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"supersecret123"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	adminCookie := loginRec.Result().Cookies()[0]

	fromWin := time.Now().UTC().Add(-2 * time.Hour).Unix()
	toWin := time.Now().UTC().Add(-1 * time.Hour).Unix()
	mintBody := fmt.Sprintf(`{"ttl_hours":24,"from_sec":%d,"to_sec":%d}`, fromWin, toWin)
	mintReq := httptest.NewRequest(http.MethodPost, "/api/targets/"+targetA.String()+"/share-link", bytes.NewBufferString(mintBody))
	mintReq.AddCookie(adminCookie)
	mintRec := httptest.NewRecorder()
	router.ServeHTTP(mintRec, mintReq)
	if mintRec.Code != http.StatusOK {
		t.Fatalf("admin POST /api/targets/{id}/share-link got %d (%s), want 200", mintRec.Code, mintRec.Body.String())
	}
	var minted struct {
		Token     string     `json:"token"`
		Path      string     `json:"path"`
		URL       string     `json:"url"`
		ExpiresAt *time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(mintRec.Body.Bytes(), &minted); err != nil {
		t.Fatalf("decode minted share link: %v", err)
	}
	if minted.Token == "" || minted.URL != "https://smoker.noc.test/share/"+minted.Token || minted.ExpiresAt == nil {
		t.Fatalf("unexpected minted payload: %+v", minted)
	}

	// 3. Guest fetches /api/share/series with valid token -> receives ONLY targetA + default_window + is_admin=false + no-store
	seriesReq := httptest.NewRequest(http.MethodGet, "/api/share/series", nil)
	seriesReq.Header.Set("X-Share-Token", minted.Token)
	seriesRec := httptest.NewRecorder()
	router.ServeHTTP(seriesRec, seriesReq)
	if seriesRec.Code != http.StatusOK {
		t.Fatalf("GET /api/share/series got %d (%s), want 200", seriesRec.Code, seriesRec.Body.String())
	}
	if seriesRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", seriesRec.Header().Get("Cache-Control"))
	}
	var rawMap map[string]any
	_ = json.Unmarshal(seriesRec.Body.Bytes(), &rawMap)
	tgtObj := rawMap["target"].(map[string]any)
	if tgtObj["id"] != targetA.String() || tgtObj["name"] != "Core-A" {
		t.Fatalf("expected targetA in share response, got %+v", tgtObj)
	}
	if _, leaked := tgtObj["alerts_enabled"]; leaked {
		t.Fatalf("share target DTO should not expose admin alerts_enabled field")
	}
	if rawMap["range"] != "custom" || rawMap["is_admin"] != false || rawMap["brand_name"] != "NOC-Corp" {
		t.Fatalf("unexpected share metadata: range=%v is_admin=%v brand=%v", rawMap["range"], rawMap["is_admin"], rawMap["brand_name"])
	}

	// 4. Explicit ?range=24h overrides default_window; even if query includes target_id=targetB, it MUST still serve targetA
	overrideReq := httptest.NewRequest(http.MethodGet, "/api/share/series?range=24h&target_id="+targetB.String(), nil)
	overrideReq.Header.Set("X-Share-Token", minted.Token)
	overrideRec := httptest.NewRecorder()
	router.ServeHTTP(overrideRec, overrideReq)
	if overrideRec.Code != http.StatusOK {
		t.Fatalf("GET /api/share/series?range=24h got %d, want 200", overrideRec.Code)
	}
	var overrideMap map[string]any
	_ = json.Unmarshal(overrideRec.Body.Bytes(), &overrideMap)
	if overrideMap["range"] != "24h" || overrideMap["target"].(map[string]any)["id"] != targetA.String() {
		t.Fatalf("share endpoint must ignore target_id override and honor range=24h, got %+v", overrideMap)
	}

	// 5. Logged-in Admin visiting /api/share/series sees is_admin=true
	adminShareReq := httptest.NewRequest(http.MethodGet, "/api/share/series", nil)
	adminShareReq.Header.Set("X-Share-Token", minted.Token)
	adminShareReq.AddCookie(adminCookie)
	adminShareRec := httptest.NewRecorder()
	router.ServeHTTP(adminShareRec, adminShareReq)
	var adminShareMap map[string]any
	_ = json.Unmarshal(adminShareRec.Body.Bytes(), &adminShareMap)
	if adminShareMap["is_admin"] != true {
		t.Fatalf("expected is_admin=true when admin cookie present, got %v", adminShareMap["is_admin"])
	}

	// 6. Read-only MTR history succeeds with valid token; invalid & expired tokens get 401
	mtrReq := httptest.NewRequest(http.MethodGet, "/api/share/mtr?limit=10", nil)
	mtrReq.Header.Set("X-Share-Token", minted.Token)
	mtrRec := httptest.NewRecorder()
	router.ServeHTTP(mtrRec, mtrReq)
	if mtrRec.Code != http.StatusOK {
		t.Fatalf("GET /api/share/mtr got %d, want 200", mtrRec.Code)
	}

	expiredTok, _ := auth.SignShareToken(cfg.JWTSecret, auth.ShareTokenClaims{
		TargetID:  targetA,
		ExpiresAt: time.Now().UTC().Add(-time.Minute).Unix(),
	})
	expReq := httptest.NewRequest(http.MethodGet, "/api/share/series", nil)
	expReq.Header.Set("X-Share-Token", expiredTok)
	expRec := httptest.NewRecorder()
	router.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusUnauthorized || !strings.Contains(expRec.Body.String(), "share_token_expired") {
		t.Fatalf("expired share token got %d (%s), want 401 share_token_expired", expRec.Code, expRec.Body.String())
	}

	badReq := httptest.NewRequest(http.MethodGet, "/api/share/series", nil)
	badReq.Header.Set("X-Share-Token", "tampered.token")
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized || !strings.Contains(badRec.Body.String(), "invalid_share_token") {
		t.Fatalf("invalid share token got %d (%s), want 401 invalid_share_token", badRec.Code, badRec.Body.String())
	}

	// 7. PUT /api/settings validates alert_link_mode & share_link_ttl_hours
	badModeReq := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewBufferString(`{"alert_link_mode":"evil"}`))
	badModeReq.AddCookie(adminCookie)
	badModeRec := httptest.NewRecorder()
	router.ServeHTTP(badModeRec, badModeReq)
	if badModeRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid alert_link_mode got %d, want 400", badModeRec.Code)
	}

	okSettingsReq := httptest.NewRequest(http.MethodPut, "/api/settings", bytes.NewBufferString(`{"alert_link_mode":"dashboard","share_link_ttl_hours":720}`))
	okSettingsReq.AddCookie(adminCookie)
	okSettingsRec := httptest.NewRecorder()
	router.ServeHTTP(okSettingsRec, okSettingsReq)
	if okSettingsRec.Code != http.StatusOK {
		t.Fatalf("valid settings update got %d (%s), want 200", okSettingsRec.Code, okSettingsRec.Body.String())
	}
	var stResp settingsResponse
	_ = json.Unmarshal(okSettingsRec.Body.Bytes(), &stResp)
	if stResp.AlertLinkMode != "dashboard" || stResp.ShareLinkTTLHours != 720 {
		t.Fatalf("unexpected updated settings: mode=%q ttl=%d", stResp.AlertLinkMode, stResp.ShareLinkTTLHours)
	}
}

func TestTVSeriesCompactDensityProbeFilterCacheAndGzip(t *testing.T) {
	hash, _ := auth.HashPassword("secret1234")
	tgt1 := uuid.New()
	p1 := uuid.New()
	p2 := uuid.New()
	store := &fakeStore{
		adminHash: hash,
		probes: []db.Probe{
			{ID: p1, Name: "Probe-1", Status: "online"},
			{ID: p2, Name: "Probe-2", Status: "online"},
		},
		targets: []db.Target{
			{ID: tgt1, Name: "Core-GW", Host: "1.1.1.1", ProbeType: "icmp", IntervalSec: 5, TimeoutMs: 1000, Enabled: true, AssignAllProbes: true},
		},
	}
	router := NewRouter(Dependencies{
		Config: config.CentralConfig{
			JWTSecret:        "test-jwt-secret-1234567890abcdef",
			NocTVAllowUnauth: true,
		},
		Store: store,
		Cache: ingest.NewRollingCache(10 * time.Minute),
	})

	// 1. Invalid density returns 400
	badDensReq := httptest.NewRequest(http.MethodGet, "/api/tv/series?range=24h&density=bogus", nil)
	badDensRec := httptest.NewRecorder()
	router.ServeHTTP(badDensRec, badDensReq)
	if badDensRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid density got %d, want 400", badDensRec.Code)
	}

	// 2. First request with duplicate target ids, probe_ids, density=compact & Accept-Encoding: gzip -> MISS + gzip
	qs := fmt.Sprintf("/api/tv/series?range=24h&density=compact&ids=%s,%s&probe_ids=%s,%s", tgt1, tgt1, p1, p1)
	req1 := httptest.NewRequest(http.MethodGet, qs, nil)
	req1.Header.Set("Accept-Encoding", "gzip")
	rec1 := httptest.NewRecorder()
	router.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first /api/tv/series got %d (%s), want 200", rec1.Code, rec1.Body.String())
	}
	if rec1.Header().Get("X-Smoker-Cache") != "MISS" {
		t.Fatalf("expected X-Smoker-Cache=MISS, got %q", rec1.Header().Get("X-Smoker-Cache"))
	}
	if rec1.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("expected Content-Encoding=gzip, got %q", rec1.Header().Get("Content-Encoding"))
	}
	gzr, err := gzip.NewReader(rec1.Body)
	if err != nil {
		t.Fatalf("gzip decode failed: %v", err)
	}
	plainBytes, err := io.ReadAll(gzr)
	_ = gzr.Close()
	if err != nil || !strings.Contains(string(plainBytes), `"range":"24h"`) {
		t.Fatalf("unexpected decoded body: %q (err=%v)", string(plainBytes), err)
	}
	if store.batchSeriesCalls != 1 || len(store.lastBatchIDs) != 1 || !store.lastBatchWin.Compact || len(store.lastBatchWin.ProbeIDs) != 1 || store.lastBatchWin.ProbeIDs[0] != p1 {
		t.Fatalf("unexpected store query args: calls=%d ids=%v win=%+v", store.batchSeriesCalls, store.lastBatchIDs, store.lastBatchWin)
	}

	// 3. Second identical request hits memory cache without re-querying DB
	req2 := httptest.NewRequest(http.MethodGet, qs, nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK || rec2.Header().Get("X-Smoker-Cache") != "HIT" || store.batchSeriesCalls != 1 {
		t.Fatalf("expected cache HIT without second DB query: code=%d hdr=%q calls=%d", rec2.Code, rec2.Header().Get("X-Smoker-Cache"), store.batchSeriesCalls)
	}

	// 4. Mutation (simulate target) invalidates series cache so next fetch is a fresh MISS
	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"secret1234"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	adminCookie := loginRec.Result().Cookies()[0]
	simReq := httptest.NewRequest(http.MethodPost, "/api/targets/"+tgt1.String()+"/simulate", bytes.NewBufferString(`{"mode":"high_latency","duration_sec":30}`))
	simReq.AddCookie(adminCookie)
	simRec := httptest.NewRecorder()
	router.ServeHTTP(simRec, simReq)
	if simRec.Code != http.StatusOK {
		t.Fatalf("simulate target got %d (%s), want 200", simRec.Code, simRec.Body.String())
	}

	req3 := httptest.NewRequest(http.MethodGet, qs, nil)
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK || rec3.Header().Get("X-Smoker-Cache") != "MISS" || store.batchSeriesCalls != 2 {
		t.Fatalf("expected cache MISS after simulation invalidation: code=%d hdr=%q calls=%d", rec3.Code, rec3.Header().Get("X-Smoker-Cache"), store.batchSeriesCalls)
	}
}

func TestWebhookChannelBlocksSSRFAndSanitizesTestErrors(t *testing.T) {
	t.Parallel()

	pwHash, err := auth.HashPassword("secret1234")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	store := &fakeStore{adminHash: pwHash}
	cache := ingest.NewRollingCache(10 * time.Minute)
	aesKey := auth.DeriveAESKey("router-ssrf-test-encryption-key-32b")

	// Mock upstream webhook returning a secret internal error banner.
	badHook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("INTERNAL_SECRET_TOKEN_LEAK"))
	}))
	defer badHook.Close()

	router := NewRouter(Dependencies{
		Config: config.CentralConfig{
			JWTSecret:        "router-ssrf-test-jwt-secret-32-chars",
			AppEncryptionKey: "router-ssrf-test-encryption-key-32b",
		},
		Store:    store,
		Cache:    cache,
		Notifier: alerts.NewNotifier(),
		AESKey:   aesKey,
	})

	loginReq := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewBufferString(`{"username":"admin","password":"secret1234"}`))
	loginRec := httptest.NewRecorder()
	router.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("admin login failed: %d", loginRec.Code)
	}
	adminCookie := loginRec.Result().Cookies()[0]

	// 1. Creating a webhook channel targeting internal Caddy Admin or metadata IP MUST be blocked with 400.
	for _, blockedURL := range []string{
		"http://gateway:2019/load",
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:8080/api/settings",
		"http://10.0.0.5:5678/webhook",
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/alerts/channels", bytes.NewBufferString(
			`{"name":"Blocked","type":"webhook","webhook_url":"`+blockedURL+`"}`,
		))
		req.AddCookie(adminCookie)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("create webhook %q got %d (%s), want 400", blockedURL, rec.Code, rec.Body.String())
		}
	}

	// 2. Testing a failing webhook via custom test notifier MUST NOT leak raw upstream body to client.
	routerTestHook := NewRouter(Dependencies{
		Config: config.CentralConfig{
			JWTSecret:        "router-ssrf-test-jwt-secret-32-chars",
			AppEncryptionKey: "router-ssrf-test-encryption-key-32b",
		},
		Store:    store,
		Cache:    cache,
		Notifier: alerts.NewNotifierWithHTTP(badHook.Client(), badHook.URL),
		AESKey:   aesKey,
	})
	enc, _ := auth.EncryptAESGCM(aesKey, []byte(`{"webhook_url":"`+badHook.URL+`"}`))
	ch, err := store.CreateAlertChannel(context.Background(), "webhook", "Failing Hook", enc, badHook.URL, "all", true)
	if err != nil {
		t.Fatalf("CreateAlertChannel failed: %v", err)
	}
	testReq := httptest.NewRequest(http.MethodPost, "/api/alerts/channels/"+ch.ID.String()+"/test", nil)
	testReq.AddCookie(adminCookie)
	testRec := httptest.NewRecorder()
	routerTestHook.ServeHTTP(testRec, testReq)
	if testRec.Code != http.StatusBadGateway {
		t.Fatalf("test failing webhook got %d (%s), want 502", testRec.Code, testRec.Body.String())
	}
	if strings.Contains(testRec.Body.String(), "INTERNAL_SECRET_TOKEN_LEAK") {
		t.Fatalf("test webhook response leaked raw upstream body: %s", testRec.Body.String())
	}
	if !strings.Contains(testRec.Body.String(), "HTTP 500") {
		t.Fatalf("expected sanitized HTTP 500 detail, got: %s", testRec.Body.String())
	}
}

type mockHARole struct {
	primary atomic.Bool
}

func (m *mockHARole) IsPrimary() bool { return m.primary.Load() }
func (m *mockHARole) Role() string {
	if m.primary.Load() {
		return "primary"
	}
	return "standby"
}

func TestHARoleReadinessAndStandbyGuard(t *testing.T) {
	t.Parallel()

	pwHash, err := auth.HashPassword("secret1234")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	store := &fakeStore{adminHash: pwHash}
	role := &mockHARole{}
	role.primary.Store(false)

	router := NewRouter(Dependencies{
		Config: config.CentralConfig{
			JWTSecret:        "ha-router-test-jwt-secret-32chars!",
			AppEncryptionKey: "ha-router-test-enc-key-32-bytes!!",
			NocTVAllowUnauth: true,
		},
		Store:  store,
		Cache:  ingest.NewRollingCache(5 * time.Minute),
		Hub:    &fakeHub{},
		HARole: role,
	})

	// 1. In Standby mode: /healthz is 200 (liveness), /readyz is 503 (LB readiness), API/WS blocked with 503.
	hRec := httptest.NewRecorder()
	router.ServeHTTP(hRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if hRec.Code != http.StatusOK || !strings.Contains(hRec.Body.String(), `"role":"standby"`) {
		t.Fatalf("standby /healthz = %d (%s), want 200 with role=standby", hRec.Code, hRec.Body.String())
	}

	rRec := httptest.NewRecorder()
	router.ServeHTTP(rRec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rRec.Code != http.StatusServiceUnavailable || !strings.Contains(rRec.Body.String(), `"status":"standby"`) {
		t.Fatalf("standby /readyz = %d (%s), want 503 with status=standby", rRec.Code, rRec.Body.String())
	}

	apiRec := httptest.NewRecorder()
	router.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil))
	if apiRec.Code != http.StatusServiceUnavailable || apiRec.Header().Get("Retry-After") != "5" {
		t.Fatalf("standby /api/tv/matrix = %d (Retry-After=%q), want 503", apiRec.Code, apiRec.Header().Get("Retry-After"))
	}

	wsRec := httptest.NewRecorder()
	router.ServeHTTP(wsRec, httptest.NewRequest(http.MethodGet, "/ws/probe", nil))
	if wsRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("standby /ws/probe = %d, want 503", wsRec.Code)
	}

	// 2. After promotion to Primary: /readyz flips to 200 (role=primary) and /api/tv/matrix serves traffic.
	role.primary.Store(true)

	rRec2 := httptest.NewRecorder()
	router.ServeHTTP(rRec2, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rRec2.Code != http.StatusOK || !strings.Contains(rRec2.Body.String(), `"role":"primary"`) {
		t.Fatalf("primary /readyz = %d (%s), want 200 with role=primary", rRec2.Code, rRec2.Body.String())
	}

	apiRec2 := httptest.NewRecorder()
	router.ServeHTTP(apiRec2, httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil))
	if apiRec2.Code != http.StatusOK {
		t.Fatalf("primary /api/tv/matrix = %d (%s), want 200", apiRec2.Code, apiRec2.Body.String())
	}
}

func TestClusterStatusAdminOnlyAndPayloads(t *testing.T) {
	t.Parallel()

	secret := "cluster-status-test-secret-32chars!"
	probeA := uuid.New()
	probeB := uuid.New()
	store := &fakeStore{
		probes: []db.Probe{
			{ID: probeA, Name: "CYBER-JK1", LocationLabel: "DC Cyber 1", IsLocal: true, Status: "online", ClockOffsetMs: -0.4, PendingBacklogCount: 0, AssignedTargetCount: 1, MonitoredTargetCount: 2},
			{ID: probeB, Name: "DC-NAKULA", LocationLabel: "Bali", IsLocal: false, Status: "offline", ClockOffsetMs: 2.3, PendingBacklogCount: 15, AssignedTargetCount: 1, MonitoredTargetCount: 2},
		},
		targets: []db.Target{
			{ID: uuid.New(), Name: "Shared-Edge", Enabled: true, AssignAllProbes: false, ProbeIDs: []uuid.UUID{probeA, probeB}},
			{ID: uuid.New(), Name: "Global-DNS", Enabled: true, AssignAllProbes: true},
		},
		clusterDBStats: db.ClusterDBStats{
			PGVersion:         "16.15",
			InRecovery:        false,
			AdvisoryLockHeld:  true,
			DBSizeBytes:       150_000_000,
			SamplesTableBytes: 54_000_000,
			MaxSlotWalKeepMB:  4096,
			PoolAcquiredConns: 2,
			PoolIdleConns:     3,
			PoolTotalConns:    5,
			PoolMaxConns:      20,
			Replicas: []db.ClusterHAReplica{
				{ApplicationName: "walreceiver", ClientAddr: "10.99.0.2", State: "streaming", SyncState: "async", ReplayLagBytes: 0, ReplayLagMs: 4},
			},
			Slots: []db.ClusterHASlot{
				{SlotName: "smoker_standby_1", Active: true, RestartLSN: "0/1400A280", WalRetainedBytes: 16 * 1024 * 1024, SafeWalSizeBytes: 4080 * 1024 * 1024},
			},
		},
	}

	haCoord := ha.NewCoordinator(ha.ModeActivePassive, nil)
	role := &mockHARole{}
	role.primary.Store(true)
	_ = haCoord

	srv, router := NewServer(Dependencies{
		Config: config.CentralConfig{
			JWTSecret:          secret,
			AppEncryptionKey:   "cluster-status-enc-key-32-bytes!!",
			ExternalAccessMode: "nginx",
			HAMode:             ha.ModeActivePassive,
			HADBBindAddr:       "10.50.0.10",
			HADBPort:           5432,
			HAPeerCIDR:         "10.50.0.11/32",
			AppPort:            8080,
		},
		Store:  store,
		Cache:  ingest.NewRollingCache(5 * time.Minute),
		Hub:    &fakeHub{runtimeStats: wshub.HubRuntimeStats{ConnectedProbes: 1, ConnectedUIClients: 2}},
		HARole: role,
	})
	srv.sessionMu.Lock()
	srv.sessionState.subEnabled = true
	srv.sessionState.subUsername = "noc-op"
	srv.sessionState.subRole = auth.RoleOperator
	srv.sessionState.subVersion = 1
	srv.sessionMu.Unlock()

	// 1. Unauthenticated -> 401
	unauthRec := httptest.NewRecorder()
	router.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, "/api/cluster/status", nil))
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /api/cluster/status = %d, want 401", unauthRec.Code)
	}

	// 2. Non-admin (operator) -> 403
	opTok, err := auth.SignRoleSessionToken(secret, "noc-op", auth.RoleOperator, 1, time.Hour, time.Now().UTC())
	if err != nil {
		t.Fatalf("SignRoleSessionToken(operator): %v", err)
	}
	opReq := httptest.NewRequest(http.MethodGet, "/api/cluster/status", nil)
	opReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: opTok})
	opRec := httptest.NewRecorder()
	router.ServeHTTP(opRec, opReq)
	if opRec.Code != http.StatusForbidden {
		t.Fatalf("operator /api/cluster/status = %d, want 403", opRec.Code)
	}

	// 3. Admin -> 200 with full HA, DB, Central, Probes & Targets payload
	admTok, err := auth.SignRoleSessionToken(secret, "admin", auth.RoleAdmin, 1, time.Hour, time.Now().UTC())
	if err != nil {
		t.Fatalf("SignRoleSessionToken(admin): %v", err)
	}
	admReq := httptest.NewRequest(http.MethodGet, "/api/cluster/status", nil)
	admReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: admTok})
	admRec := httptest.NewRecorder()
	router.ServeHTTP(admRec, admReq)
	if admRec.Code != http.StatusOK {
		t.Fatalf("admin /api/cluster/status = %d (%s), want 200", admRec.Code, admRec.Body.String())
	}

	var got clusterStatusResponse
	if err := json.Unmarshal(admRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal cluster status: %v", err)
	}
	if got.HA.Mode != ha.ModeActivePassive || got.HA.Role != "primary" || !got.HA.AdvisoryLockHeld || got.HA.MaxSlotWalKeepMB != 4096 || got.HA.DBBindAddr != "10.50.0.10" || got.HA.DBPort != 5432 || got.HA.PeerCIDR != "10.50.0.11/32" || got.Central.AppPort != 8080 || got.Central.Version == "" {
		t.Fatalf("unexpected HA status: %+v central=%+v", got.HA, got.Central)
	}
	if len(got.HA.Replicas) != 1 || got.HA.Replicas[0].ClientAddr != "10.99.0.2" || len(got.HA.Slots) != 1 {
		t.Fatalf("unexpected HA replicas/slots: %+v", got.HA)
	}
	if got.Probes.Total != 2 || got.Probes.Online != 1 || got.Probes.Offline != 1 || got.Probes.BacklogRows != 15 || got.Probes.WorstClockSkewMs != 2.3 {
		t.Fatalf("unexpected probes summary: %+v", got.Probes)
	}
	if got.Targets.Total != 2 || got.Targets.Enabled != 2 || got.Central.WSConnectedProbes != 1 || got.Central.WSConnectedClients != 2 {
		t.Fatalf("unexpected targets/hub stats: targets=%+v central=%+v", got.Targets, got.Central)
	}

	// 4. Deleting probeB while explicitly assigned to a shared target (with probeA) is now blocked with 409 Conflict
	delReq := httptest.NewRequest(http.MethodDelete, "/api/probes/"+probeB.String(), nil)
	delReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: admTok})
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusConflict || !strings.Contains(delRec.Body.String(), "Shared-Edge") {
		t.Fatalf("DELETE explicitly assigned probeB = %d (%s), want 409 mentioning Shared-Edge", delRec.Code, delRec.Body.String())
	}
}

func TestNotificationRoutesCRUDValidationAndTestDelivery(t *testing.T) {
	secret := "test-session-secret-routes-1234567890"
	aesKey := auth.DeriveAESKey("test-aes-key-routes-1234567890")
	grpID := uuid.New()
	tgtID := uuid.New()
	chTG := uuid.New()
	chWH := uuid.New()

	tgRaw, _ := json.Marshal(alerts.ChannelSecret{
		BotToken: "12345:TESTBOT",
		ChatID:   "-100999888",
		ThreadID: 10,
	})
	tgEnc, _ := auth.EncryptAESGCM(aesKey, tgRaw)
	whRaw, _ := json.Marshal(alerts.ChannelSecret{
		WebhookURL: "https://hooks.example.test/noc",
	})
	whEnc, _ := auth.EncryptAESGCM(aesKey, whRaw)

	var lastTGPayload map[string]any
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&lastTGPayload)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":777}}`))
	}))
	defer tgSrv.Close()

	st := &fakeStore{
		groups: []db.TargetGroup{{ID: grpID, Name: "Backbone"}},
		targets: []db.Target{{
			ID:      tgtID,
			GroupID: &grpID,
			Name:    "Core-BGP-1",
			Host:    "10.0.0.1",
			Enabled: true,
		}},
		alertChannels: []db.AlertChannel{
			{ID: chTG, Type: "telegram", Name: "NOC Supergroup", ConfigEncrypted: tgEnc, ConfigHint: "chat:-100999888 · thread:10", SeverityFilter: "all", Enabled: true},
			{ID: chWH, Type: "webhook", Name: "Discord Ops", ConfigEncrypted: whEnc, ConfigHint: "https://hooks.example.test/...", SeverityFilter: "all", Enabled: true},
		},
	}

	srv, router := NewServer(Dependencies{
		Config:   config.CentralConfig{JWTSecret: secret},
		Store:    st,
		Cache:    ingest.NewRollingCache(time.Minute),
		Notifier: alerts.NewNotifierWithHTTP(tgSrv.Client(), tgSrv.URL),
		AESKey:   aesKey,
	})
	srv.sessionMu.Lock()
	srv.sessionState.subEnabled = true
	srv.sessionState.subUsername = "ops"
	srv.sessionState.subRole = auth.RoleOperator
	srv.sessionState.subVersion = 1
	srv.sessionMu.Unlock()

	admTok, _ := auth.SignRoleSessionToken(secret, "admin", auth.RoleAdmin, 1, time.Hour, time.Now().UTC())
	opTok, _ := auth.SignRoleSessionToken(secret, "ops", auth.RoleOperator, 1, time.Hour, time.Now().UTC())

	// 1. Validation rejects telegram_thread_id on webhook channel
	badBody := fmt.Sprintf(`{"scope_type":"group","group_id":%q,"channel_id":%q,"telegram_thread_id":202,"topic_label":"Backbone"}`, grpID, chWH)
	req := httptest.NewRequest(http.MethodPost, "/api/alerts/routes", strings.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: admTok})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST thread_id on webhook = %d (%s), want 400", rec.Code, rec.Body.String())
	}

	// 2. Operator gets 403 on create, 200 on GET
	goodBody := fmt.Sprintf(`{"scope_type":"group","group_id":%q,"channel_id":%q,"telegram_thread_id":202,"topic_label":"Backbone","severity_filter":"critical"}`, grpID, chTG)
	opPost := httptest.NewRequest(http.MethodPost, "/api/alerts/routes", strings.NewReader(goodBody))
	opPost.Header.Set("Content-Type", "application/json")
	opPost.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: opTok})
	opRec := httptest.NewRecorder()
	router.ServeHTTP(opRec, opPost)
	if opRec.Code != http.StatusForbidden {
		t.Fatalf("operator POST /api/alerts/routes = %d, want 403", opRec.Code)
	}

	// 3. Admin creates group route with Telegram topic thread override
	createReq := httptest.NewRequest(http.MethodPost, "/api/alerts/routes", strings.NewReader(goodBody))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: admTok})
	createRec := httptest.NewRecorder()
	router.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/alerts/routes = %d (%s), want 201", createRec.Code, createRec.Body.String())
	}
	var created db.NotificationRoute
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created route: %v", err)
	}
	if created.ScopeType != "group" || created.TelegramThreadID == nil || *created.TelegramThreadID != 202 || created.TopicLabel != "Backbone" || created.SeverityFilter != "critical" {
		t.Fatalf("unexpected created route: %+v", created)
	}

	// 4. POST /api/alerts/routes/{id}/test delivers to exact override message_thread_id (202, not channel default 10)
	testReq := httptest.NewRequest(http.MethodPost, "/api/alerts/routes/"+created.ID.String()+"/test", nil)
	testReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: admTok})
	testRec := httptest.NewRecorder()
	router.ServeHTTP(testRec, testReq)
	if testRec.Code != http.StatusOK {
		t.Fatalf("POST /api/alerts/routes/{id}/test = %d (%s), want 200", testRec.Code, testRec.Body.String())
	}
	gotThread, _ := lastTGPayload["message_thread_id"].(float64)
	if int64(gotThread) != 202 {
		t.Fatalf("route test message_thread_id = %v, want 202 (payload=%+v)", lastTGPayload["message_thread_id"], lastTGPayload)
	}

	// 5. Fast toggle PUT {"enabled": false} preserves existing fields
	togReq := httptest.NewRequest(http.MethodPut, "/api/alerts/routes/"+created.ID.String(), strings.NewReader(`{"enabled":false}`))
	togReq.Header.Set("Content-Type", "application/json")
	togReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: admTok})
	togRec := httptest.NewRecorder()
	router.ServeHTTP(togRec, togReq)
	if togRec.Code != http.StatusOK {
		t.Fatalf("PUT toggle route = %d (%s), want 200", togRec.Code, togRec.Body.String())
	}
	var toggled db.NotificationRoute
	_ = json.Unmarshal(togRec.Body.Bytes(), &toggled)
	if toggled.Enabled || toggled.TelegramThreadID == nil || *toggled.TelegramThreadID != 202 {
		t.Fatalf("unexpected toggled route: %+v", toggled)
	}

	// 6. Operator can GET /api/alerts/routes
	opGet := httptest.NewRequest(http.MethodGet, "/api/alerts/routes", nil)
	opGet.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: opTok})
	opGetRec := httptest.NewRecorder()
	router.ServeHTTP(opGetRec, opGet)
	if opGetRec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/alerts/routes = %d, want 200", opGetRec.Code)
	}

	// 7. DELETE /api/alerts/routes/{id} removes route
	delRouteReq := httptest.NewRequest(http.MethodDelete, "/api/alerts/routes/"+created.ID.String(), nil)
	delRouteReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: admTok})
	delRouteRec := httptest.NewRecorder()
	router.ServeHTTP(delRouteRec, delRouteReq)
	if delRouteRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/alerts/routes/{id} = %d, want 204", delRouteRec.Code)
	}
}

func TestProbeIPAndVersionRedactedForPublicTVAndNonAdmin(t *testing.T) {
	secret := "test-session-secret-redact-1234567890"
	st := &fakeStore{
		probes: []db.Probe{{
			ID:            uuid.New(),
			Name:          "DC-NAKULA",
			LocationLabel: "Bali",
			IsLocal:       false,
			Status:        "online",
			AgentVersion:  "v1.4.1",
			IPAddress:     "10.20.1.8",
			PeerIP:        "203.0.113.45",
		}},
	}
	srv, router := NewServer(Dependencies{
		Config: config.CentralConfig{
			JWTSecret:        secret,
			NocTVAllowUnauth: true,
		},
		Store: st,
		Cache: ingest.NewRollingCache(time.Minute),
	})
	srv.sessionMu.Lock()
	srv.sessionState.subEnabled = true
	srv.sessionState.subUsername = "viewer"
	srv.sessionState.subRole = auth.RoleReadOnly
	srv.sessionState.subVersion = 1
	srv.sessionMu.Unlock()

	// 1. Unauthenticated public /api/tv/matrix MUST redact ip_address, peer_ip, agent_version
	tvReq := httptest.NewRequest(http.MethodGet, "/api/tv/matrix", nil)
	tvRec := httptest.NewRecorder()
	router.ServeHTTP(tvRec, tvReq)
	if tvRec.Code != http.StatusOK {
		t.Fatalf("GET /api/tv/matrix = %d, want 200", tvRec.Code)
	}
	if strings.Contains(tvRec.Body.String(), "10.20.1.8") || strings.Contains(tvRec.Body.String(), "203.0.113.45") || strings.Contains(tvRec.Body.String(), "v1.4.1") {
		t.Fatalf("public /api/tv/matrix leaked probe network/version metadata: %s", tvRec.Body.String())
	}

	// 2. Non-admin /api/probes MUST redact ip_address, peer_ip, agent_version
	roTok, _ := auth.SignRoleSessionToken(secret, "viewer", auth.RoleReadOnly, 1, time.Hour, time.Now().UTC())
	roReq := httptest.NewRequest(http.MethodGet, "/api/probes", nil)
	roReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: roTok})
	roRec := httptest.NewRecorder()
	router.ServeHTTP(roRec, roReq)
	if roRec.Code != http.StatusOK {
		t.Fatalf("readonly GET /api/probes = %d, want 200", roRec.Code)
	}
	if strings.Contains(roRec.Body.String(), "10.20.1.8") || strings.Contains(roRec.Body.String(), "203.0.113.45") {
		t.Fatalf("readonly /api/probes leaked probe IPs: %s", roRec.Body.String())
	}

	// 3. Admin /api/probes receives full ip_address, peer_ip, agent_version
	admTok, _ := auth.SignRoleSessionToken(secret, "admin", auth.RoleAdmin, 1, time.Hour, time.Now().UTC())
	admReq := httptest.NewRequest(http.MethodGet, "/api/probes", nil)
	admReq.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: admTok})
	admRec := httptest.NewRecorder()
	router.ServeHTTP(admRec, admReq)
	if admRec.Code != http.StatusOK {
		t.Fatalf("admin GET /api/probes = %d, want 200", admRec.Code)
	}
	if !strings.Contains(admRec.Body.String(), "10.20.1.8") || !strings.Contains(admRec.Body.String(), "203.0.113.45") || !strings.Contains(admRec.Body.String(), "v1.4.1") {
		t.Fatalf("admin /api/probes missing probe IP/version metadata: %s", admRec.Body.String())
	}
}
