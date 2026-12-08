package ingress

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"smoker/internal/central/auth"
	"smoker/internal/central/db"
)

// Store abstracts persistence methods required by the ingress Manager.
type Store interface {
	GetIngressSettings(ctx context.Context) (db.IngressSettings, error)
	UpdateIngressSettings(ctx context.Context, in db.IngressUpdateInput) (db.IngressSettings, error)
	RecordIngressApplyResult(ctx context.Context, status, errMsg string, appliedAt *time.Time) error
}

// ACLStore is an optional persistence extension implemented by *db.Store so startup reconciliation
// also loads persisted network IP ACL rules into Caddy.
type ACLStore interface {
	GetSecurityACLSettings(ctx context.Context) (db.SecurityACLSettings, error)
}

// ACLPolicyFromSettings converts persisted DB ACL settings into a runtime auth.ACLPolicy.
func ACLPolicyFromSettings(st db.SecurityACLSettings) auth.ACLPolicy {
	return auth.ACLPolicy{
		IPACLEnabled:     st.IPACLEnabled,
		WebAllowCIDRs:    append([]string(nil), st.WebAllowCIDRs...),
		TVACLMode:        st.TVACLMode,
		TVAllowCIDRs:     append([]string(nil), st.TVAllowCIDRs...),
		ProbeACLMode:     st.ProbeACLMode,
		ProbeAllowCIDRs:  append([]string(nil), st.ProbeAllowCIDRs...),
		AllowPublicShare: st.AllowPublicShare,
	}
}

// Manager coordinates DB ingress settings, Caddy 2 live reconciliation, and runtime security sync.
type Manager struct {
	store              Store
	edge               EdgeClient
	aesKey             []byte
	publicPortsEnabled bool
	appPort            int
	localGatewayPort   int

	mu          sync.RWMutex
	cached      db.IngressSettings
	cachedACL   auth.ACLPolicy
	onSyncHooks []func(db.IngressSettings)
}

func NewManager(store Store, edge EdgeClient, aesKey []byte, publicPortsEnabled bool, appPort, localGatewayPort int) *Manager {
	if appPort <= 0 {
		appPort = 8080
	}
	if localGatewayPort <= 0 {
		localGatewayPort = 18080
	}
	return &Manager{
		store:              store,
		edge:               edge,
		aesKey:             aesKey,
		publicPortsEnabled: publicPortsEnabled,
		appPort:            appPort,
		localGatewayPort:   localGatewayPort,
		cached: db.IngressSettings{
			IngressMode:       "direct",
			TLSMode:           "off",
			ForceHTTPS:        true,
			BlockDirectIP:     true,
			SyncPublicBaseURL: true,
			TrustedProxyCIDRs: auth.DefaultTrustedProxyCIDRs(),
			AliasDomains:      []string{},
			LastApplyStatus:   "idle",
		},
		cachedACL: auth.DefaultACLPolicy(),
	}
}

func (m *Manager) OnSync(fn func(db.IngressSettings)) {
	if fn == nil {
		return
	}
	m.mu.Lock()
	m.onSyncHooks = append(m.onSyncHooks, fn)
	m.mu.Unlock()
}

func (m *Manager) PublicPortsEnabled() bool { return m.publicPortsEnabled }
func (m *Manager) AppPort() int             { return m.appPort }
func (m *Manager) LocalGatewayPort() int    { return m.localGatewayPort }
func (m *Manager) Edge() EdgeClient         { return m.edge }

func (m *Manager) Cached() db.IngressSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cached
}

func (m *Manager) CachedACL() auth.ACLPolicy {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cachedACL
}

func (m *Manager) SetCachedACL(acl auth.ACLPolicy) {
	m.mu.Lock()
	m.cachedACL = acl
	m.mu.Unlock()
}

func (m *Manager) setCachedAndNotify(st db.IngressSettings) {
	m.mu.Lock()
	m.cached = st
	hooks := make([]func(db.IngressSettings), len(m.onSyncHooks))
	copy(hooks, m.onSyncHooks)
	m.mu.Unlock()

	for _, fn := range hooks {
		fn(st)
	}
}

// EffectivePublicBaseURL computes the effective base URL with precedence:
// 1) Explicit override in system_settings.public_base_url
// 2) Embedded canonical domain (when sync_public_base_url is enabled and domain is configured)
// 3) ENV PUBLIC_BASE_URL fallback.
func EffectivePublicBaseURL(st db.IngressSettings, explicitOverride, envFallback string) string {
	if clean := strings.TrimRight(strings.TrimSpace(explicitOverride), "/"); clean != "" {
		return clean
	}
	if st.SyncPublicBaseURL && st.IngressMode != "direct" {
		if d := strings.ToLower(strings.TrimSpace(st.Domain)); d != "" {
			return "https://" + d
		}
	}
	return strings.TrimRight(strings.TrimSpace(envFallback), "/")
}

// EffectiveProbeWSURL returns the canonical public WSS endpoint for remote probes when a domain is configured.
func EffectiveProbeWSURL(st db.IngressSettings) string {
	if st.IngressMode == "direct" {
		return ""
	}
	d := strings.ToLower(strings.TrimSpace(st.Domain))
	if d == "" {
		return ""
	}
	return "wss://" + d + "/ws/probe"
}

