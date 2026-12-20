package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"smoker/internal/central/auth"
	"smoker/internal/central/config"
	"smoker/internal/protocol"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse db url: %w", err)
	}
	cfg.MaxConns = 20
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnLifetimeJitter = 5 * time.Minute
	cfg.HealthCheckPeriod = time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping db: %w", err)
	}
	return pool, nil
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func newUUIDv7() uuid.UUID {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.New()
	}
	return id
}

func mapPGError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrConflict
		case "23503", "23514", "22P02":
			return ErrInvalidInput
		}
	}
	return err
}

func (s *Store) EnsureBootstrap(ctx context.Context, cfg config.CentralConfig) error {
	var hasAdmin bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM admin_config WHERE id = 1)`).Scan(&hasAdmin); err != nil {
		return fmt.Errorf("check admin_config: %w", err)
	}
	if !hasAdmin {
		hash, err := auth.HashPassword(cfg.AdminPassword)
		if err != nil {
			return fmt.Errorf("hash bootstrap admin password: %w", err)
		}
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO admin_config (id, username, password_hash, updated_at)
			VALUES (1, $1, $2, NOW())
			ON CONFLICT (id) DO NOTHING
		`, cfg.AdminUsername, hash); err != nil {
			return fmt.Errorf("seed admin_config: %w", err)
		}
	}

	if _, err := s.pool.Exec(ctx, `
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS brand_name TEXT NOT NULL DEFAULT '';
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS alerting_enabled BOOLEAN NOT NULL DEFAULT TRUE;
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS public_base_url TEXT NOT NULL DEFAULT '';
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS alert_timezone TEXT NOT NULL DEFAULT '';
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS alert_link_mode TEXT NOT NULL DEFAULT 'share';
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS share_link_ttl_hours INTEGER NOT NULL DEFAULT 168;
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS default_confirm_critical_sec INTEGER NOT NULL DEFAULT 25;
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS default_confirm_warn_sec INTEGER NOT NULL DEFAULT 60;
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS default_recover_sec INTEGER NOT NULL DEFAULT 45;
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS noc_tv_allow_unauth BOOLEAN;
		ALTER TABLE system_settings ADD COLUMN IF NOT EXISTS noc_tv_kiosk_token_enc BYTEA;
		ALTER TABLE target_groups ADD COLUMN IF NOT EXISTS default_channel_ids JSONB NOT NULL DEFAULT '[]'::jsonb;
		INSERT INTO system_settings (id, raw_retention_days, agg_retention_days, default_quorum_min, brand_name, alerting_enabled, updated_at)
		VALUES (1, 14, 730, 2, '', TRUE, NOW())
		ON CONFLICT (id) DO NOTHING;
		ALTER TABLE mtr_snapshots DROP CONSTRAINT IF EXISTS mtr_snapshots_trigger_reason_check;
		ALTER TABLE mtr_snapshots ADD CONSTRAINT mtr_snapshots_trigger_reason_check CHECK (trigger_reason IN ('auto_loss', 'auto_latency', 'manual'));
		ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS severity_filter TEXT NOT NULL DEFAULT 'all';
		ALTER TABLE incidents ADD COLUMN IF NOT EXISTS notified_severity TEXT NOT NULL DEFAULT '';
		ALTER TABLE incidents ADD COLUMN IF NOT EXISTS telegram_message_ids JSONB NOT NULL DEFAULT '{}'::jsonb;
		ALTER TABLE incidents ADD COLUMN IF NOT EXISTS acknowledged_at TIMESTAMPTZ;
		ALTER TABLE incidents ADD COLUMN IF NOT EXISTS acknowledged_by TEXT NOT NULL DEFAULT '';
		ALTER TABLE targets ADD COLUMN IF NOT EXISTS muted_until TIMESTAMPTZ;
		ALTER TABLE targets ADD COLUMN IF NOT EXISTS alerts_enabled BOOLEAN NOT NULL DEFAULT TRUE;
		CREATE TABLE IF NOT EXISTS tv_presets (
			id         UUID PRIMARY KEY,
			slug       TEXT NOT NULL UNIQUE,
			name       TEXT NOT NULL,
			config     JSONB NOT NULL DEFAULT '{}'::jsonb,
			is_default BOOLEAN NOT NULL DEFAULT FALSE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_tv_presets_single_default
			ON tv_presets (is_default)
			WHERE is_default = TRUE;
		CREATE TABLE IF NOT EXISTS ingress_settings (
			id                        SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
			ingress_mode              TEXT        NOT NULL DEFAULT 'direct'
			                          CHECK (ingress_mode IN ('direct', 'embedded_tls', 'external_proxy', 'tunnel')),
			domain                    TEXT        NOT NULL DEFAULT '',
			alias_domains             JSONB       NOT NULL DEFAULT '[]'::jsonb,
			tls_mode                  TEXT        NOT NULL DEFAULT 'off'
			                          CHECK (tls_mode IN ('off', 'acme_http', 'acme_dns_cloudflare', 'custom_pem', 'internal_ca')),
			acme_email                TEXT        NOT NULL DEFAULT '',
			acme_staging              BOOLEAN     NOT NULL DEFAULT FALSE,
			cloudflare_api_token_enc  BYTEA,
			custom_cert_pem           TEXT        NOT NULL DEFAULT '',
			custom_key_pem_enc        BYTEA,
			force_https               BOOLEAN     NOT NULL DEFAULT TRUE,
			hsts_enabled              BOOLEAN     NOT NULL DEFAULT FALSE,
			block_direct_ip           BOOLEAN     NOT NULL DEFAULT TRUE,
			trusted_proxy_cidrs       JSONB       NOT NULL DEFAULT '["127.0.0.1/32","::1/128","10.0.0.0/8","172.16.0.0/12","192.168.0.0/16","fc00::/7"]'::jsonb,
			sync_public_base_url      BOOLEAN     NOT NULL DEFAULT TRUE,
			last_apply_status         TEXT        NOT NULL DEFAULT 'idle'
			                          CHECK (last_apply_status IN ('idle', 'applied', 'failed')),
			last_apply_error          TEXT        NOT NULL DEFAULT '',
			last_applied_at           TIMESTAMPTZ,
			updated_at                TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		INSERT INTO ingress_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
		ALTER TABLE admin_config ADD COLUMN IF NOT EXISTS session_version INTEGER NOT NULL DEFAULT 1;
		CREATE TABLE IF NOT EXISTS security_acl_settings (
			id                    SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
			ip_acl_enabled        BOOLEAN     NOT NULL DEFAULT FALSE,
			web_allow_cidrs       JSONB       NOT NULL DEFAULT '[]'::jsonb,
			tv_acl_mode           TEXT        NOT NULL DEFAULT 'follow_web'
			                      CHECK (tv_acl_mode IN ('follow_web', 'custom', 'open')),
			tv_allow_cidrs        JSONB       NOT NULL DEFAULT '[]'::jsonb,
			probe_acl_mode        TEXT        NOT NULL DEFAULT 'any'
			                      CHECK (probe_acl_mode IN ('any', 'custom')),
			probe_allow_cidrs     JSONB       NOT NULL DEFAULT '[]'::jsonb,
			allow_public_share    BOOLEAN     NOT NULL DEFAULT TRUE,
			sub_user_enabled      BOOLEAN     NOT NULL DEFAULT FALSE,
			sub_username          TEXT        NOT NULL DEFAULT '',
			sub_password_hash     TEXT        NOT NULL DEFAULT '',
			sub_role              TEXT        NOT NULL DEFAULT 'readonly'
			                      CHECK (sub_role IN ('readonly', 'operator')),
			sub_session_version   INTEGER     NOT NULL DEFAULT 1,
			updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
		);
		INSERT INTO security_acl_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
	`); err != nil {
		return fmt.Errorf("seed system_settings: %w", err)
	}

	// Seed initial ingress settings from ENV on fresh bootstrap only (never overwrite UI-managed config).
	accessMode := config.NormalizeAccessMode(cfg.ExternalAccessMode)
	if cfg.Domain != "" || accessMode != "direct" {
		initTLS := "off"
		if accessMode == "embedded_tls" && cfg.Domain != "" {
			initTLS = "acme_http"
		}
		if _, err := s.pool.Exec(ctx, `
			UPDATE ingress_settings
			SET ingress_mode = $1,
			    domain = $2,
			    tls_mode = $3,
			    acme_email = $4,
			    updated_at = NOW()
			WHERE id = 1
			  AND ingress_mode = 'direct'
			  AND domain = ''
			  AND last_apply_status = 'idle'
		`, accessMode, cfg.Domain, initTLS, cfg.ACMEEmail); err != nil {
			return fmt.Errorf("seed ingress_settings from env: %w", err)
		}
	}

	if cfg.LocalProbeAutoEnroll {
		tokenHash := auth.HashProbeToken(cfg.LocalProbeToken)
		var exists bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM probes WHERE is_local = TRUE)`).Scan(&exists); err != nil {
			return fmt.Errorf("check local probe: %w", err)
		}
		if !exists {
			id := newUUIDv7()
			if _, err := s.pool.Exec(ctx, `
				INSERT INTO probes (id, name, location_label, isp_asn, token_hash, is_local, status)
				VALUES ($1, $2, $3, 'LOCAL', $4, TRUE, 'offline')
				ON CONFLICT (token_hash) DO NOTHING
			`, id, cfg.LocalProbeName, cfg.LocalProbeLocation, tokenHash); err != nil {
				return fmt.Errorf("seed local probe: %w", err)
			}
		} else {
			if _, err := s.pool.Exec(ctx, `
				UPDATE probes SET token_hash = $1
				WHERE is_local = TRUE
			`, tokenHash); err != nil {
				return fmt.Errorf("sync local probe token: %w", err)
			}
		}
	}

	if cfg.SeedPublicMonitors {
		if _, err := s.SeedPublicMonitors(ctx, true); err != nil {
			return fmt.Errorf("seed public monitors: %w", err)
		}
		var hasIPv6Group bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM target_groups WHERE LOWER(name) = 'public ipv6')`).Scan(&hasIPv6Group); err == nil && !hasIPv6Group {
			if _, err := s.SeedPublicMonitors(ctx, false); err != nil {
				return fmt.Errorf("seed public ipv6 monitors: %w", err)
			}
		}
	}

	return nil
}

func (s *Store) GetAdminConfig(ctx context.Context) (AdminUser, error) {
	var u AdminUser
	err := s.pool.QueryRow(ctx, `
		SELECT username, password_hash, COALESCE(session_version, 1), updated_at FROM admin_config WHERE id = 1
	`).Scan(&u.Username, &u.PasswordHash, &u.SessionVersion, &u.UpdatedAt)
	if err != nil {
		return u, mapPGError(err)
	}
	if u.SessionVersion < 1 {
		u.SessionVersion = 1
	}
	return u, nil
}

func (s *Store) GetAdminByUsername(ctx context.Context, username string) (AdminUser, error) {
	var u AdminUser
	err := s.pool.QueryRow(ctx, `
		SELECT username, password_hash, COALESCE(session_version, 1), updated_at FROM admin_config WHERE id = 1 AND username = $1
	`, username).Scan(&u.Username, &u.PasswordHash, &u.SessionVersion, &u.UpdatedAt)
	if err != nil {
		return u, mapPGError(err)
	}
	if u.SessionVersion < 1 {
		u.SessionVersion = 1
	}
	return u, nil
}

