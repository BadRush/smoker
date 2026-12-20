package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"smoker/internal/protocol"
)

var (
	ErrNotFound     = errors.New("resource not found")
	ErrConflict     = errors.New("resource conflict")
	ErrInvalidInput = errors.New("invalid input")
)

type ProbeInUseError struct {
	TargetNames []string
}

func (e *ProbeInUseError) Error() string {
	return fmt.Sprintf("probe is assigned to target(s): %s", strings.Join(e.TargetNames, ", "))
}

func (e *ProbeInUseError) Unwrap() error {
	return ErrConflict
}

type AdminUser struct {
	Username       string
	PasswordHash   string
	SessionVersion int
	UpdatedAt      time.Time
}

type Probe struct {
	ID                   uuid.UUID  `json:"id"`
	Name                 string     `json:"name"`
	LocationLabel        string     `json:"location_label"`
	ISPAsn               string     `json:"isp_asn"`
	IsLocal              bool       `json:"is_local"`
	Status               string     `json:"status"`
	PendingBacklogCount  int64      `json:"pending_backlog_count"`
	ClockOffsetMs        float64    `json:"clock_offset_ms"`
	LastSeenAt           *time.Time `json:"last_seen_at"`
	AgentVersion         string     `json:"agent_version"`
	IPAddress            string     `json:"ip_address"`
	PeerIP               string     `json:"peer_ip"`
	AssignedTargetCount  int        `json:"assigned_target_count"`
	MonitoredTargetCount int        `json:"monitored_target_count"`
	CreatedAt            time.Time  `json:"created_at"`
}

type TargetGroup struct {
	ID                uuid.UUID   `json:"id"`
	Name              string      `json:"name"`
	ParentID          *uuid.UUID  `json:"parent_id"`
	Description       string      `json:"description"`
	SortOrder         int         `json:"sort_order"`
	DefaultChannelIDs []uuid.UUID `json:"default_channel_ids"`
	CreatedAt         time.Time   `json:"created_at"`
}

type Target struct {
	ID                    uuid.UUID      `json:"id"`
	GroupID               *uuid.UUID     `json:"group_id"`
	Name                  string         `json:"name"`
	Host                  string         `json:"host"`
	ProbeType             string         `json:"probe_type"`
	PortOrPath            string         `json:"port_or_path"`
	IntervalSec           int            `json:"interval_sec"`
	TimeoutMs             int            `json:"timeout_ms"`
	Enabled               bool           `json:"enabled"`
	AlertsEnabled         bool           `json:"alerts_enabled"`
	AutoMTROnLoss         bool           `json:"auto_mtr_on_loss"`
	MTRLossThreshold      int            `json:"mtr_loss_threshold"`
	AssignAllProbes       bool           `json:"assign_all_probes"`
	ProbeIDs              []uuid.UUID    `json:"probe_ids"`
	PinnedOnTV            bool           `json:"pinned_on_tv"`
	LatencyWarnMs         int            `json:"latency_warn_ms"`
	ProbeLatencyOverrides map[string]int `json:"probe_latency_overrides"`
	MutedUntil            *time.Time     `json:"muted_until"`
	CreatedAt             time.Time      `json:"created_at"`
	UpdatedAt             time.Time      `json:"updated_at"`
}

type AlertRule struct {
	ID              uuid.UUID   `json:"id"`
	Name            string      `json:"name"`
	TargetID        *uuid.UUID  `json:"target_id"`
	GroupID         *uuid.UUID  `json:"group_id"`
	Metric          string      `json:"metric"`
	ThresholdValue  float64     `json:"threshold_value"`
	DurationSec     int         `json:"duration_sec"`
	QuorumMinProbes int         `json:"quorum_min_probes"`
	CooldownSec     int         `json:"cooldown_sec"`
	ConfirmSec      int         `json:"confirm_sec"`
	RecoverSec      int         `json:"recover_sec"`
	ChannelIDs      []uuid.UUID `json:"channel_ids"`
	Enabled         bool        `json:"enabled"`
	CreatedAt       time.Time   `json:"created_at"`
}

type AlertChannel struct {
	ID              uuid.UUID `json:"id"`
	Type            string    `json:"type"`
	Name            string    `json:"name"`
	ConfigEncrypted []byte    `json:"-"`
	ConfigHint      string    `json:"config_hint"`
	SeverityFilter  string    `json:"severity_filter"`
	Enabled         bool      `json:"enabled"`
	CreatedAt       time.Time `json:"created_at"`
}