// DecryptApplyPayload resolves encrypted credentials needed to build the live Caddy JSON configuration.
func (m *Manager) DecryptApplyPayload(st db.IngressSettings) (ApplyPayload, error) {
	payload := ApplyPayload{
		Settings: st,
		ACL:      m.CachedACL(),
	}
	if len(st.CloudflareAPITokenEnc) > 0 {
		if len(m.aesKey) == 0 {
			return payload, fmt.Errorf("encryption key unavailable for Cloudflare API token")
		}
		plain, err := auth.DecryptAESGCM(m.aesKey, st.CloudflareAPITokenEnc)
		if err != nil {
			return payload, fmt.Errorf("decrypt Cloudflare API token: %w", err)
		}
		payload.CloudflareAPIToken = strings.TrimSpace(string(plain))
	}
	if len(st.CustomKeyPEMEnc) > 0 {
		if len(m.aesKey) == 0 {
			return payload, fmt.Errorf("encryption key unavailable for custom private key")
		}
		plain, err := auth.DecryptAESGCM(m.aesKey, st.CustomKeyPEMEnc)
		if err != nil {
			return payload, fmt.Errorf("decrypt custom private key: %w", err)
		}
		payload.CustomKeyPEM = strings.TrimSpace(string(plain))
	}
	return payload, nil
}

// ReconcileOnce loads persisted ingress settings, syncs runtime security guards, and applies JSON config to Caddy.
func (m *Manager) ReconcileOnce(ctx context.Context) error {
	if m.store == nil {
		return nil
	}
	if aclStore, ok := m.store.(ACLStore); ok {
		if aclSt, err := aclStore.GetSecurityACLSettings(ctx); err == nil {
			m.SetCachedACL(ACLPolicyFromSettings(aclSt))
		}
	}
	st, err := m.store.GetIngressSettings(ctx)
	if err != nil {
		return err
	}
	m.setCachedAndNotify(st)

	if m.edge == nil {
		return nil
	}
	payload, err := m.DecryptApplyPayload(st)
	if err != nil {
		_ = m.store.RecordIngressApplyResult(ctx, "failed", err.Error(), nil)
		return err
	}
	cfg, err := BuildCaddyConfig(payload)
	if err != nil {
		_ = m.store.RecordIngressApplyResult(ctx, "failed", err.Error(), nil)
		return err
	}
	if err := m.edge.Apply(ctx, cfg); err != nil {
		_ = m.store.RecordIngressApplyResult(ctx, "failed", err.Error(), nil)
		return err
	}
	now := time.Now().UTC()
	_ = m.store.RecordIngressApplyResult(ctx, "applied", "", &now)
	st.LastApplyStatus = "applied"
	st.LastApplyError = ""
	st.LastAppliedAt = &now
	m.setCachedAndNotify(st)
	return nil
}

// StartStartupReconciler retries reconciling DB state into smoker-gateway with bounded exponential backoff + jitter
// so boot ordering between central and gateway never leaves stale config.
func (m *Manager) StartStartupReconciler(ctx context.Context) {
	if m.store == nil {
		return
	}
	if aclStore, ok := m.store.(ACLStore); ok {
		if aclSt, err := aclStore.GetSecurityACLSettings(ctx); err == nil {
			m.SetCachedACL(ACLPolicyFromSettings(aclSt))
		}
	}
	// Immediately load runtime guards (trusted CIDRs, WS allowed origins, effective URL) before gateway boots.
	if st, err := m.store.GetIngressSettings(ctx); err == nil {
		m.setCachedAndNotify(st)
	}
	if m.edge == nil {
		return
	}

	go func() {
		delay := time.Second
		for attempt := 1; attempt <= 10; attempt++ {
			select {
			case <-ctx.Done():
				return
			default:
			}
			err := m.ReconcileOnce(ctx)
			if err == nil {
				slog.Info("reconciled ingress config to embedded gateway", "attempt", attempt)
				return
			}
			slog.Warn("startup ingress reconcile pending gateway readiness", "attempt", attempt, "err", err)
			jitter := time.Duration(rand.IntN(500)) * time.Millisecond
			timer := time.NewTimer(delay + jitter)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			delay = min(delay*2, 20*time.Second)
		}
	}()
}

// ApplyACL atomically pushes updated L7 IP ACL rules to Caddy (preserving active domain/TLS settings)
// before updating cachedACL.
func (m *Manager) ApplyACL(ctx context.Context, nextACL auth.ACLPolicy) error {
	if m.edge != nil {
		st := m.Cached()
		if m.store != nil {
			if loaded, err := m.store.GetIngressSettings(ctx); err == nil {
				st = loaded
			}
		}
		payload, err := m.DecryptApplyPayload(st)
		if err != nil {
			return err
		}
		payload.ACL = nextACL
		cfg, err := BuildCaddyConfig(payload)
		if err != nil {
			return err
		}
		if err := m.edge.Apply(ctx, cfg); err != nil {
			return err
		}
	}
	m.SetCachedACL(nextACL)
	return nil
}

// ApplyAndPersist validates, atomically applies config to Caddy first (zero-downtime rollback if rejected),
// and persists the new ingress state to PostgreSQL.
func (m *Manager) ApplyAndPersist(ctx context.Context, next db.IngressSettings, in db.IngressUpdateInput) (db.IngressSettings, error) {
	if m.edge != nil {
		payload, err := m.DecryptApplyPayload(next)
		if err != nil {
			return next, err
		}
		cfg, err := BuildCaddyConfig(payload)
		if err != nil {
			return next, err
		}
		if err := m.edge.Apply(ctx, cfg); err != nil {
			return next, err
		}
		now := time.Now().UTC()
		in.LastApplyStatus = "applied"
		in.LastApplyError = ""
		in.LastAppliedAt = &now
	} else {
		now := time.Now().UTC()
		in.LastApplyStatus = "applied"
		in.LastApplyError = ""
		in.LastAppliedAt = &now
	}

	saved, err := m.store.UpdateIngressSettings(ctx, in)
	if err != nil {
		return saved, err
	}
	m.setCachedAndNotify(saved)
	return saved, nil
}
