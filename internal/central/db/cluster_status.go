package db

import (
	"context"
	"time"
)

type ClusterHAReplica struct {
	ApplicationName string `json:"application_name"`
	ClientAddr      string `json:"client_addr"`
	State           string `json:"state"`
	SyncState       string `json:"sync_state"`
	ReplayLagBytes  int64  `json:"replay_lag_bytes"`
	ReplayLagMs     int64  `json:"replay_lag_ms"`
	WriteLagMs      int64  `json:"write_lag_ms"`
}

type ClusterHASlot struct {
	SlotName         string `json:"slot_name"`
	Active           bool   `json:"active"`
	RestartLSN       string `json:"restart_lsn"`
	WalRetainedBytes int64  `json:"wal_retained_bytes"`
	SafeWalSizeBytes int64  `json:"safe_wal_size_bytes"`
}

type ClusterDBStats struct {
	PGVersion          string
	InRecovery         bool
	AdvisoryLockHeld   bool
	DBSizeBytes        int64
	SamplesTableBytes  int64
	MaxSlotWalKeepMB   int64
	PoolAcquiredConns  int32
	PoolIdleConns      int32
	PoolTotalConns     int32
	PoolMaxConns       int32
	Replicas           []ClusterHAReplica
	Slots              []ClusterHASlot
}

// GetClusterDBStats collects read-only PostgreSQL/TimescaleDB storage, connection pool,
// advisory lease, and streaming replication metrics for the admin /api/cluster/status endpoint.
func (s *Store) GetClusterDBStats(ctx context.Context, advisoryLockKey int64) (ClusterDBStats, error) {
	stats := ClusterDBStats{
		Replicas: make([]ClusterHAReplica, 0),
		Slots:    make([]ClusterHASlot, 0),
	}
	if s == nil || s.pool == nil {
		return stats, nil
	}

	ps := s.pool.Stat()
	stats.PoolAcquiredConns = ps.AcquiredConns()
	stats.PoolIdleConns = ps.IdleConns()
	stats.PoolTotalConns = ps.TotalConns()
	stats.PoolMaxConns = ps.MaxConns()

	qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var maxSlotWalBytes int64
	err := s.pool.QueryRow(qCtx, `
		SELECT
			pg_is_in_recovery(),
			current_setting('server_version'),
			pg_database_size(current_database())::bigint,
			COALESCE(
				CASE
					WHEN current_setting('max_slot_wal_keep_size', true) IS NULL
					  OR current_setting('max_slot_wal_keep_size', true) = '-1'
					THEN 0
					ELSE pg_size_bytes(current_setting('max_slot_wal_keep_size', true))
				END,
				0
			)::bigint,
			EXISTS (
				SELECT 1
				FROM pg_locks
				WHERE locktype = 'advisory'
				  AND objsubid = 1
				  AND granted
				  AND classid = (($1::bigint >> 32) & 4294967295)::oid
				  AND objid = ($1::bigint & 4294967295)::oid
			)
	`, advisoryLockKey).Scan(
		&stats.InRecovery,
		&stats.PGVersion,
		&stats.DBSizeBytes,
		&maxSlotWalBytes,
		&stats.AdvisoryLockHeld,
	)
	if err != nil {
		return stats, err
	}
	if maxSlotWalBytes > 0 {
		stats.MaxSlotWalKeepMB = maxSlotWalBytes / (1024 * 1024)
	}

	// Hypertable size includes all TimescaleDB chunks; fall back gracefully to relation size if needed.
	var samplesBytes int64
	if err := s.pool.QueryRow(qCtx, `SELECT COALESCE(hypertable_size('ping_samples'), 0)::bigint`).Scan(&samplesBytes); err == nil {
		stats.SamplesTableBytes = samplesBytes
	} else if err := s.pool.QueryRow(qCtx, `SELECT COALESCE(pg_total_relation_size('ping_samples'), 0)::bigint`).Scan(&samplesBytes); err == nil {
		stats.SamplesTableBytes = samplesBytes
	}

	// Active replication peers (primary only; empty on standalone or standby)
	if !stats.InRecovery {
		if rows, err := s.pool.Query(qCtx, `
			SELECT
				COALESCE(application_name, ''),
				COALESCE(host(client_addr), ''),
				COALESCE(state, ''),
				COALESCE(sync_state, ''),
				COALESCE(pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn), 0)::bigint,
				COALESCE((EXTRACT(EPOCH FROM replay_lag) * 1000)::bigint, 0),
				COALESCE((EXTRACT(EPOCH FROM write_lag) * 1000)::bigint, 0)
			FROM pg_stat_replication
			ORDER BY client_addr ASC NULLS LAST, application_name ASC
		`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var r ClusterHAReplica
				if scanErr := rows.Scan(
					&r.ApplicationName,
					&r.ClientAddr,
					&r.State,
					&r.SyncState,
					&r.ReplayLagBytes,
					&r.ReplayLagMs,
					&r.WriteLagMs,
				); scanErr == nil {
					if r.ReplayLagBytes < 0 {
						r.ReplayLagBytes = 0
					}
					if r.ReplayLagMs < 0 {
						r.ReplayLagMs = 0
					}
					if r.WriteLagMs < 0 {
						r.WriteLagMs = 0
					}
					stats.Replicas = append(stats.Replicas, r)
				}
			}
		}

		// Physical replication slots + WAL retention consumption
		if rows, err := s.pool.Query(qCtx, `
			SELECT
				slot_name,
				active,
				COALESCE(restart_lsn::text, ''),
				COALESCE(
					CASE
						WHEN restart_lsn IS NOT NULL THEN pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)
						ELSE 0
					END,
					0
				)::bigint,
				COALESCE(safe_wal_size, -1)::bigint
			FROM pg_replication_slots
			WHERE slot_type = 'physical'
			ORDER BY slot_name ASC
		`); err == nil {
			defer rows.Close()
			for rows.Next() {
				var sl ClusterHASlot
				if scanErr := rows.Scan(
					&sl.SlotName,
					&sl.Active,
					&sl.RestartLSN,
					&sl.WalRetainedBytes,
					&sl.SafeWalSizeBytes,
				); scanErr == nil {
					if sl.WalRetainedBytes < 0 {
						sl.WalRetainedBytes = 0
					}
					stats.Slots = append(stats.Slots, sl)
				}
			}
		}
	}

	return stats, nil
}