type NotificationRoute struct {
	ID               uuid.UUID  `json:"id"`
	ScopeType        string     `json:"scope_type"` // "target" | "group" | "default"
	TargetID         *uuid.UUID `json:"target_id"`
	GroupID          *uuid.UUID `json:"group_id"`
	ChannelID        uuid.UUID  `json:"channel_id"`
	TelegramThreadID *int64     `json:"telegram_thread_id"`
	TopicLabel       string     `json:"topic_label"`
	SeverityFilter   string     `json:"severity_filter"` // "inherit" | "all" | "critical"
	Enabled          bool       `json:"enabled"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type NotificationRouteInput struct {
	ScopeType        string
	TargetID         *uuid.UUID
	GroupID          *uuid.UUID
	ChannelID        uuid.UUID
	TelegramThreadID *int64
	TopicLabel       string
	SeverityFilter   string
	Enabled          bool
}

type Incident struct {
	ID                 uuid.UUID        `json:"id"`
	RuleID             uuid.UUID        `json:"rule_id"`
	RuleName           string           `json:"rule_name"`
	TargetID           *uuid.UUID       `json:"target_id"`
	TargetName         string           `json:"target_name"`
	Status             string           `json:"status"`
	Severity           string           `json:"severity"`
	AffectedProbes     []string         `json:"affected_probes"`
	PeakValue          float64          `json:"peak_value"`
	StartedAt          time.Time        `json:"started_at"`
	ResolvedAt         *time.Time       `json:"resolved_at"`
	LastNotifiedAt     *time.Time       `json:"-"`
	NotifiedSeverity   string           `json:"-"`
	TelegramMessageIDs map[string]int64 `json:"-"`
	AcknowledgedAt     *time.Time       `json:"acknowledged_at"`
	AcknowledgedBy     string           `json:"acknowledged_by"`
	Summary            string           `json:"summary"`
}

type MTRSnapshot struct {
	ID            uuid.UUID         `json:"id"`
	ProbeID       uuid.UUID         `json:"probe_id"`
	ProbeName     string            `json:"probe_name"`
	TargetID      uuid.UUID         `json:"target_id"`
	CapturedAt    time.Time         `json:"captured_at"`
	TriggerReason string            `json:"trigger_reason"`
	Hops          []protocol.MTRHop `json:"hops"`
}

type SystemSettings struct {
	RawRetentionDays         int       `json:"raw_retention_days"`
	AggRetentionDays         int       `json:"agg_retention_days"`
	DefaultQuorumMin         int       `json:"default_quorum_min"`
	BrandName                string    `json:"brand_name"`
	AlertingEnabled          bool      `json:"alerting_enabled"`
	PublicBaseURL            string    `json:"public_base_url"`
	AlertTimezone             string    `json:"alert_timezone"`
	AlertLinkMode             string    `json:"alert_link_mode"`
	ShareLinkTTLHours         int       `json:"share_link_ttl_hours"`
	DefaultConfirmCriticalSec int       `json:"default_confirm_critical_sec"`
	DefaultConfirmWarnSec    int       `json:"default_confirm_warn_sec"`
	DefaultRecoverSec        int       `json:"default_recover_sec"`
	NocTVAllowUnauth         *bool     `json:"-"`
	NocTVKioskTokenEnc       []byte    `json:"-"`
	UpdatedAt                time.Time `json:"updated_at"`
}

type SettingsUpdateInput struct {
	RawRetentionDays          *int
	AggRetentionDays          *int
	DefaultQuorumMin          *int
	BrandName                 *string
	AlertingEnabled           *bool
	PublicBaseURL             *string
	AlertTimezone             *string
	AlertLinkMode             *string
	ShareLinkTTLHours         *int
	DefaultConfirmCriticalSec *int
	DefaultConfirmWarnSec     *int
	DefaultRecoverSec         *int
	NocTVAllowUnauth          *bool
	// UpdateTVKioskToken indicates whether NocTVKioskTokenEnc should be persisted:
	// when true and NocTVKioskTokenEnc is empty slice []byte{}, explicitly clears token (disables kiosk lock);
	// when true and non-empty, stores encrypted override.
	UpdateTVKioskToken bool
	NocTVKioskTokenEnc []byte
}

type IngressSettings struct {
	IngressMode           string     `json:"ingress_mode"`
	Domain                string     `json:"domain"`
	AliasDomains          []string   `json:"alias_domains"`
	TLSMode               string     `json:"tls_mode"`
	ACMEEmail             string     `json:"acme_email"`
	ACMEStaging           bool       `json:"acme_staging"`
	CloudflareAPITokenEnc []byte     `json:"-"`
	CustomCertPEM         string     `json:"-"`
	CustomKeyPEMEnc       []byte     `json:"-"`
	ForceHTTPS            bool       `json:"force_https"`
	HSTSEnabled           bool       `json:"hsts_enabled"`
	BlockDirectIP         bool       `json:"block_direct_ip"`
	TrustedProxyCIDRs     []string   `json:"trusted_proxy_cidrs"`
	SyncPublicBaseURL     bool       `json:"sync_public_base_url"`
	LastApplyStatus       string     `json:"last_apply_status"`
	LastApplyError        string     `json:"last_apply_error"`
	LastAppliedAt         *time.Time `json:"last_applied_at,omitempty"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

type IngressUpdateInput struct {
	IngressMode             string
	Domain                  string
	AliasDomains            []string
	TLSMode                 string
	ACMEEmail               string
	ACMEStaging             bool
	UpdateCloudflareToken   bool
	CloudflareAPITokenEnc   []byte
	UpdateCustomCert        bool
	CustomCertPEM           string
	UpdateCustomKey         bool
	CustomKeyPEMEnc         []byte
	ForceHTTPS              bool
	HSTSEnabled             bool
	BlockDirectIP           bool
	TrustedProxyCIDRs       []string
	SyncPublicBaseURL       bool
	LastApplyStatus         string
	LastApplyError          string
	LastAppliedAt           *time.Time
}

type SecurityACLSettings struct {
	IPACLEnabled      bool      `json:"ip_acl_enabled"`
	WebAllowCIDRs     []string  `json:"web_allow_cidrs"`
	TVACLMode         string    `json:"tv_acl_mode"`
	TVAllowCIDRs      []string  `json:"tv_allow_cidrs"`
	ProbeACLMode      string    `json:"probe_acl_mode"`
	ProbeAllowCIDRs   []string  `json:"probe_allow_cidrs"`
	AllowPublicShare  bool      `json:"allow_public_share"`
	SubUserEnabled    bool      `json:"sub_user_enabled"`
	SubUsername       string    `json:"sub_username"`
	SubPasswordHash   string    `json:"-"`
	SubRole           string    `json:"sub_role"`
	SubSessionVersion int       `json:"-"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type SecurityACLUpdateInput struct {
	IPACLEnabled      bool
	WebAllowCIDRs     []string
	TVACLMode         string
	TVAllowCIDRs      []string
	ProbeACLMode      string
	ProbeAllowCIDRs   []string
	AllowPublicShare  bool
	SubUserEnabled    bool
	SubUsername       string
	SubRole           string
	UpdateSubPassword bool
	SubPasswordHash   string
}

type DeleteChannelResult struct {
	Deleted             bool     `json:"deleted"`
	UpdatedGroupCount   int      `json:"updated_group_count"`
	UpdatedRuleCount    int      `json:"updated_rule_count"`
	AffectedRoutesCount int      `json:"affected_routes_count"`
	DisabledRuleNames   []string `json:"disabled_rule_names"`
}

type TVPreset struct {
	ID        uuid.UUID       `json:"id"`
	Slug      string          `json:"slug"`
	Name      string          `json:"name"`
	Config    json.RawMessage `json:"config"`
	IsDefault bool            `json:"is_default"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

type ProbeSeries struct {
	ProbeID       uuid.UUID  `json:"probe_id"`
	ProbeName     string     `json:"probe_name"`
	LocationLabel string     `json:"location_label"`
	BaselineMs    *float64   `json:"baseline_ms,omitempty"`
	WarnMs        *float64   `json:"warn_ms,omitempty"`
	Timestamps    []int64    `json:"timestamps"`
	MinMs         []*float64 `json:"min_ms"`
	P25Ms         []*float64 `json:"p25_ms"`
	P50Ms         []*float64 `json:"p50_ms"`
	P75Ms         []*float64 `json:"p75_ms"`
	P95Ms         []*float64 `json:"p95_ms"`
	MaxMs         []*float64 `json:"max_ms"`
	JitterMs      []*float64 `json:"jitter_ms"`
	LossPct       []float64  `json:"loss_pct"`
}

type TargetSeriesResponse struct {
	Target    Target        `json:"target"`
	Range     string        `json:"range"`
	BucketSec int           `json:"bucket_sec"`
	FromUnix  *int64        `json:"from_unix,omitempty"`
	ToUnix    *int64        `json:"to_unix,omitempty"`
	Series    []ProbeSeries `json:"series"`
}

type BatchSeriesResponse struct {
	Range     string                   `json:"range"`
	BucketSec int                      `json:"bucket_sec"`
	FromUnix  *int64                   `json:"from_unix,omitempty"`
	ToUnix    *int64                   `json:"to_unix,omitempty"`
	Targets   map[string][]ProbeSeries `json:"targets"`
}
