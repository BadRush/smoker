package httpapi

import (
	"context"
	"math"
	"net/http"
	"runtime"
	"strings"
	"time"

	"smoker/internal/central/db"
	"smoker/internal/central/ha"
	"smoker/internal/central/wshub"
	"smoker/internal/version"
)

// ClusterDBStatsStore is an optional Store capability implemented by *db.Store.
type ClusterDBStatsStore interface {
	GetClusterDBStats(ctx context.Context, advisoryLockKey int64) (db.ClusterDBStats, error)
}

// HubStatsProvider is an optional HubController capability implemented by *wshub.Hub.
type HubStatsProvider interface {
	RuntimeStats() wshub.HubRuntimeStats
}

type haModeProvider interface {
	Mode() string
	AdvisoryLockKeyHex() string
}

type clusterStatusResponse struct {
	CollectedAt time.Time              `json:"collected_at"`
	HA          clusterHAStatus        `json:"ha"`
	Central     clusterCentralStatus   `json:"central"`
	Database    clusterDatabaseStatus  `json:"database"`
	Probes      clusterProbesSummary   `json:"probes"`
	Targets     clusterTargetsSummary  `json:"targets"`
}

type clusterHAStatus struct {
	Mode             string                `json:"mode"`
	Role             string                `json:"role"`
	InRecovery       bool                  `json:"in_recovery"`
	AdvisoryLockHeld bool                  `json:"advisory_lock_held"`
	AdvisoryLockKey  string                `json:"advisory_lock_key"`
	DBBindAddr       string                `json:"db_bind_addr"`
	DBPort           int                   `json:"db_port"`
	PeerCIDR         string                `json:"peer_cidr"`
	MaxSlotWalKeepMB int64                 `json:"max_slot_wal_keep_mb"`
	Replicas         []db.ClusterHAReplica `json:"replicas"`
	Slots            []db.ClusterHASlot    `json:"slots"`
}

type clusterCentralStatus struct {
	Version            string `json:"version"`
	UptimeSec          int64  `json:"uptime_sec"`
	GoVersion          string `json:"go_version"`
	Goroutines         int    `json:"goroutines"`
	MemAllocBytes      uint64 `json:"mem_alloc_bytes"`
	CacheBackend       string `json:"cache_backend"`
	WSConnectedProbes  int    `json:"ws_connected_probes"`
	WSConnectedClients int    `json:"ws_connected_clients"`
	IngressMode        string `json:"ingress_mode"`
	Domain             string `json:"domain"`
	TLSMode            string `json:"tls_mode"`
	AppPort            int    `json:"app_port"`
}

type clusterDatabaseStatus struct {
	PGVersion         string `json:"pg_version"`
	DBSizeBytes       int64  `json:"db_size_bytes"`
	SamplesTableBytes int64  `json:"samples_table_bytes"`
	PoolAcquired      int32  `json:"pool_acquired"`
	PoolIdle          int32  `json:"pool_idle"`
	PoolTotal         int32  `json:"pool_total"`
	PoolMax           int32  `json:"pool_max"`
	RawRetentionDays  int    `json:"raw_retention_days"`
	AggRetentionDays  int    `json:"agg_retention_days"`
}

type clusterProbesSummary struct {
	Total            int     `json:"total"`
	Online           int     `json:"online"`
	Offline          int     `json:"offline"`
	BacklogRows      int64   `json:"backlog_rows"`
	WorstClockSkewMs float64 `json:"worst_clock_skew_ms"`
}

type clusterTargetsSummary struct {
	Total         int `json:"total"`
	Enabled       int `json:"enabled"`
	OpenIncidents int `json:"open_incidents"`
}