func (s *Store) UpdateAdminPassword(ctx context.Context, username, newHash string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE admin_config
		SET password_hash = $1,
		    session_version = COALESCE(session_version, 1) + 1,
		    updated_at = NOW()
		WHERE id = 1 AND username = $2
	`, newHash, username)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Probes ---

func (s *Store) ListProbes(ctx context.Context) ([]Probe, error) {
	rows, err := s.pool.Query(ctx, `
		WITH global_targets AS (
			SELECT COUNT(*)::int AS cnt
			FROM targets
			WHERE enabled = TRUE AND assign_all_probes = TRUE
		),
		assigned_counts AS (
			SELECT
				pta.probe_id,
				COUNT(*)::int AS assigned_cnt,
				COUNT(*) FILTER (WHERE t.enabled = TRUE)::int AS enabled_assigned_cnt
			FROM probe_target_assignments pta
			JOIN targets t ON t.id = pta.target_id
			WHERE t.assign_all_probes = FALSE
			GROUP BY pta.probe_id
		)
		SELECT p.id, p.name, p.location_label, p.isp_asn, p.is_local, p.status,
		       p.pending_backlog_count, p.clock_offset_ms, p.last_seen_at, p.agent_version,
		       COALESCE(p.ip_address, ''), COALESCE(p.peer_ip, ''),
		       COALESCE(ac.assigned_cnt, 0) AS assigned_target_count,
		       (COALESCE(ac.enabled_assigned_cnt, 0) + gt.cnt) AS monitored_target_count,
		       p.created_at
		FROM probes p
		CROSS JOIN global_targets gt
		LEFT JOIN assigned_counts ac ON ac.probe_id = p.id
		ORDER BY p.is_local DESC, p.created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Probe, 0)
	for rows.Next() {
		var p Probe
		if err := rows.Scan(
			&p.ID, &p.Name, &p.LocationLabel, &p.ISPAsn, &p.IsLocal, &p.Status,
			&p.PendingBacklogCount, &p.ClockOffsetMs, &p.LastSeenAt, &p.AgentVersion,
			&p.IPAddress, &p.PeerIP,
			&p.AssignedTargetCount, &p.MonitoredTargetCount, &p.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func scanProbe(row pgx.Row) (Probe, error) {
	var p Probe
	err := row.Scan(
		&p.ID, &p.Name, &p.LocationLabel, &p.ISPAsn, &p.IsLocal, &p.Status,
		&p.PendingBacklogCount, &p.ClockOffsetMs, &p.LastSeenAt, &p.AgentVersion,
		&p.IPAddress, &p.PeerIP, &p.CreatedAt,
	)
	return p, err
}

func (s *Store) GetProbeByTokenHash(ctx context.Context, tokenHash string) (Probe, error) {
	p, err := scanProbe(s.pool.QueryRow(ctx, `
		SELECT id, name, location_label, isp_asn, is_local, status,
		       pending_backlog_count, clock_offset_ms, last_seen_at, agent_version,
		       COALESCE(ip_address, ''), COALESCE(peer_ip, ''), created_at
		FROM probes WHERE token_hash = $1
	`, tokenHash))
	if err != nil {
		return p, mapPGError(err)
	}
	return p, nil
}

func (s *Store) CreateProbe(ctx context.Context, name, locationLabel, ispASN, tokenHash string) (Probe, error) {
	id := newUUIDv7()
	p, err := scanProbe(s.pool.QueryRow(ctx, `
		INSERT INTO probes (id, name, location_label, isp_asn, token_hash, is_local, status)
		VALUES ($1, $2, $3, $4, $5, FALSE, 'offline')
		RETURNING id, name, location_label, isp_asn, is_local, status,
		          pending_backlog_count, clock_offset_ms, last_seen_at, agent_version,
		          COALESCE(ip_address, ''), COALESCE(peer_ip, ''), created_at
	`, id, name, locationLabel, ispASN, tokenHash))
	if err != nil {
		return p, mapPGError(err)
	}
	return p, nil
}

func (s *Store) UpdateProbe(ctx context.Context, id uuid.UUID, name, locationLabel, ispASN string) (Probe, error) {
	p, err := scanProbe(s.pool.QueryRow(ctx, `
		UPDATE probes
		SET name = $2, location_label = $3, isp_asn = $4
		WHERE id = $1
		RETURNING id, name, location_label, isp_asn, is_local, status,
		          pending_backlog_count, clock_offset_ms, last_seen_at, agent_version,
		          COALESCE(ip_address, ''), COALESCE(peer_ip, ''), created_at
	`, id, name, locationLabel, ispASN))
	if err != nil {
		return p, mapPGError(err)
	}
	return p, nil
}

func (s *Store) RotateProbeToken(ctx context.Context, id uuid.UUID, tokenHash string) (Probe, error) {
	p, err := scanProbe(s.pool.QueryRow(ctx, `
		UPDATE probes SET token_hash = $2
		WHERE id = $1
		RETURNING id, name, location_label, isp_asn, is_local, status,
		          pending_backlog_count, clock_offset_ms, last_seen_at, agent_version,
		          COALESCE(ip_address, ''), COALESCE(peer_ip, ''), created_at
	`, id, tokenHash))
	if err != nil {
		return p, mapPGError(err)
	}
	return p, nil
}

func (s *Store) DeleteProbe(ctx context.Context, id uuid.UUID) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT t.name
		FROM targets t
		WHERE t.assign_all_probes = FALSE
		  AND EXISTS (
			SELECT 1 FROM probe_target_assignments pta
			WHERE pta.target_id = t.id AND pta.probe_id = $1
		  )
		ORDER BY t.name ASC
	`, id)
	if err != nil {
		return mapPGError(err)
	}
	var blockingNames []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		blockingNames = append(blockingNames, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if len(blockingNames) > 0 {
		return &ProbeInUseError{TargetNames: blockingNames}
	}

	tag, err := tx.Exec(ctx, `DELETE FROM probes WHERE id = $1 AND is_local = FALSE`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

func (s *Store) UpdateProbePresence(ctx context.Context, id uuid.UUID, status string, backlog int64, offsetMs float64, version string, seenAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE probes
		SET status = $2,
		    pending_backlog_count = $3,
		    clock_offset_ms = $4,
		    agent_version = CASE WHEN $5 <> '' THEN $5 ELSE agent_version END,
		    last_seen_at = $6
		WHERE id = $1
	`, id, status, backlog, offsetMs, version, seenAt)
	return err
}

func (s *Store) SetProbePeerIP(ctx context.Context, id uuid.UUID, peerIP string) error {
	_, err := s.pool.Exec(ctx, `UPDATE probes SET peer_ip = $2 WHERE id = $1`, id, peerIP)
	return err
}