func (s *Server) handleGetClusterStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := time.Now().UTC()

	haMode := ha.NormalizeMode(s.cfg.HAMode)
	haRole := s.currentHARole()
	lockKeyHex := "0x534D4B5248410001"
	if mp, ok := s.haRole.(haModeProvider); ok && mp != nil {
		haMode = mp.Mode()
		lockKeyHex = mp.AdvisoryLockKeyHex()
	}

	var dbStats db.ClusterDBStats
	dbStats.Replicas = make([]db.ClusterHAReplica, 0)
	dbStats.Slots = make([]db.ClusterHASlot, 0)
	if cs, ok := s.store.(ClusterDBStatsStore); ok && cs != nil {
		if loaded, err := cs.GetClusterDBStats(ctx, ha.AdvisoryLockKey); err == nil {
			dbStats = loaded
			if dbStats.Replicas == nil {
				dbStats.Replicas = make([]db.ClusterHAReplica, 0)
			}
			if dbStats.Slots == nil {
				dbStats.Slots = make([]db.ClusterHASlot, 0)
			}
		}
	}

	var probesSummary clusterProbesSummary
	if probes, err := s.store.ListProbes(ctx); err == nil {
		probesSummary.Total = len(probes)
		for _, p := range probes {
			if p.Status == "offline" {
				probesSummary.Offline++
			} else {
				probesSummary.Online++
			}
			probesSummary.BacklogRows += p.PendingBacklogCount
			if absSkew := math.Abs(p.ClockOffsetMs); absSkew > probesSummary.WorstClockSkewMs {
				probesSummary.WorstClockSkewMs = math.Round(absSkew*10) / 10
			}
		}
	}

	var targetsSummary clusterTargetsSummary
	if targets, err := s.store.ListTargets(ctx); err == nil {
		targetsSummary.Total = len(targets)
		for _, t := range targets {
			if t.Enabled {
				targetsSummary.Enabled++
			}
		}
	}
	if openCount, err := s.store.CountOpenIncidents(ctx); err == nil {
		targetsSummary.OpenIncidents = openCount
	}

	rawRetDays := 14
	aggRetDays := 730
	if st, err := s.store.GetSettings(ctx); err == nil {
		if st.RawRetentionDays > 0 {
			rawRetDays = st.RawRetentionDays
		}
		if st.AggRetentionDays > 0 {
			aggRetDays = st.AggRetentionDays
		}
	}

	ingressMode := strings.TrimSpace(s.cfg.ExternalAccessMode)
	if ingressMode == "" {
		ingressMode = "direct"
	}
	domain := ""
	tlsMode := ""
	if igStore, ok := s.store.(interface {
		GetIngressSettings(ctx context.Context) (db.IngressSettings, error)
	}); ok && igStore != nil {
		if ig, err := igStore.GetIngressSettings(ctx); err == nil {
			if ig.IngressMode != "" {
				ingressMode = ig.IngressMode
			}
			domain = ig.Domain
			tlsMode = ig.TLSMode
		}
	}

	var hubStats wshub.HubRuntimeStats
	if hp, ok := s.hub.(HubStatsProvider); ok && hp != nil {
		hubStats = hp.RuntimeStats()
	}

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	uptimeSec := int64(now.Sub(s.startedAt).Seconds())
	if uptimeSec < 0 {
		uptimeSec = 0
	}

	cacheBackend := "memory"
	if s.seriesCache != nil && s.seriesCache.Backend() != "" {
		cacheBackend = s.seriesCache.Backend()
	}

	dbPort := s.cfg.HADBPort
	if dbPort <= 0 {
		dbPort = 5432
	}
	appPort := s.cfg.AppPort
	if appPort <= 0 {
		appPort = 8080
	}

	resp := clusterStatusResponse{
		CollectedAt: now,
		HA: clusterHAStatus{
			Mode:             haMode,
			Role:             haRole,
			InRecovery:       dbStats.InRecovery,
			AdvisoryLockHeld: dbStats.AdvisoryLockHeld,
			AdvisoryLockKey:  lockKeyHex,
			DBBindAddr:       strings.TrimSpace(s.cfg.HADBBindAddr),
			DBPort:           dbPort,
			PeerCIDR:         strings.TrimSpace(s.cfg.HAPeerCIDR),
			MaxSlotWalKeepMB: dbStats.MaxSlotWalKeepMB,
			Replicas:         dbStats.Replicas,
			Slots:            dbStats.Slots,
		},
		Central: clusterCentralStatus{
			Version:            version.Version,
			UptimeSec:          uptimeSec,
			GoVersion:          runtime.Version(),
			Goroutines:         runtime.NumGoroutine(),
			MemAllocBytes:      mem.Alloc,
			CacheBackend:       cacheBackend,
			WSConnectedProbes:  hubStats.ConnectedProbes,
			WSConnectedClients: hubStats.ConnectedUIClients,
			IngressMode:        ingressMode,
			Domain:             domain,
			TLSMode:            tlsMode,
			AppPort:            appPort,
		},
		Database: clusterDatabaseStatus{
			PGVersion:         dbStats.PGVersion,
			DBSizeBytes:       dbStats.DBSizeBytes,
			SamplesTableBytes: dbStats.SamplesTableBytes,
			PoolAcquired:      dbStats.PoolAcquiredConns,
			PoolIdle:          dbStats.PoolIdleConns,
			PoolTotal:         dbStats.PoolTotalConns,
			PoolMax:           dbStats.PoolMaxConns,
			RawRetentionDays:  rawRetDays,
			AggRetentionDays:  aggRetDays,
		},
		Probes:  probesSummary,
		Targets: targetsSummary,
	}

	writeJSON(w, http.StatusOK, resp)
}