func (s *Store) SetProbeIPAddress(ctx context.Context, id uuid.UUID, ipAddress string) error {
	if strings.TrimSpace(ipAddress) == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE probes SET ip_address = $2 WHERE id = $1`, id, ipAddress)
	return err
}

func (s *Store) MarkStaleProbesOffline(ctx context.Context, cutoff time.Time) ([]uuid.UUID, error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE probes
		SET status = 'offline'
		WHERE status <> 'offline' AND (last_seen_at IS NULL OR last_seen_at < $1)
		RETURNING id
	`, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// --- Target Groups ---

func (s *Store) ListGroups(ctx context.Context) ([]TargetGroup, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, parent_id, description, sort_order, COALESCE(default_channel_ids, '[]'::jsonb), created_at
		FROM target_groups
		ORDER BY sort_order ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TargetGroup, 0)
	for rows.Next() {
		var g TargetGroup
		var rawChannels []byte
		if err := rows.Scan(&g.ID, &g.Name, &g.ParentID, &g.Description, &g.SortOrder, &rawChannels, &g.CreatedAt); err != nil {
			return nil, err
		}
		g.DefaultChannelIDs = decodeChannelIDs(rawChannels)
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) CreateGroup(ctx context.Context, name string, parentID *uuid.UUID, desc string, sortOrder int, defaultChannelIDs []uuid.UUID) (TargetGroup, error) {
	id := newUUIDv7()
	chJSON, _ := json.Marshal(normalizeUUIDSlice(defaultChannelIDs))
	var g TargetGroup
	var rawChannels []byte
	err := s.pool.QueryRow(ctx, `
		INSERT INTO target_groups (id, name, parent_id, description, sort_order, default_channel_ids)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, name, parent_id, description, sort_order, COALESCE(default_channel_ids, '[]'::jsonb), created_at
	`, id, name, parentID, desc, sortOrder, chJSON).Scan(&g.ID, &g.Name, &g.ParentID, &g.Description, &g.SortOrder, &rawChannels, &g.CreatedAt)
	g.DefaultChannelIDs = decodeChannelIDs(rawChannels)
	return g, mapPGError(err)
}

func (s *Store) UpdateGroup(ctx context.Context, id uuid.UUID, name string, parentID *uuid.UUID, desc string, sortOrder int, defaultChannelIDs []uuid.UUID) (TargetGroup, error) {
	chJSON, _ := json.Marshal(normalizeUUIDSlice(defaultChannelIDs))
	var g TargetGroup
	var rawChannels []byte
	err := s.pool.QueryRow(ctx, `
		UPDATE target_groups
		SET name = $2, parent_id = $3, description = $4, sort_order = $5, default_channel_ids = $6
		WHERE id = $1
		RETURNING id, name, parent_id, description, sort_order, COALESCE(default_channel_ids, '[]'::jsonb), created_at
	`, id, name, parentID, desc, sortOrder, chJSON).Scan(&g.ID, &g.Name, &g.ParentID, &g.Description, &g.SortOrder, &rawChannels, &g.CreatedAt)
	g.DefaultChannelIDs = decodeChannelIDs(rawChannels)
	return g, mapPGError(err)
}

func (s *Store) DeleteGroup(ctx context.Context, id uuid.UUID) error {
	return s.DeleteGroupWithReassign(ctx, id, nil)
}

func (s *Store) DeleteGroupWithReassign(ctx context.Context, id uuid.UUID, reassignTo *uuid.UUID) error {
	if reassignTo != nil && *reassignTo == id {
		return ErrInvalidInput
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	var existsID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM target_groups WHERE id = $1 FOR UPDATE`, id).Scan(&existsID); err != nil {
		return mapPGError(err)
	}
	if reassignTo != nil {
		var dstID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM target_groups WHERE id = $1`, *reassignTo).Scan(&dstID); err != nil {
			return mapPGError(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE targets SET group_id = $2, updated_at = NOW() WHERE group_id = $1`, id, *reassignTo); err != nil {
			return mapPGError(err)
		}
	}
	tag, err := tx.Exec(ctx, `DELETE FROM target_groups WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return tx.Commit(ctx)
}

func (s *Store) SetGroupTargets(ctx context.Context, groupID uuid.UUID, targetIDs []uuid.UUID) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	var existsID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM target_groups WHERE id = $1`, groupID).Scan(&existsID); err != nil {
		return 0, mapPGError(err)
	}

	clean := normalizeUUIDSlice(targetIDs)
	if len(clean) == 0 {
		if _, err := tx.Exec(ctx, `UPDATE targets SET group_id = NULL, updated_at = NOW() WHERE group_id = $1`, groupID); err != nil {
			return 0, mapPGError(err)
		}
		if err := tx.Commit(ctx); err != nil {
			return 0, err
		}
		return 0, nil
	}

	if _, err := tx.Exec(ctx, `UPDATE targets SET group_id = NULL, updated_at = NOW() WHERE group_id = $1 AND NOT (id = ANY($2))`, groupID, clean); err != nil {
		return 0, mapPGError(err)
	}
	tag, err := tx.Exec(ctx, `UPDATE targets SET group_id = $1, updated_at = NOW() WHERE id = ANY($2)`, groupID, clean)
	if err != nil {
		return 0, mapPGError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *Store) SetGroupMute(ctx context.Context, groupID uuid.UUID, mutedUntil *time.Time) (int64, error) {
	var existsID uuid.UUID
	if err := s.pool.QueryRow(ctx, `SELECT id FROM target_groups WHERE id = $1`, groupID).Scan(&existsID); err != nil {
		return 0, mapPGError(err)
	}
	tag, err := s.pool.Exec(ctx, `UPDATE targets SET muted_until = $2, updated_at = NOW() WHERE group_id = $1`, groupID, mutedUntil)
	if err != nil {
		return 0, mapPGError(err)
	}
	return tag.RowsAffected(), nil
}

func (s *Store) SetGroupAlertingEnabled(ctx context.Context, groupID uuid.UUID, enabled bool) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)

	var existsID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM target_groups WHERE id = $1`, groupID).Scan(&existsID); err != nil {
		return 0, mapPGError(err)
	}
	tag, err := tx.Exec(ctx, `UPDATE targets SET alerts_enabled = $2, updated_at = NOW() WHERE group_id = $1`, groupID, enabled)
	if err != nil {
		return 0, mapPGError(err)
	}
	if !enabled {
		if _, err := tx.Exec(ctx, `
			UPDATE incidents
			SET status = 'resolved', resolved_at = COALESCE(resolved_at, NOW())
			WHERE target_id IN (SELECT id FROM targets WHERE group_id = $1)
			  AND status = 'open'
		`, groupID); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// --- Targets ---

type TargetInput struct {
	GroupID               *uuid.UUID
	Name                  string
	Host                  string
	ProbeType             string
	PortOrPath            string
	IntervalSec           int
	TimeoutMs             int
	Enabled               bool
	AlertsEnabled         bool
	AutoMTROnLoss         bool
	MTRLossThreshold      int
	AssignAllProbes       bool
	ProbeIDs              []uuid.UUID
	PinnedOnTV            bool
	LatencyWarnMs         int
	ProbeLatencyOverrides map[string]int
}

func (s *Store) ListTargets(ctx context.Context) ([]Target, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.id, t.group_id, t.name, t.host, t.probe_type, t.port_or_path,
		       t.interval_sec, t.timeout_ms, t.enabled, t.alerts_enabled, t.auto_mtr_on_loss,
		       t.mtr_loss_threshold, t.assign_all_probes, t.pinned_on_tv,
		       t.latency_warn_ms, t.probe_latency_overrides, t.muted_until, t.created_at, t.updated_at,
		       COALESCE(ARRAY(SELECT pta.probe_id FROM probe_target_assignments pta WHERE pta.target_id = t.id), '{}')
		FROM targets t
		ORDER BY t.name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Target, 0)
	for rows.Next() {
		var t Target
		var overridesRaw []byte
		if err := rows.Scan(
			&t.ID, &t.GroupID, &t.Name, &t.Host, &t.ProbeType, &t.PortOrPath,
			&t.IntervalSec, &t.TimeoutMs, &t.Enabled, &t.AlertsEnabled, &t.AutoMTROnLoss,
			&t.MTRLossThreshold, &t.AssignAllProbes, &t.PinnedOnTV,
			&t.LatencyWarnMs, &overridesRaw, &t.MutedUntil, &t.CreatedAt, &t.UpdatedAt, &t.ProbeIDs,
		); err != nil {
			return nil, err
		}
		if t.ProbeIDs == nil {
			t.ProbeIDs = []uuid.UUID{}
		}
		t.ProbeLatencyOverrides = make(map[string]int)
		if len(overridesRaw) > 0 {
			_ = json.Unmarshal(overridesRaw, &t.ProbeLatencyOverrides)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) GetTarget(ctx context.Context, id uuid.UUID) (Target, error) {
	var t Target
	var overridesRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT t.id, t.group_id, t.name, t.host, t.probe_type, t.port_or_path,
		       t.interval_sec, t.timeout_ms, t.enabled, t.alerts_enabled, t.auto_mtr_on_loss,
		       t.mtr_loss_threshold, t.assign_all_probes, t.pinned_on_tv,
		       t.latency_warn_ms, t.probe_latency_overrides, t.muted_until, t.created_at, t.updated_at,
		       COALESCE(ARRAY(SELECT pta.probe_id FROM probe_target_assignments pta WHERE pta.target_id = t.id), '{}')
		FROM targets t
		WHERE t.id = $1
	`, id).Scan(
		&t.ID, &t.GroupID, &t.Name, &t.Host, &t.ProbeType, &t.PortOrPath,
		&t.IntervalSec, &t.TimeoutMs, &t.Enabled, &t.AlertsEnabled, &t.AutoMTROnLoss,
		&t.MTRLossThreshold, &t.AssignAllProbes, &t.PinnedOnTV,
		&t.LatencyWarnMs, &overridesRaw, &t.MutedUntil, &t.CreatedAt, &t.UpdatedAt, &t.ProbeIDs,
	)
	if err != nil {
		return t, mapPGError(err)
	}
	if t.ProbeIDs == nil {
		t.ProbeIDs = []uuid.UUID{}
	}
	t.ProbeLatencyOverrides = make(map[string]int)
	if len(overridesRaw) > 0 {
		_ = json.Unmarshal(overridesRaw, &t.ProbeLatencyOverrides)
	}
	return t, nil
}

func (s *Store) CreateTarget(ctx context.Context, in TargetInput) (Target, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Target{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	overridesMap := in.ProbeLatencyOverrides
	if overridesMap == nil {
		overridesMap = map[string]int{}
	}
	overridesJSON, err := json.Marshal(overridesMap)
	if err != nil {
		return Target{}, err
	}

	id := newUUIDv7()
	var t Target
	var overridesRaw []byte
	err = tx.QueryRow(ctx, `
		INSERT INTO targets (id, group_id, name, host, probe_type, port_or_path,
		                     interval_sec, timeout_ms, enabled, alerts_enabled, auto_mtr_on_loss,
		                     mtr_loss_threshold, assign_all_probes, pinned_on_tv,
		                     latency_warn_ms, probe_latency_overrides)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		RETURNING id, group_id, name, host, probe_type, port_or_path,
		          interval_sec, timeout_ms, enabled, alerts_enabled, auto_mtr_on_loss,
		          mtr_loss_threshold, assign_all_probes, pinned_on_tv,
		          latency_warn_ms, probe_latency_overrides, muted_until, created_at, updated_at
	`, id, in.GroupID, in.Name, in.Host, in.ProbeType, in.PortOrPath,
		in.IntervalSec, in.TimeoutMs, in.Enabled, in.AlertsEnabled, in.AutoMTROnLoss,
		in.MTRLossThreshold, in.AssignAllProbes, in.PinnedOnTV,
		in.LatencyWarnMs, overridesJSON).Scan(
		&t.ID, &t.GroupID, &t.Name, &t.Host, &t.ProbeType, &t.PortOrPath,
		&t.IntervalSec, &t.TimeoutMs, &t.Enabled, &t.AlertsEnabled, &t.AutoMTROnLoss,
		&t.MTRLossThreshold, &t.AssignAllProbes, &t.PinnedOnTV,
		&t.LatencyWarnMs, &overridesRaw, &t.MutedUntil, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return Target{}, mapPGError(err)
	}
	t.ProbeLatencyOverrides = overridesMap

	if !in.AssignAllProbes && len(in.ProbeIDs) > 0 {
		for _, pid := range in.ProbeIDs {
			if _, err := tx.Exec(ctx, `
				INSERT INTO probe_target_assignments (probe_id, target_id)
				VALUES ($1, $2) ON CONFLICT DO NOTHING
			`, pid, t.ID); err != nil {
				return Target{}, mapPGError(err)
			}
		}
		t.ProbeIDs = in.ProbeIDs
	} else {
		t.ProbeIDs = []uuid.UUID{}
	}

	if err := tx.Commit(ctx); err != nil {
		return Target{}, err
	}
	return t, nil
}

func (s *Store) UpdateTarget(ctx context.Context, id uuid.UUID, in TargetInput) (Target, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Target{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	overridesMap := in.ProbeLatencyOverrides
	if overridesMap == nil {
		overridesMap = map[string]int{}
	}
	overridesJSON, err := json.Marshal(overridesMap)
	if err != nil {
		return Target{}, err
	}

	var t Target
	var overridesRaw []byte
	err = tx.QueryRow(ctx, `
		UPDATE targets
		SET group_id = $2, name = $3, host = $4, probe_type = $5, port_or_path = $6,
		    interval_sec = $7, timeout_ms = $8, enabled = $9, alerts_enabled = $10, auto_mtr_on_loss = $11,
		    mtr_loss_threshold = $12, assign_all_probes = $13, pinned_on_tv = $14,
		    latency_warn_ms = $15, probe_latency_overrides = $16, updated_at = NOW()
		WHERE id = $1
		RETURNING id, group_id, name, host, probe_type, port_or_path,
		          interval_sec, timeout_ms, enabled, alerts_enabled, auto_mtr_on_loss,
		          mtr_loss_threshold, assign_all_probes, pinned_on_tv,
		          latency_warn_ms, probe_latency_overrides, muted_until, created_at, updated_at
	`, id, in.GroupID, in.Name, in.Host, in.ProbeType, in.PortOrPath,
		in.IntervalSec, in.TimeoutMs, in.Enabled, in.AlertsEnabled, in.AutoMTROnLoss,
		in.MTRLossThreshold, in.AssignAllProbes, in.PinnedOnTV,
		in.LatencyWarnMs, overridesJSON).Scan(
		&t.ID, &t.GroupID, &t.Name, &t.Host, &t.ProbeType, &t.PortOrPath,
		&t.IntervalSec, &t.TimeoutMs, &t.Enabled, &t.AlertsEnabled, &t.AutoMTROnLoss,
		&t.MTRLossThreshold, &t.AssignAllProbes, &t.PinnedOnTV,
		&t.LatencyWarnMs, &overridesRaw, &t.MutedUntil, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return Target{}, mapPGError(err)
	}
	t.ProbeLatencyOverrides = overridesMap

	if _, err := tx.Exec(ctx, `DELETE FROM probe_target_assignments WHERE target_id = $1`, id); err != nil {
		return Target{}, err
	}
	if !in.AssignAllProbes && len(in.ProbeIDs) > 0 {
		for _, pid := range in.ProbeIDs {
			if _, err := tx.Exec(ctx, `
				INSERT INTO probe_target_assignments (probe_id, target_id)
				VALUES ($1, $2) ON CONFLICT DO NOTHING
			`, pid, id); err != nil {
				return Target{}, mapPGError(err)
			}
		}
		t.ProbeIDs = in.ProbeIDs
	} else {
		t.ProbeIDs = []uuid.UUID{}
	}

	if !in.AlertsEnabled {
		if _, err := tx.Exec(ctx, `
			UPDATE incidents
			SET status = 'resolved', resolved_at = COALESCE(resolved_at, NOW())
			WHERE target_id = $1 AND status = 'open'
		`, id); err != nil {
			return Target{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return Target{}, err
	}
	return t, nil
}

func (s *Store) SetTargetMute(ctx context.Context, id uuid.UUID, mutedUntil *time.Time) (Target, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE targets SET muted_until = $2, updated_at = NOW() WHERE id = $1`, id, mutedUntil); err != nil {
		return Target{}, mapPGError(err)
	}
	return s.GetTarget(ctx, id)
}

func (s *Store) DeleteTarget(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM targets WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) TargetsForProbe(ctx context.Context, probeID uuid.UUID) ([]protocol.TargetConfig, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT t.id, t.name, t.host, t.probe_type, t.port_or_path,
		       t.interval_sec, t.timeout_ms, t.auto_mtr_on_loss, t.mtr_loss_threshold,
		       t.latency_warn_ms, COALESCE(t.probe_latency_overrides, '{}'::jsonb)
		FROM targets t
		WHERE t.enabled = TRUE
		  AND (
			t.assign_all_probes = TRUE
			OR EXISTS (
				SELECT 1 FROM probe_target_assignments pta
				WHERE pta.target_id = t.id AND pta.probe_id = $1
			)
		  )
		ORDER BY t.id ASC
	`, probeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	probeKey := probeID.String()
	out := make([]protocol.TargetConfig, 0)
	for rows.Next() {
		var id uuid.UUID
		var tc protocol.TargetConfig
		var overridesRaw []byte
		if err := rows.Scan(
			&id, &tc.Name, &tc.Host, &tc.ProbeType, &tc.PortOrPath,
			&tc.IntervalSec, &tc.TimeoutMs, &tc.AutoMTROnLoss, &tc.MTRLossThreshold,
			&tc.LatencyWarnMs, &overridesRaw,
		); err != nil {
			return nil, err
		}
		if len(overridesRaw) > 0 {
			var ov map[string]int
			if json.Unmarshal(overridesRaw, &ov) == nil {
				if customWarn, ok := ov[probeKey]; ok && customWarn > 0 {
					tc.LatencyWarnMs = customWarn
				}
			}
		}
		tc.ID = id.String()
		out = append(out, tc)
	}
	return out, rows.Err()
}

// --- MTR Snapshots ---

func (s *Store) InsertMTRSnapshot(ctx context.Context, probeID, targetID uuid.UUID, capturedAt time.Time, reason string, hops []protocol.MTRHop) (MTRSnapshot, error) {
	id := newUUIDv7()
	hopsJSON, err := json.Marshal(hops)
	if err != nil {
		return MTRSnapshot{}, err
	}
	var snap MTRSnapshot
	err = s.pool.QueryRow(ctx, `
		INSERT INTO mtr_snapshots (id, probe_id, target_id, captured_at, trigger_reason, hops_jsonb)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id, probe_id, target_id, captured_at, trigger_reason
	`, id, probeID, targetID, capturedAt, reason, hopsJSON).Scan(
		&snap.ID, &snap.ProbeID, &snap.TargetID, &snap.CapturedAt, &snap.TriggerReason,
	)
	if err != nil {
		return snap, mapPGError(err)
	}
	snap.Hops = hops
	return snap, nil
}

func (s *Store) ListMTRSnapshots(ctx context.Context, targetID uuid.UUID, limit int) ([]MTRSnapshot, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, m.probe_id, COALESCE(p.name, 'Unknown'), m.target_id,
		       m.captured_at, m.trigger_reason, m.hops_jsonb
		FROM mtr_snapshots m
		LEFT JOIN probes p ON p.id = m.probe_id
		WHERE m.target_id = $1
		ORDER BY m.captured_at DESC
		LIMIT $2
	`, targetID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]MTRSnapshot, 0)
	for rows.Next() {
		var m MTRSnapshot
		var raw []byte
		if err := rows.Scan(&m.ID, &m.ProbeID, &m.ProbeName, &m.TargetID, &m.CapturedAt, &m.TriggerReason, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &m.Hops); err != nil {
			m.Hops = []protocol.MTRHop{}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- Alerts & Incidents ---

type AlertRuleInput struct {
	Name            string
	TargetID        *uuid.UUID
	GroupID         *uuid.UUID
	Metric          string
	ThresholdValue  float64
	DurationSec     int
	QuorumMinProbes int
	CooldownSec     int
	ConfirmSec      int
	RecoverSec      int
	ChannelIDs      []uuid.UUID
	Enabled         bool
}

func normalizeUUIDSlice(in []uuid.UUID) []uuid.UUID {
	if len(in) == 0 {
		return []uuid.UUID{}
	}
	seen := make(map[uuid.UUID]bool, len(in))
	out := make([]uuid.UUID, 0, len(in))
	for _, id := range in {
		if id == uuid.Nil || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func decodeChannelIDs(raw []byte) []uuid.UUID {
	if len(raw) == 0 {
		return []uuid.UUID{}
	}
	var ids []uuid.UUID
	if err := json.Unmarshal(raw, &ids); err != nil {
		return []uuid.UUID{}
	}
	return normalizeUUIDSlice(ids)
}

func (s *Store) ListAlertRules(ctx context.Context) ([]AlertRule, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, target_id, group_id, metric, threshold_value,
		       duration_sec, quorum_min_probes, cooldown_sec, confirm_sec, recover_sec,
		       channel_ids, enabled, created_at
		FROM alert_rules
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AlertRule, 0)
	for rows.Next() {
		var r AlertRule
		var rawChannels []byte
		if err := rows.Scan(
			&r.ID, &r.Name, &r.TargetID, &r.GroupID, &r.Metric, &r.ThresholdValue,
			&r.DurationSec, &r.QuorumMinProbes, &r.CooldownSec, &r.ConfirmSec, &r.RecoverSec,
			&rawChannels, &r.Enabled, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		r.ChannelIDs = decodeChannelIDs(rawChannels)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) CreateAlertRule(ctx context.Context, in AlertRuleInput) (AlertRule, error) {
	id := newUUIDv7()
	chIDs := normalizeUUIDSlice(in.ChannelIDs)
	chJSON, _ := json.Marshal(chIDs)
	var r AlertRule
	var rawChannels []byte
	err := s.pool.QueryRow(ctx, `
		INSERT INTO alert_rules (id, name, target_id, group_id, metric, threshold_value,
		                         duration_sec, quorum_min_probes, cooldown_sec, confirm_sec, recover_sec,
		                         channel_ids, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id, name, target_id, group_id, metric, threshold_value,
		          duration_sec, quorum_min_probes, cooldown_sec, confirm_sec, recover_sec,
		          channel_ids, enabled, created_at
	`, id, in.Name, in.TargetID, in.GroupID, in.Metric, in.ThresholdValue,
		in.DurationSec, in.QuorumMinProbes, in.CooldownSec, in.ConfirmSec, in.RecoverSec,
		chJSON, in.Enabled).Scan(
		&r.ID, &r.Name, &r.TargetID, &r.GroupID, &r.Metric, &r.ThresholdValue,
		&r.DurationSec, &r.QuorumMinProbes, &r.CooldownSec, &r.ConfirmSec, &r.RecoverSec,
		&rawChannels, &r.Enabled, &r.CreatedAt,
	)
	r.ChannelIDs = decodeChannelIDs(rawChannels)
	return r, mapPGError(err)
}

func (s *Store) UpdateAlertRule(ctx context.Context, id uuid.UUID, in AlertRuleInput) (AlertRule, error) {
	chIDs := normalizeUUIDSlice(in.ChannelIDs)
	chJSON, _ := json.Marshal(chIDs)
	var r AlertRule
	var rawChannels []byte
	err := s.pool.QueryRow(ctx, `
		UPDATE alert_rules
		SET name = $2, target_id = $3, group_id = $4, metric = $5, threshold_value = $6,
		    duration_sec = $7, quorum_min_probes = $8, cooldown_sec = $9,
		    confirm_sec = $10, recover_sec = $11, channel_ids = $12, enabled = $13
		WHERE id = $1
		RETURNING id, name, target_id, group_id, metric, threshold_value,
		          duration_sec, quorum_min_probes, cooldown_sec, confirm_sec, recover_sec,
		          channel_ids, enabled, created_at
	`, id, in.Name, in.TargetID, in.GroupID, in.Metric, in.ThresholdValue,
		in.DurationSec, in.QuorumMinProbes, in.CooldownSec, in.ConfirmSec, in.RecoverSec,
		chJSON, in.Enabled).Scan(
		&r.ID, &r.Name, &r.TargetID, &r.GroupID, &r.Metric, &r.ThresholdValue,
		&r.DurationSec, &r.QuorumMinProbes, &r.CooldownSec, &r.ConfirmSec, &r.RecoverSec,
		&rawChannels, &r.Enabled, &r.CreatedAt,
	)
	r.ChannelIDs = decodeChannelIDs(rawChannels)
	return r, mapPGError(err)
}

func (s *Store) DeleteAlertRule(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alert_rules WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func normalizeSeverityFilter(f string) string {
	if f == "critical" {
		return "critical"
	}
	return "all"
}

func decodeTelegramMessageIDs(raw []byte) map[string]int64 {
	out := make(map[string]int64)
	if len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func (s *Store) ListAlertChannels(ctx context.Context) ([]AlertChannel, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, type, name, config_encrypted, config_hint, COALESCE(severity_filter, 'all'), enabled, created_at
		FROM alert_channels
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AlertChannel, 0)
	for rows.Next() {
		var c AlertChannel
		if err := rows.Scan(&c.ID, &c.Type, &c.Name, &c.ConfigEncrypted, &c.ConfigHint, &c.SeverityFilter, &c.Enabled, &c.CreatedAt); err != nil {
			return nil, err
		}
		c.SeverityFilter = normalizeSeverityFilter(c.SeverityFilter)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetAlertChannel(ctx context.Context, id uuid.UUID) (AlertChannel, error) {
	var c AlertChannel
	err := s.pool.QueryRow(ctx, `
		SELECT id, type, name, config_encrypted, config_hint, COALESCE(severity_filter, 'all'), enabled, created_at
		FROM alert_channels WHERE id = $1
	`, id).Scan(&c.ID, &c.Type, &c.Name, &c.ConfigEncrypted, &c.ConfigHint, &c.SeverityFilter, &c.Enabled, &c.CreatedAt)
	c.SeverityFilter = normalizeSeverityFilter(c.SeverityFilter)
	return c, mapPGError(err)
}

func (s *Store) CreateAlertChannel(ctx context.Context, typ, name string, enc []byte, hint, severityFilter string, enabled bool) (AlertChannel, error) {
	id := newUUIDv7()
	sf := normalizeSeverityFilter(severityFilter)
	var c AlertChannel
	err := s.pool.QueryRow(ctx, `
		INSERT INTO alert_channels (id, type, name, config_encrypted, config_hint, severity_filter, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, type, name, config_hint, COALESCE(severity_filter, 'all'), enabled, created_at
	`, id, typ, name, enc, hint, sf, enabled).Scan(&c.ID, &c.Type, &c.Name, &c.ConfigHint, &c.SeverityFilter, &c.Enabled, &c.CreatedAt)
	c.SeverityFilter = normalizeSeverityFilter(c.SeverityFilter)
	return c, mapPGError(err)
}

func (s *Store) UpdateAlertChannel(ctx context.Context, id uuid.UUID, name string, enc []byte, hint, severityFilter string, enabled bool) (AlertChannel, error) {
	sf := normalizeSeverityFilter(severityFilter)
	var c AlertChannel
	err := s.pool.QueryRow(ctx, `
		UPDATE alert_channels
		SET name = $2, config_encrypted = $3, config_hint = $4, severity_filter = $5, enabled = $6
		WHERE id = $1
		RETURNING id, type, name, config_hint, COALESCE(severity_filter, 'all'), enabled, created_at
	`, id, name, enc, hint, sf, enabled).Scan(&c.ID, &c.Type, &c.Name, &c.ConfigHint, &c.SeverityFilter, &c.Enabled, &c.CreatedAt)
	c.SeverityFilter = normalizeSeverityFilter(c.SeverityFilter)
	return c, mapPGError(err)
}

func removeUUIDFromSlice(in []uuid.UUID, target uuid.UUID) ([]uuid.UUID, bool) {
	removed := false
	out := make([]uuid.UUID, 0, len(in))
	for _, id := range in {
		if id == target {
			removed = true
			continue
		}
		out = append(out, id)
	}
	return out, removed
}

func (s *Store) DeleteAlertChannel(ctx context.Context, id uuid.UUID) (DeleteChannelResult, error) {
	res := DeleteChannelResult{
		DisabledRuleNames: make([]string, 0),
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)

	var existsID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT id FROM alert_channels WHERE id = $1 FOR UPDATE`, id).Scan(&existsID); err != nil {
		return res, mapPGError(err)
	}

	// 1. Strip deleted channel from target_groups.default_channel_ids
	type grpRow struct {
		id  uuid.UUID
		raw []byte
	}
	gRows, err := tx.Query(ctx, `SELECT id, COALESCE(default_channel_ids, '[]'::jsonb) FROM target_groups`)
	if err != nil {
		return res, mapPGError(err)
	}
	var groupsToCheck []grpRow
	for gRows.Next() {
		var gr grpRow
		if err := gRows.Scan(&gr.id, &gr.raw); err != nil {
			gRows.Close()
			return res, err
		}
		groupsToCheck = append(groupsToCheck, gr)
	}
	gRows.Close()
	if err := gRows.Err(); err != nil {
		return res, err
	}
	for _, gr := range groupsToCheck {
		remaining, removed := removeUUIDFromSlice(decodeChannelIDs(gr.raw), id)
		if !removed {
			continue
		}
		chJSON, _ := json.Marshal(remaining)
		if _, err := tx.Exec(ctx, `UPDATE target_groups SET default_channel_ids = $2 WHERE id = $1`, gr.id, chJSON); err != nil {
			return res, mapPGError(err)
		}
		res.UpdatedGroupCount++
	}

	// 2. Strip deleted channel from alert_rules.channel_ids; if a rule exclusively referenced
	// this channel, disable it (enabled = FALSE) so it cannot leak to other channels.
	type ruleRow struct {
		id      uuid.UUID
		name    string
		raw     []byte
		enabled bool
	}
	rRows, err := tx.Query(ctx, `SELECT id, name, COALESCE(channel_ids, '[]'::jsonb), enabled FROM alert_rules`)
	if err != nil {
		return res, mapPGError(err)
	}
	var rulesToCheck []ruleRow
	for rRows.Next() {
		var rr ruleRow
		if err := rRows.Scan(&rr.id, &rr.name, &rr.raw, &rr.enabled); err != nil {
			rRows.Close()
			return res, err
		}
		rulesToCheck = append(rulesToCheck, rr)
	}
	rRows.Close()
	if err := rRows.Err(); err != nil {
		return res, err
	}
	for _, rr := range rulesToCheck {
		remaining, removed := removeUUIDFromSlice(decodeChannelIDs(rr.raw), id)
		if !removed {
			continue
		}
		newEnabled := rr.enabled
		if len(remaining) == 0 {
			newEnabled = false
			res.DisabledRuleNames = append(res.DisabledRuleNames, rr.name)
		}
		chJSON, _ := json.Marshal(remaining)
		if _, err := tx.Exec(ctx, `UPDATE alert_rules SET channel_ids = $2, enabled = $3 WHERE id = $1`, rr.id, chJSON, newEnabled); err != nil {
			return res, mapPGError(err)
		}
		res.UpdatedRuleCount++
	}

	// 3. Count notification_routes referencing this channel (cascade deleted with alert_channels).
	var routeCount int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM notification_routes WHERE channel_id = $1`, id).Scan(&routeCount); err != nil {
		return res, mapPGError(err)
	}
	res.AffectedRoutesCount = routeCount

	tag, err := tx.Exec(ctx, `DELETE FROM alert_channels WHERE id = $1`, id)
	if err != nil {
		return res, mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return res, ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	res.Deleted = true
	return res, nil
}

func normalizeRouteSeverityFilter(f string) string {
	switch strings.ToLower(strings.TrimSpace(f)) {
	case "all":
		return "all"
	case "critical":
		return "critical"
	default:
		return "inherit"
	}
}

func (s *Store) ListNotificationRoutes(ctx context.Context) ([]NotificationRoute, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, scope_type, target_id, group_id, channel_id,
		       telegram_thread_id, COALESCE(topic_label, ''), COALESCE(severity_filter, 'inherit'),
		       enabled, created_at, updated_at
		FROM notification_routes
		ORDER BY
			CASE scope_type WHEN 'target' THEN 0 WHEN 'group' THEN 1 ELSE 2 END ASC,
			created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]NotificationRoute, 0)
	for rows.Next() {
		var nr NotificationRoute
		if err := rows.Scan(
			&nr.ID, &nr.ScopeType, &nr.TargetID, &nr.GroupID, &nr.ChannelID,
			&nr.TelegramThreadID, &nr.TopicLabel, &nr.SeverityFilter,
			&nr.Enabled, &nr.CreatedAt, &nr.UpdatedAt,
		); err != nil {
			return nil, err
		}
		nr.SeverityFilter = normalizeRouteSeverityFilter(nr.SeverityFilter)
		out = append(out, nr)
	}
	return out, rows.Err()
}

func (s *Store) GetNotificationRoute(ctx context.Context, id uuid.UUID) (NotificationRoute, error) {
	var nr NotificationRoute
	err := s.pool.QueryRow(ctx, `
		SELECT id, scope_type, target_id, group_id, channel_id,
		       telegram_thread_id, COALESCE(topic_label, ''), COALESCE(severity_filter, 'inherit'),
		       enabled, created_at, updated_at
		FROM notification_routes
		WHERE id = $1
	`, id).Scan(
		&nr.ID, &nr.ScopeType, &nr.TargetID, &nr.GroupID, &nr.ChannelID,
		&nr.TelegramThreadID, &nr.TopicLabel, &nr.SeverityFilter,
		&nr.Enabled, &nr.CreatedAt, &nr.UpdatedAt,
	)
	nr.SeverityFilter = normalizeRouteSeverityFilter(nr.SeverityFilter)
	return nr, mapPGError(err)
}

func (s *Store) CreateNotificationRoute(ctx context.Context, in NotificationRouteInput) (NotificationRoute, error) {
	id := newUUIDv7()
	sf := normalizeRouteSeverityFilter(in.SeverityFilter)
	var nr NotificationRoute
	err := s.pool.QueryRow(ctx, `
		INSERT INTO notification_routes (
			id, scope_type, target_id, group_id, channel_id,
			telegram_thread_id, topic_label, severity_filter, enabled
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id, scope_type, target_id, group_id, channel_id,
		          telegram_thread_id, COALESCE(topic_label, ''), COALESCE(severity_filter, 'inherit'),
		          enabled, created_at, updated_at
	`, id, in.ScopeType, in.TargetID, in.GroupID, in.ChannelID,
		in.TelegramThreadID, strings.TrimSpace(in.TopicLabel), sf, in.Enabled).Scan(
		&nr.ID, &nr.ScopeType, &nr.TargetID, &nr.GroupID, &nr.ChannelID,
		&nr.TelegramThreadID, &nr.TopicLabel, &nr.SeverityFilter,
		&nr.Enabled, &nr.CreatedAt, &nr.UpdatedAt,
	)
	nr.SeverityFilter = normalizeRouteSeverityFilter(nr.SeverityFilter)
	return nr, mapPGError(err)
}

func (s *Store) UpdateNotificationRoute(ctx context.Context, id uuid.UUID, in NotificationRouteInput) (NotificationRoute, error) {
	sf := normalizeRouteSeverityFilter(in.SeverityFilter)
	var nr NotificationRoute
	err := s.pool.QueryRow(ctx, `
		UPDATE notification_routes
		SET scope_type = $2,
		    target_id = $3,
		    group_id = $4,
		    channel_id = $5,
		    telegram_thread_id = $6,
		    topic_label = $7,
		    severity_filter = $8,
		    enabled = $9,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, scope_type, target_id, group_id, channel_id,
		          telegram_thread_id, COALESCE(topic_label, ''), COALESCE(severity_filter, 'inherit'),
		          enabled, created_at, updated_at
	`, id, in.ScopeType, in.TargetID, in.GroupID, in.ChannelID,
		in.TelegramThreadID, strings.TrimSpace(in.TopicLabel), sf, in.Enabled).Scan(
		&nr.ID, &nr.ScopeType, &nr.TargetID, &nr.GroupID, &nr.ChannelID,
		&nr.TelegramThreadID, &nr.TopicLabel, &nr.SeverityFilter,
		&nr.Enabled, &nr.CreatedAt, &nr.UpdatedAt,
	)
	nr.SeverityFilter = normalizeRouteSeverityFilter(nr.SeverityFilter)
	return nr, mapPGError(err)
}

func (s *Store) DeleteNotificationRoute(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM notification_routes WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func scanIncidentRows(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]Incident, error) {
	out := make([]Incident, 0)
	for rows.Next() {
		var inc Incident
		var rawProbes, rawMsgIDs []byte
		if err := rows.Scan(
			&inc.ID, &inc.RuleID, &inc.RuleName, &inc.TargetID, &inc.TargetName,
			&inc.Status, &inc.Severity, &rawProbes, &inc.PeakValue, &inc.StartedAt, &inc.ResolvedAt,
			&inc.LastNotifiedAt, &inc.NotifiedSeverity, &rawMsgIDs,
			&inc.AcknowledgedAt, &inc.AcknowledgedBy, &inc.Summary,
		); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(rawProbes, &inc.AffectedProbes); err != nil {
			inc.AffectedProbes = []string{}
		}
		inc.TelegramMessageIDs = decodeTelegramMessageIDs(rawMsgIDs)
		out = append(out, inc)
	}
	return out, rows.Err()
}

func (s *Store) ListIncidents(ctx context.Context, limit int) ([]Incident, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT i.id, i.rule_id, COALESCE(r.name, 'Deleted Rule'), i.target_id,
		       COALESCE(t.name, 'Fleet / System'), i.status, i.severity, i.affected_probes,
		       i.peak_value, i.started_at, i.resolved_at, i.last_notified_at,
		       COALESCE(i.notified_severity, ''), COALESCE(i.telegram_message_ids, '{}'::jsonb),
		       i.acknowledged_at, COALESCE(i.acknowledged_by, ''), i.summary
		FROM incidents i
		LEFT JOIN alert_rules r ON r.id = i.rule_id
		LEFT JOIN targets t ON t.id = i.target_id
		ORDER BY (i.status = 'open') DESC, i.started_at DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanIncidentRows(rows)
}

func (s *Store) ListOpenIncidents(ctx context.Context) ([]Incident, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT i.id, i.rule_id, COALESCE(r.name, 'Deleted Rule'), i.target_id,
		       COALESCE(t.name, 'Fleet / System'), i.status, i.severity, i.affected_probes,
		       i.peak_value, i.started_at, i.resolved_at, i.last_notified_at,
		       COALESCE(i.notified_severity, ''), COALESCE(i.telegram_message_ids, '{}'::jsonb),
		       i.acknowledged_at, COALESCE(i.acknowledged_by, ''), i.summary
		FROM incidents i
		LEFT JOIN alert_rules r ON r.id = i.rule_id
		LEFT JOIN targets t ON t.id = i.target_id
		WHERE i.status = 'open'
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanIncidentRows(rows)
}

func (s *Store) CountOpenIncidents(ctx context.Context) (int, error) {
	var cnt int
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM incidents WHERE status = 'open'`).Scan(&cnt)
	return cnt, err
}

func (s *Store) UpsertOpenIncident(ctx context.Context, ruleID uuid.UUID, targetID *uuid.UUID, affectedProbes []string, peak float64, severity string, now time.Time, summary string) (Incident, bool, bool, error) {
	if severity != "critical" {
		severity = "warn"
	}
	probesJSON, _ := json.Marshal(affectedProbes)

	var existing Incident
	var rawProbes, rawMsgIDs []byte
	var err error
	if targetID != nil {
		err = s.pool.QueryRow(ctx, `
			SELECT id, rule_id, target_id, status, severity, affected_probes, peak_value, started_at, resolved_at,
			       last_notified_at, COALESCE(notified_severity, ''), COALESCE(telegram_message_ids, '{}'::jsonb),
			       acknowledged_at, COALESCE(acknowledged_by, ''), summary
			FROM incidents WHERE rule_id = $1 AND target_id = $2 AND status = 'open'
		`, ruleID, *targetID).Scan(
			&existing.ID, &existing.RuleID, &existing.TargetID, &existing.Status, &existing.Severity, &rawProbes,
			&existing.PeakValue, &existing.StartedAt, &existing.ResolvedAt, &existing.LastNotifiedAt,
			&existing.NotifiedSeverity, &rawMsgIDs, &existing.AcknowledgedAt, &existing.AcknowledgedBy, &existing.Summary,
		)
	} else {
		err = s.pool.QueryRow(ctx, `
			SELECT id, rule_id, target_id, status, severity, affected_probes, peak_value, started_at, resolved_at,
			       last_notified_at, COALESCE(notified_severity, ''), COALESCE(telegram_message_ids, '{}'::jsonb),
			       acknowledged_at, COALESCE(acknowledged_by, ''), summary
			FROM incidents WHERE rule_id = $1 AND target_id IS NULL AND status = 'open'
		`, ruleID).Scan(
			&existing.ID, &existing.RuleID, &existing.TargetID, &existing.Status, &existing.Severity, &rawProbes,
			&existing.PeakValue, &existing.StartedAt, &existing.ResolvedAt, &existing.LastNotifiedAt,
			&existing.NotifiedSeverity, &rawMsgIDs, &existing.AcknowledgedAt, &existing.AcknowledgedBy, &existing.Summary,
		)
	}

	if err == nil {
		if existing.Severity == "" {
			existing.Severity = "warn"
		}
		escalated := existing.Severity == "warn" && severity == "critical"
		nextSeverity := existing.Severity
		if severity == "critical" {
			nextSeverity = "critical"
		}
		if peak < existing.PeakValue {
			peak = existing.PeakValue
		}
		_, updErr := s.pool.Exec(ctx, `
			UPDATE incidents SET affected_probes = $2, peak_value = $3, summary = $4, severity = $5 WHERE id = $1
		`, existing.ID, probesJSON, peak, summary, nextSeverity)
		existing.AffectedProbes = affectedProbes
		existing.PeakValue = peak
		existing.Summary = summary
		existing.Severity = nextSeverity
		existing.TelegramMessageIDs = decodeTelegramMessageIDs(rawMsgIDs)
		return existing, false, escalated, updErr
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, false, false, err
	}

	id := newUUIDv7()
	err = s.pool.QueryRow(ctx, `
		INSERT INTO incidents (id, rule_id, target_id, status, severity, affected_probes, peak_value, started_at, summary)
		VALUES ($1, $2, $3, 'open', $4, $5, $6, $7, $8)
		RETURNING id, rule_id, target_id, status, severity, peak_value, started_at, resolved_at, last_notified_at,
		          COALESCE(notified_severity, ''), COALESCE(telegram_message_ids, '{}'::jsonb),
		          acknowledged_at, COALESCE(acknowledged_by, ''), summary
	`, id, ruleID, targetID, severity, probesJSON, peak, now, summary).Scan(
		&existing.ID, &existing.RuleID, &existing.TargetID, &existing.Status, &existing.Severity,
		&existing.PeakValue, &existing.StartedAt, &existing.ResolvedAt, &existing.LastNotifiedAt,
		&existing.NotifiedSeverity, &rawMsgIDs, &existing.AcknowledgedAt, &existing.AcknowledgedBy, &existing.Summary,
	)
	if err != nil {
		return Incident{}, false, false, mapPGError(err)
	}
	existing.AffectedProbes = affectedProbes
	existing.TelegramMessageIDs = decodeTelegramMessageIDs(rawMsgIDs)
	return existing, true, false, nil
}

func (s *Store) ResolveOpenIncident(ctx context.Context, ruleID uuid.UUID, targetID *uuid.UUID, now time.Time) (*Incident, error) {
	var inc Incident
	var rawProbes, rawMsgIDs []byte
	var err error
	if targetID != nil {
		err = s.pool.QueryRow(ctx, `
			UPDATE incidents
			SET status = 'resolved', resolved_at = $3
			WHERE rule_id = $1 AND target_id = $2 AND status = 'open'
			RETURNING id, rule_id, target_id, status, severity, affected_probes, peak_value, started_at, resolved_at,
			          last_notified_at, COALESCE(notified_severity, ''), COALESCE(telegram_message_ids, '{}'::jsonb),
			          acknowledged_at, COALESCE(acknowledged_by, ''), summary
		`, ruleID, *targetID, now).Scan(
			&inc.ID, &inc.RuleID, &inc.TargetID, &inc.Status, &inc.Severity, &rawProbes,
			&inc.PeakValue, &inc.StartedAt, &inc.ResolvedAt, &inc.LastNotifiedAt,
			&inc.NotifiedSeverity, &rawMsgIDs, &inc.AcknowledgedAt, &inc.AcknowledgedBy, &inc.Summary,
		)
	} else {
		err = s.pool.QueryRow(ctx, `
			UPDATE incidents
			SET status = 'resolved', resolved_at = $2
			WHERE rule_id = $1 AND target_id IS NULL AND status = 'open'
			RETURNING id, rule_id, target_id, status, severity, affected_probes, peak_value, started_at, resolved_at,
			          last_notified_at, COALESCE(notified_severity, ''), COALESCE(telegram_message_ids, '{}'::jsonb),
			          acknowledged_at, COALESCE(acknowledged_by, ''), summary
		`, ruleID, now).Scan(
			&inc.ID, &inc.RuleID, &inc.TargetID, &inc.Status, &inc.Severity, &rawProbes,
			&inc.PeakValue, &inc.StartedAt, &inc.ResolvedAt, &inc.LastNotifiedAt,
			&inc.NotifiedSeverity, &rawMsgIDs, &inc.AcknowledgedAt, &inc.AcknowledgedBy, &inc.Summary,
		)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(rawProbes, &inc.AffectedProbes)
	inc.TelegramMessageIDs = decodeTelegramMessageIDs(rawMsgIDs)
	return &inc, nil
}

func (s *Store) MarkIncidentNotified(ctx context.Context, id uuid.UUID, notifiedSeverity string, now time.Time, telegramMsgIDs map[string]int64) error {
	if telegramMsgIDs == nil {
		telegramMsgIDs = map[string]int64{}
	}
	msgIDsJSON, _ := json.Marshal(telegramMsgIDs)
	if now.IsZero() {
		_, err := s.pool.Exec(ctx, `
			UPDATE incidents
			SET telegram_message_ids = COALESCE(telegram_message_ids, '{}'::jsonb) || $2::jsonb
			WHERE id = $1
		`, id, msgIDsJSON)
		return err
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE incidents
		SET last_notified_at = $2,
		    notified_severity = CASE
		        WHEN notified_severity = 'critical' OR $3 = 'critical' THEN 'critical'
		        WHEN $3 <> '' THEN $3
		        ELSE notified_severity
		    END,
		    telegram_message_ids = COALESCE(telegram_message_ids, '{}'::jsonb) || $4::jsonb
		WHERE id = $1
	`, id, now, notifiedSeverity, msgIDsJSON)
	return err
}

func (s *Store) AcknowledgeIncident(ctx context.Context, id uuid.UUID, ackBy string, now time.Time) (Incident, error) {
	if ackBy == "" {
		ackBy = "admin"
	}
	var inc Incident
	var rawProbes, rawMsgIDs []byte
	err := s.pool.QueryRow(ctx, `
		UPDATE incidents i
		SET acknowledged_at = COALESCE(i.acknowledged_at, $2),
		    acknowledged_by = CASE WHEN i.acknowledged_by = '' THEN $3 ELSE i.acknowledged_by END
		WHERE i.id = $1 AND i.status = 'open'
		RETURNING i.id, i.rule_id,
		          COALESCE((SELECT r.name FROM alert_rules r WHERE r.id = i.rule_id), 'Deleted Rule'),
		          i.target_id,
		          COALESCE((SELECT t.name FROM targets t WHERE t.id = i.target_id), 'Fleet / System'),
		          i.status, i.severity, i.affected_probes, i.peak_value, i.started_at, i.resolved_at,
		          i.last_notified_at, COALESCE(i.notified_severity, ''), COALESCE(i.telegram_message_ids, '{}'::jsonb),
		          i.acknowledged_at, COALESCE(i.acknowledged_by, ''), i.summary
	`, id, now, ackBy).Scan(
		&inc.ID, &inc.RuleID, &inc.RuleName, &inc.TargetID, &inc.TargetName,
		&inc.Status, &inc.Severity, &rawProbes, &inc.PeakValue, &inc.StartedAt, &inc.ResolvedAt,
		&inc.LastNotifiedAt, &inc.NotifiedSeverity, &rawMsgIDs,
		&inc.AcknowledgedAt, &inc.AcknowledgedBy, &inc.Summary,
	)
	if err != nil {
		return Incident{}, mapPGError(err)
	}
	if err := json.Unmarshal(rawProbes, &inc.AffectedProbes); err != nil {
		inc.AffectedProbes = []string{}
	}
	inc.TelegramMessageIDs = decodeTelegramMessageIDs(rawMsgIDs)
	return inc, nil
}

func (s *Store) CloseIncidentByID(ctx context.Context, id uuid.UUID, closedBy string, now time.Time) (Incident, error) {
	if strings.TrimSpace(closedBy) == "" {
		closedBy = "admin"
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var inc Incident
	var rawProbes, rawMsgIDs []byte
	err := s.pool.QueryRow(ctx, `
		UPDATE incidents i
		SET status = 'resolved',
		    resolved_at = COALESCE(i.resolved_at, $2),
		    summary = CASE
		        WHEN i.summary = '' THEN 'Manually closed by ' || $3
		        WHEN POSITION('Manually closed by ' IN i.summary) > 0 THEN i.summary
		        ELSE i.summary || ' (Manually closed by ' || $3 || ')'
		    END
		WHERE i.id = $1 AND i.status = 'open'
		RETURNING i.id, i.rule_id,
		          COALESCE((SELECT r.name FROM alert_rules r WHERE r.id = i.rule_id), 'Deleted Rule'),
		          i.target_id,
		          COALESCE((SELECT t.name FROM targets t WHERE t.id = i.target_id), 'Fleet / System'),
		          i.status, i.severity, i.affected_probes, i.peak_value, i.started_at, i.resolved_at,
		          i.last_notified_at, COALESCE(i.notified_severity, ''), COALESCE(i.telegram_message_ids, '{}'::jsonb),
		          i.acknowledged_at, COALESCE(i.acknowledged_by, ''), i.summary
	`, id, now, closedBy).Scan(
		&inc.ID, &inc.RuleID, &inc.RuleName, &inc.TargetID, &inc.TargetName,
		&inc.Status, &inc.Severity, &rawProbes, &inc.PeakValue, &inc.StartedAt, &inc.ResolvedAt,
		&inc.LastNotifiedAt, &inc.NotifiedSeverity, &rawMsgIDs,
		&inc.AcknowledgedAt, &inc.AcknowledgedBy, &inc.Summary,
	)
	if err != nil {
		return Incident{}, mapPGError(err)
	}
	if err := json.Unmarshal(rawProbes, &inc.AffectedProbes); err != nil {
		inc.AffectedProbes = []string{}
	}
	inc.TelegramMessageIDs = decodeTelegramMessageIDs(rawMsgIDs)
	return inc, nil
}

func (s *Store) ClearIncidents(ctx context.Context, includeOpen bool) (int64, error) {
	query := `DELETE FROM incidents WHERE status = 'resolved'`
	if includeOpen {
		query = `DELETE FROM incidents`
	}
	tag, err := s.pool.Exec(ctx, query)
	if err != nil {
		return 0, mapPGError(err)
	}
	return tag.RowsAffected(), nil
}

// --- Settings & Retention ---

const settingsSelectCols = `
	raw_retention_days, agg_retention_days, default_quorum_min,
	COALESCE(brand_name, ''), alerting_enabled,
	COALESCE(public_base_url, ''), COALESCE(alert_timezone, ''),
	COALESCE(alert_link_mode, 'share'), share_link_ttl_hours,
	default_confirm_critical_sec, default_confirm_warn_sec, default_recover_sec,
	noc_tv_allow_unauth, noc_tv_kiosk_token_enc, updated_at
`

func scanSystemSettings(row interface{ Scan(...any) error }) (SystemSettings, error) {
	var st SystemSettings
	err := row.Scan(
		&st.RawRetentionDays, &st.AggRetentionDays, &st.DefaultQuorumMin,
		&st.BrandName, &st.AlertingEnabled,
		&st.PublicBaseURL, &st.AlertTimezone,
		&st.AlertLinkMode, &st.ShareLinkTTLHours,
		&st.DefaultConfirmCriticalSec, &st.DefaultConfirmWarnSec, &st.DefaultRecoverSec,
		&st.NocTVAllowUnauth, &st.NocTVKioskTokenEnc, &st.UpdatedAt,
	)
	return st, err
}

func (s *Store) GetSettings(ctx context.Context) (SystemSettings, error) {
	st, err := scanSystemSettings(s.pool.QueryRow(ctx, `SELECT `+settingsSelectCols+` FROM system_settings WHERE id = 1`))
	return st, mapPGError(err)
}

func (s *Store) SetAlertingEnabled(ctx context.Context, enabled bool) (SystemSettings, error) {
	st, err := scanSystemSettings(s.pool.QueryRow(ctx, `
		UPDATE system_settings
		SET alerting_enabled = $1, updated_at = NOW()
		WHERE id = 1
		RETURNING `+settingsSelectCols, enabled))
	return st, mapPGError(err)
}

func (s *Store) UpdateSettings(ctx context.Context, in SettingsUpdateInput) (SystemSettings, error) {
	prev, err := s.GetSettings(ctx)
	if err != nil {
		return prev, err
	}

	rawDays := prev.RawRetentionDays
	if in.RawRetentionDays != nil {
		rawDays = *in.RawRetentionDays
	}
	aggDays := prev.AggRetentionDays
	if in.AggRetentionDays != nil {
		aggDays = *in.AggRetentionDays
	}
	defaultQuorum := prev.DefaultQuorumMin
	if in.DefaultQuorumMin != nil {
		defaultQuorum = *in.DefaultQuorumMin
	}
	brandName := prev.BrandName
	if in.BrandName != nil {
		brandName = *in.BrandName
	}
	alertingEnabled := prev.AlertingEnabled
	if in.AlertingEnabled != nil {
		alertingEnabled = *in.AlertingEnabled
	}
	publicBaseURL := prev.PublicBaseURL
	if in.PublicBaseURL != nil {
		publicBaseURL = *in.PublicBaseURL
	}
	alertTimezone := prev.AlertTimezone
	if in.AlertTimezone != nil {
		alertTimezone = *in.AlertTimezone
	}
	alertLinkMode := prev.AlertLinkMode
	if alertLinkMode == "" {
		alertLinkMode = "share"
	}
	if in.AlertLinkMode != nil {
		alertLinkMode = *in.AlertLinkMode
	}
	shareTTLHours := prev.ShareLinkTTLHours
	if in.ShareLinkTTLHours != nil {
		shareTTLHours = *in.ShareLinkTTLHours
	}
	defCritSec := prev.DefaultConfirmCriticalSec
	if in.DefaultConfirmCriticalSec != nil {
		defCritSec = *in.DefaultConfirmCriticalSec
	}
	defWarnSec := prev.DefaultConfirmWarnSec
	if in.DefaultConfirmWarnSec != nil {
		defWarnSec = *in.DefaultConfirmWarnSec
	}
	defRecoverSec := prev.DefaultRecoverSec
	if in.DefaultRecoverSec != nil {
		defRecoverSec = *in.DefaultRecoverSec
	}
	tvAllowUnauth := prev.NocTVAllowUnauth
	if in.NocTVAllowUnauth != nil {
		v := *in.NocTVAllowUnauth
		tvAllowUnauth = &v
	}
	tvTokenEnc := prev.NocTVKioskTokenEnc
	if in.UpdateTVKioskToken {
		if in.NocTVKioskTokenEnc == nil {
			tvTokenEnc = []byte{}
		} else {
			tvTokenEnc = in.NocTVKioskTokenEnc
		}
	}

	st, err := scanSystemSettings(s.pool.QueryRow(ctx, `
		UPDATE system_settings
		SET raw_retention_days = $1,
		    agg_retention_days = $2,
		    default_quorum_min = $3,
		    brand_name = $4,
		    alerting_enabled = $5,
		    public_base_url = $6,
		    alert_timezone = $7,
		    alert_link_mode = $8,
		    share_link_ttl_hours = $9,
		    default_confirm_critical_sec = $10,
		    default_confirm_warn_sec = $11,
		    default_recover_sec = $12,
		    noc_tv_allow_unauth = $13,
		    noc_tv_kiosk_token_enc = $14,
		    updated_at = NOW()
		WHERE id = 1
		RETURNING `+settingsSelectCols,
		rawDays, aggDays, defaultQuorum, brandName, alertingEnabled,
		publicBaseURL, alertTimezone, alertLinkMode, shareTTLHours,
		defCritSec, defWarnSec, defRecoverSec,
		tvAllowUnauth, tvTokenEnc,
	))
	if err != nil {
		return st, mapPGError(err)
	}

	// Only re-apply TimescaleDB retention policies when retention days actually changed.
	if rawDays != prev.RawRetentionDays || aggDays != prev.AggRetentionDays {
		rawInterval := fmt.Sprintf("%d days", rawDays)
		aggInterval := fmt.Sprintf("%d days", aggDays)

		policies := []struct {
			relation string
			interval string
		}{
			{"ping_samples", rawInterval},
			{"agg_1m", aggInterval},
			{"agg_5m", aggInterval},
			{"agg_1h", aggInterval},
		}

		for _, p := range policies {
			if _, err := s.pool.Exec(ctx, `SELECT remove_retention_policy($1, if_exists => TRUE)`, p.relation); err != nil {
				return st, fmt.Errorf("remove retention %s: %w", p.relation, err)
			}
			if _, err := s.pool.Exec(ctx, `SELECT add_retention_policy($1, $2::interval, if_not_exists => TRUE)`, p.relation, p.interval); err != nil {
				return st, fmt.Errorf("add retention %s: %w", p.relation, err)
			}
		}
	}

	return st, nil
}

func (s *Store) UpdateSettingsAndRetention(ctx context.Context, rawDays, aggDays, defaultQuorum int, brandName string, alertingEnabled *bool) (SystemSettings, error) {
	return s.UpdateSettings(ctx, SettingsUpdateInput{
		RawRetentionDays: &rawDays,
		AggRetentionDays: &aggDays,
		DefaultQuorumMin: &defaultQuorum,
		BrandName:        &brandName,
		AlertingEnabled:  alertingEnabled,
	})
}

// --- Ingress / Domain Settings ---

const ingressSelectCols = `
	ingress_mode, domain, alias_domains, tls_mode, acme_email, acme_staging,
	cloudflare_api_token_enc, custom_cert_pem, custom_key_pem_enc,
	force_https, hsts_enabled, block_direct_ip, trusted_proxy_cidrs,
	sync_public_base_url, last_apply_status, last_apply_error, last_applied_at, updated_at
`

func scanIngressSettings(row pgx.Row) (IngressSettings, error) {
	var st IngressSettings
	var aliasRaw, cidrRaw []byte
	err := row.Scan(
		&st.IngressMode,
		&st.Domain,
		&aliasRaw,
		&st.TLSMode,
		&st.ACMEEmail,
		&st.ACMEStaging,
		&st.CloudflareAPITokenEnc,
		&st.CustomCertPEM,
		&st.CustomKeyPEMEnc,
		&st.ForceHTTPS,
		&st.HSTSEnabled,
		&st.BlockDirectIP,
		&cidrRaw,
		&st.SyncPublicBaseURL,
		&st.LastApplyStatus,
		&st.LastApplyError,
		&st.LastAppliedAt,
		&st.UpdatedAt,
	)
	if err != nil {
		return st, err
	}
	if len(aliasRaw) > 0 {
		_ = json.Unmarshal(aliasRaw, &st.AliasDomains)
	}
	if st.AliasDomains == nil {
		st.AliasDomains = []string{}
	}
	if len(cidrRaw) > 0 {
		_ = json.Unmarshal(cidrRaw, &st.TrustedProxyCIDRs)
	}
	if len(st.TrustedProxyCIDRs) == 0 {
		st.TrustedProxyCIDRs = auth.DefaultTrustedProxyCIDRs()
	}
	return st, nil
}

func (s *Store) GetIngressSettings(ctx context.Context) (IngressSettings, error) {
	st, err := scanIngressSettings(s.pool.QueryRow(ctx, `SELECT `+ingressSelectCols+` FROM ingress_settings WHERE id = 1`))
	return st, mapPGError(err)
}

func (s *Store) UpdateIngressSettings(ctx context.Context, in IngressUpdateInput) (IngressSettings, error) {
	prev, err := s.GetIngressSettings(ctx)
	if err != nil {
		return prev, err
	}

	cfTokEnc := prev.CloudflareAPITokenEnc
	if in.UpdateCloudflareToken {
		cfTokEnc = in.CloudflareAPITokenEnc
	}
	customCert := prev.CustomCertPEM
	if in.UpdateCustomCert {
		customCert = in.CustomCertPEM
	}
	customKeyEnc := prev.CustomKeyPEMEnc
	if in.UpdateCustomKey {
		customKeyEnc = in.CustomKeyPEMEnc
	}

	aliases := in.AliasDomains
	if aliases == nil {
		aliases = []string{}
	}
	aliasJSON, err := json.Marshal(aliases)
	if err != nil {
		return prev, fmt.Errorf("marshal alias_domains: %w", err)
	}

	cidrs := in.TrustedProxyCIDRs
	if len(cidrs) == 0 {
		cidrs = auth.DefaultTrustedProxyCIDRs()
	}
	cidrJSON, err := json.Marshal(cidrs)
	if err != nil {
		return prev, fmt.Errorf("marshal trusted_proxy_cidrs: %w", err)
	}

	applyStatus := in.LastApplyStatus
	if applyStatus == "" {
		applyStatus = prev.LastApplyStatus
	}
	if applyStatus == "" {
		applyStatus = "idle"
	}
	lastAppliedAt := prev.LastAppliedAt
	if in.LastAppliedAt != nil {
		lastAppliedAt = in.LastAppliedAt
	}

	st, err := scanIngressSettings(s.pool.QueryRow(ctx, `
		UPDATE ingress_settings
		SET ingress_mode = $1,
		    domain = $2,
		    alias_domains = $3::jsonb,
		    tls_mode = $4,
		    acme_email = $5,
		    acme_staging = $6,
		    cloudflare_api_token_enc = $7,
		    custom_cert_pem = $8,
		    custom_key_pem_enc = $9,
		    force_https = $10,
		    hsts_enabled = $11,
		    block_direct_ip = $12,
		    trusted_proxy_cidrs = $13::jsonb,
		    sync_public_base_url = $14,
		    last_apply_status = $15,
		    last_apply_error = $16,
		    last_applied_at = $17,
		    updated_at = NOW()
		WHERE id = 1
		RETURNING `+ingressSelectCols,
		in.IngressMode, in.Domain, string(aliasJSON), in.TLSMode, in.ACMEEmail, in.ACMEStaging,
		cfTokEnc, customCert, customKeyEnc,
		in.ForceHTTPS, in.HSTSEnabled, in.BlockDirectIP, string(cidrJSON),
		in.SyncPublicBaseURL, applyStatus, in.LastApplyError, lastAppliedAt,
	))
	return st, mapPGError(err)
}

func (s *Store) RecordIngressApplyResult(ctx context.Context, status, errMsg string, appliedAt *time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE ingress_settings
		SET last_apply_status = $1,
		    last_apply_error = $2,
		    last_applied_at = COALESCE($3, last_applied_at),
		    updated_at = NOW()
		WHERE id = 1
	`, status, errMsg, appliedAt)
	return mapPGError(err)
}

// --- Security ACL & Restricted User Settings ---

const securityACLSelectCols = `
	ip_acl_enabled, web_allow_cidrs, tv_acl_mode, tv_allow_cidrs,
	probe_acl_mode, probe_allow_cidrs, allow_public_share,
	sub_user_enabled, sub_username, sub_password_hash, sub_role, sub_session_version, updated_at
`

func scanSecurityACLSettings(row pgx.Row) (SecurityACLSettings, error) {
	var st SecurityACLSettings
	var webRaw, tvRaw, probeRaw []byte
	err := row.Scan(
		&st.IPACLEnabled,
		&webRaw,
		&st.TVACLMode,
		&tvRaw,
		&st.ProbeACLMode,
		&probeRaw,
		&st.AllowPublicShare,
		&st.SubUserEnabled,
		&st.SubUsername,
		&st.SubPasswordHash,
		&st.SubRole,
		&st.SubSessionVersion,
		&st.UpdatedAt,
	)
	if err != nil {
		return st, err
	}
	if len(webRaw) > 0 {
		_ = json.Unmarshal(webRaw, &st.WebAllowCIDRs)
	}
	if st.WebAllowCIDRs == nil {
		st.WebAllowCIDRs = []string{}
	}
	if len(tvRaw) > 0 {
		_ = json.Unmarshal(tvRaw, &st.TVAllowCIDRs)
	}
	if st.TVAllowCIDRs == nil {
		st.TVAllowCIDRs = []string{}
	}
	if len(probeRaw) > 0 {
		_ = json.Unmarshal(probeRaw, &st.ProbeAllowCIDRs)
	}
	if st.ProbeAllowCIDRs == nil {
		st.ProbeAllowCIDRs = []string{}
	}
	if st.SubRole == "" {
		st.SubRole = auth.RoleReadOnly
	}
	if st.SubSessionVersion < 1 {
		st.SubSessionVersion = 1
	}
	return st, nil
}

func (s *Store) GetSecurityACLSettings(ctx context.Context) (SecurityACLSettings, error) {
	st, err := scanSecurityACLSettings(s.pool.QueryRow(ctx, `SELECT `+securityACLSelectCols+` FROM security_acl_settings WHERE id = 1`))
	return st, mapPGError(err)
}

func (s *Store) UpdateSecurityACLSettings(ctx context.Context, in SecurityACLUpdateInput) (SecurityACLSettings, error) {
	prev, err := s.GetSecurityACLSettings(ctx)
	if err != nil {
		return prev, err
	}

	pwHash := prev.SubPasswordHash
	if in.UpdateSubPassword {
		pwHash = in.SubPasswordHash
	}

	subVer := prev.SubSessionVersion
	if subVer < 1 {
		subVer = 1
	}
	if in.UpdateSubPassword ||
		in.SubUserEnabled != prev.SubUserEnabled ||
		in.SubUsername != prev.SubUsername ||
		in.SubRole != prev.SubRole {
		subVer++
	}

	webJSON, err := json.Marshal(nonNilStrings(in.WebAllowCIDRs))
	if err != nil {
		return prev, err
	}
	tvJSON, err := json.Marshal(nonNilStrings(in.TVAllowCIDRs))
	if err != nil {
		return prev, err
	}
	probeJSON, err := json.Marshal(nonNilStrings(in.ProbeAllowCIDRs))
	if err != nil {
		return prev, err
	}

	st, err := scanSecurityACLSettings(s.pool.QueryRow(ctx, `
		UPDATE security_acl_settings
		SET ip_acl_enabled = $1,
		    web_allow_cidrs = $2::jsonb,
		    tv_acl_mode = $3,
		    tv_allow_cidrs = $4::jsonb,
		    probe_acl_mode = $5,
		    probe_allow_cidrs = $6::jsonb,
		    allow_public_share = $7,
		    sub_user_enabled = $8,
		    sub_username = $9,
		    sub_password_hash = $10,
		    sub_role = $11,
		    sub_session_version = $12,
		    updated_at = NOW()
		WHERE id = 1
		RETURNING `+securityACLSelectCols,
		in.IPACLEnabled,
		string(webJSON),
		in.TVACLMode,
		string(tvJSON),
		in.ProbeACLMode,
		string(probeJSON),
		in.AllowPublicShare,
		in.SubUserEnabled,
		in.SubUsername,
		pwHash,
		in.SubRole,
		subVer,
	))
	return st, mapPGError(err)
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// --- TV Display Presets ---

type TVPresetInput struct {
	Slug      string
	Name      string
	Config    json.RawMessage
	IsDefault bool
}

func (s *Store) ListTVPresets(ctx context.Context) ([]TVPreset, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, slug, name, COALESCE(config, '{}'::jsonb), is_default, created_at, updated_at
		FROM tv_presets
		ORDER BY is_default DESC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TVPreset, 0)
	for rows.Next() {
		var p TVPreset
		var rawCfg []byte
		if err := rows.Scan(&p.ID, &p.Slug, &p.Name, &rawCfg, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		if len(rawCfg) == 0 {
			rawCfg = []byte("{}")
		}
		p.Config = json.RawMessage(rawCfg)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) CreateTVPreset(ctx context.Context, in TVPresetInput) (TVPreset, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TVPreset{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if in.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE tv_presets SET is_default = FALSE WHERE is_default = TRUE`); err != nil {
			return TVPreset{}, mapPGError(err)
		}
	}
	cfgBytes := in.Config
	if len(cfgBytes) == 0 {
		cfgBytes = json.RawMessage(`{}`)
	}

	var p TVPreset
	var rawCfg []byte
	id := newUUIDv7()
	err = tx.QueryRow(ctx, `
		INSERT INTO tv_presets (id, slug, name, config, is_default)
		VALUES ($1, $2, $3, $4::jsonb, $5)
		RETURNING id, slug, name, COALESCE(config, '{}'::jsonb), is_default, created_at, updated_at
	`, id, in.Slug, in.Name, []byte(cfgBytes), in.IsDefault).Scan(
		&p.ID, &p.Slug, &p.Name, &rawCfg, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return TVPreset{}, mapPGError(err)
	}
	p.Config = json.RawMessage(rawCfg)

	if err := tx.Commit(ctx); err != nil {
		return TVPreset{}, err
	}
	return p, nil
}

func (s *Store) UpdateTVPreset(ctx context.Context, id uuid.UUID, in TVPresetInput) (TVPreset, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return TVPreset{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if in.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE tv_presets SET is_default = FALSE WHERE is_default = TRUE AND id <> $1`, id); err != nil {
			return TVPreset{}, mapPGError(err)
		}
	}
	cfgBytes := in.Config
	if len(cfgBytes) == 0 {
		cfgBytes = json.RawMessage(`{}`)
	}

	var p TVPreset
	var rawCfg []byte
	err = tx.QueryRow(ctx, `
		UPDATE tv_presets
		SET slug = $2, name = $3, config = $4::jsonb, is_default = $5, updated_at = NOW()
		WHERE id = $1
		RETURNING id, slug, name, COALESCE(config, '{}'::jsonb), is_default, created_at, updated_at
	`, id, in.Slug, in.Name, []byte(cfgBytes), in.IsDefault).Scan(
		&p.ID, &p.Slug, &p.Name, &rawCfg, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		return TVPreset{}, mapPGError(err)
	}
	p.Config = json.RawMessage(rawCfg)

	if err := tx.Commit(ctx); err != nil {
		return TVPreset{}, err
	}
	return p, nil
}

func (s *Store) DeleteTVPreset(ctx context.Context, id uuid.UUID) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM tv_presets WHERE id = $1`, id)
	if err != nil {
		return mapPGError(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
