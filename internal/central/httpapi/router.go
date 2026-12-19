package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"smoker/internal/central/alerts"
	"smoker/internal/central/auth"
	"smoker/internal/central/cache"
	"smoker/internal/central/config"
	"smoker/internal/central/db"
	"smoker/internal/central/ha"
	"smoker/internal/central/ingest"
	"smoker/internal/central/ingress"
	"smoker/internal/protocol"
)

type Store interface {
	Ping(ctx context.Context) error
	GetAdminByUsername(ctx context.Context, username string) (db.AdminUser, error)
	UpdateAdminPassword(ctx context.Context, username, newHash string) error

	ListProbes(ctx context.Context) ([]db.Probe, error)
	CreateProbe(ctx context.Context, name, locationLabel, ispASN, tokenHash string) (db.Probe, error)
	UpdateProbe(ctx context.Context, id uuid.UUID, name, locationLabel, ispASN string) (db.Probe, error)
	RotateProbeToken(ctx context.Context, id uuid.UUID, tokenHash string) (db.Probe, error)
	DeleteProbe(ctx context.Context, id uuid.UUID) error

	ListGroups(ctx context.Context) ([]db.TargetGroup, error)
	CreateGroup(ctx context.Context, name string, parentID *uuid.UUID, desc string, sortOrder int, defaultChannelIDs []uuid.UUID) (db.TargetGroup, error)
	UpdateGroup(ctx context.Context, id uuid.UUID, name string, parentID *uuid.UUID, desc string, sortOrder int, defaultChannelIDs []uuid.UUID) (db.TargetGroup, error)
	DeleteGroup(ctx context.Context, id uuid.UUID) error
	DeleteGroupWithReassign(ctx context.Context, id uuid.UUID, reassignTo *uuid.UUID) error
	SetGroupTargets(ctx context.Context, groupID uuid.UUID, targetIDs []uuid.UUID) (int64, error)
	SetGroupMute(ctx context.Context, groupID uuid.UUID, mutedUntil *time.Time) (int64, error)
	SetGroupAlertingEnabled(ctx context.Context, groupID uuid.UUID, enabled bool) (int64, error)

	ListTargets(ctx context.Context) ([]db.Target, error)
	GetTarget(ctx context.Context, id uuid.UUID) (db.Target, error)
	CreateTarget(ctx context.Context, in db.TargetInput) (db.Target, error)
	UpdateTarget(ctx context.Context, id uuid.UUID, in db.TargetInput) (db.Target, error)
	SetTargetMute(ctx context.Context, id uuid.UUID, mutedUntil *time.Time) (db.Target, error)
	DeleteTarget(ctx context.Context, id uuid.UUID) error
	SeedPublicMonitors(ctx context.Context, onlyIfEmpty bool) (db.SeedResult, error)

	QueryTargetSeries(ctx context.Context, targetID uuid.UUID, rangeKey string) (db.TargetSeriesResponse, error)
	QueryTargetSeriesWindow(ctx context.Context, targetID uuid.UUID, win db.SeriesWindow) (db.TargetSeriesResponse, error)
	QueryBatchTargetSeries(ctx context.Context, targetIDs []uuid.UUID, rangeKey string) (db.BatchSeriesResponse, error)
	QueryBatchTargetSeriesWindow(ctx context.Context, targetIDs []uuid.UUID, win db.SeriesWindow) (db.BatchSeriesResponse, error)
	ListMTRSnapshots(ctx context.Context, targetID uuid.UUID, limit int) ([]db.MTRSnapshot, error)

	ListAlertRules(ctx context.Context) ([]db.AlertRule, error)
	CreateAlertRule(ctx context.Context, in db.AlertRuleInput) (db.AlertRule, error)
	UpdateAlertRule(ctx context.Context, id uuid.UUID, in db.AlertRuleInput) (db.AlertRule, error)
	DeleteAlertRule(ctx context.Context, id uuid.UUID) error

	ListAlertChannels(ctx context.Context) ([]db.AlertChannel, error)
	GetAlertChannel(ctx context.Context, id uuid.UUID) (db.AlertChannel, error)
	CreateAlertChannel(ctx context.Context, typ, name string, enc []byte, hint, severityFilter string, enabled bool) (db.AlertChannel, error)
	UpdateAlertChannel(ctx context.Context, id uuid.UUID, name string, enc []byte, hint, severityFilter string, enabled bool) (db.AlertChannel, error)
	DeleteAlertChannel(ctx context.Context, id uuid.UUID) (db.DeleteChannelResult, error)

	ListNotificationRoutes(ctx context.Context) ([]db.NotificationRoute, error)
	GetNotificationRoute(ctx context.Context, id uuid.UUID) (db.NotificationRoute, error)
	CreateNotificationRoute(ctx context.Context, in db.NotificationRouteInput) (db.NotificationRoute, error)
	UpdateNotificationRoute(ctx context.Context, id uuid.UUID, in db.NotificationRouteInput) (db.NotificationRoute, error)
	DeleteNotificationRoute(ctx context.Context, id uuid.UUID) error

	ListIncidents(ctx context.Context, limit int) ([]db.Incident, error)
	AcknowledgeIncident(ctx context.Context, id uuid.UUID, ackBy string, now time.Time) (db.Incident, error)
	CloseIncidentByID(ctx context.Context, id uuid.UUID, closedBy string, now time.Time) (db.Incident, error)
	ClearIncidents(ctx context.Context, includeOpen bool) (int64, error)
	CountOpenIncidents(ctx context.Context) (int, error)

	GetSettings(ctx context.Context) (db.SystemSettings, error)
	SetAlertingEnabled(ctx context.Context, enabled bool) (db.SystemSettings, error)
	UpdateSettings(ctx context.Context, in db.SettingsUpdateInput) (db.SystemSettings, error)
	UpdateSettingsAndRetention(ctx context.Context, rawDays, aggDays, defaultQuorum int, brandName string, alertingEnabled *bool) (db.SystemSettings, error)

	ListTVPresets(ctx context.Context) ([]db.TVPreset, error)
	CreateTVPreset(ctx context.Context, in db.TVPresetInput) (db.TVPreset, error)
	UpdateTVPreset(ctx context.Context, id uuid.UUID, in db.TVPresetInput) (db.TVPreset, error)
	DeleteTVPreset(ctx context.Context, id uuid.UUID) error
}

type HubController interface {
	HandleProbeWS(w http.ResponseWriter, r *http.Request)
	HandleLiveWS(w http.ResponseWriter, r *http.Request)
	SyncAllProbes(ctx context.Context)
	UpdateProbeMeta(probe db.Probe)
	SendRunMTR(ctx context.Context, target db.Target, optionalProbeID *uuid.UUID) ([]string, error)
	BroadcastUI(channel string, event protocol.LiveEvent)
}

type TVSecurityUpdater interface {
	SetNocTVAllowUnauth(allow bool)
	SetNocTVKioskToken(token string)
}

type HubSessionUpdater interface {
	SetSessionValidator(fn func(auth.Claims) bool)
}

// SecurityACLStore is implemented by *db.Store for network IP ACL persistence and secondary user sessions.
type SecurityACLStore interface {
	GetAdminConfig(ctx context.Context) (db.AdminUser, error)
	GetSecurityACLSettings(ctx context.Context) (db.SecurityACLSettings, error)
	UpdateSecurityACLSettings(ctx context.Context, in db.SecurityACLUpdateInput) (db.SecurityACLSettings, error)
}

type IncidentStateClearer interface {
	ClearIncidentState(ruleID uuid.UUID, targetID *uuid.UUID)
}

type Dependencies struct {
	Config         config.CentralConfig
	Store          Store
	Cache          *ingest.RollingCache
	SeriesCache    *cache.Service
	Hub            HubController
	Notifier       *alerts.Notifier
	IncidentState  IncidentStateClearer
	Ingress        *ingress.Manager
	TrustedProxies *auth.TrustedProxyMatcher
	ACLEvaluator   *auth.ACLEvaluator
	HARole         ha.RoleProvider
	AESKey         []byte
}

type runtimeSessionState struct {
	adminUsername string
	adminVersion  int
	subEnabled    bool
	subUsername   string
	subRole       string
	subVersion    int
}

type Server struct {
	cfg              config.CentralConfig
	store            Store
	cache            *ingest.RollingCache
	seriesCache      *cache.Service
	hub              HubController
	notifier         *alerts.Notifier
	incidentState    IncidentStateClearer
	ingress          *ingress.Manager
	trustedProxies   *auth.TrustedProxyMatcher
	acl              *auth.ACLEvaluator
	haRole           ha.RoleProvider
	aesKey           []byte
	startedAt        time.Time
	limiter          *auth.LoginRateLimiter
	preflightLimiter *auth.LoginRateLimiter
	domainIdem       *domainIdempotencyCache
	tvMu             sync.RWMutex
	tvAllowUnauth    bool
	tvKioskToken     string
	sessionMu        sync.RWMutex
	sessionState     runtimeSessionState
}

func NewRouter(deps Dependencies) http.Handler {
	_, handler := NewServer(deps)
	return handler
}

func NewServer(deps Dependencies) (*Server, http.Handler) {
	trusted := deps.TrustedProxies
	if trusted == nil {
		trusted = auth.DefaultTrustedProxyMatcher()
	}
	aclEval := deps.ACLEvaluator
	if aclEval == nil {
		aclEval = auth.NewACLEvaluator()
	}
	loginLimiter := auth.NewLoginRateLimiter(12, time.Minute)
	loginLimiter.SetTrustedProxies(trusted)
	preflightLimiter := auth.NewLoginRateLimiter(10, time.Minute)
	preflightLimiter.SetTrustedProxies(trusted)

	seriesCache := deps.SeriesCache
	if seriesCache == nil {
		seriesCache = cache.NewService(cache.NewMemoryCache(256, 32<<20))
	}

	s := &Server{
		cfg:              deps.Config,
		store:            deps.Store,
		cache:            deps.Cache,
		seriesCache:      seriesCache,
		hub:              deps.Hub,
		notifier:         deps.Notifier,
		incidentState:    deps.IncidentState,
		ingress:          deps.Ingress,
		trustedProxies:   trusted,
		acl:              aclEval,
		haRole:           deps.HARole,
		aesKey:           deps.AESKey,
		startedAt:        time.Now().UTC(),
		limiter:          loginLimiter,
		preflightLimiter: preflightLimiter,
		domainIdem:       newDomainIdempotencyCache(),
		tvAllowUnauth:    deps.Config.NocTVAllowUnauth,
		tvKioskToken:     strings.TrimSpace(deps.Config.NocTVKioskToken),
		sessionState: runtimeSessionState{
			adminVersion: 1,
			subRole:      auth.RoleReadOnly,
			subVersion:   1,
		},
	}
	s.ReloadRuntimeState(context.Background())
	if u, ok := s.hub.(HubSessionUpdater); ok && u != nil {
		u.SetSessionValidator(s.ValidateSessionClaims)
	}

	r := chi.NewRouter()
	r.Use(requestIDMiddleware)
	r.Use(structuredLogMiddleware)
	r.Use(middleware.Recoverer)
	r.Use(s.ipACLMiddleware)
	r.Use(s.csrfMutationMiddleware)

	// Health (Container Liveness) & Readiness (LB / HA Active Primary Gate)
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status": "ok",
			"role":   s.currentHARole(),
		})
	})
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if !s.isPrimary() {
			w.Header().Set("Retry-After", "5")
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"status": "standby",
				"role":   ha.RoleStandby,
			})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.store.Ping(ctx); err != nil {
			writeProblem(w, r, http.StatusServiceUnavailable, "not_ready", "Database readiness check failed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status": "ready",
			"role":   s.currentHARole(),
		})
	})

	// WebSocket Ingress (Probe WS uses token auth, Live WS uses session cookie; blocked while HA Standby)
	if s.hub != nil {
		r.Group(func(ws chi.Router) {
			ws.Use(s.standbyGuardMiddleware)
			ws.Get("/ws/probe", s.hub.HandleProbeWS)
			ws.Get("/ws/live", s.hub.HandleLiveWS)
		})
	}

	// Public Auth, TV Kiosk, Isolated Read-Only Share & Protected API Routes (gzip compressed for JSON)
	r.Group(func(api chi.Router) {
		api.Use(s.standbyGuardMiddleware)
		api.Use(middleware.Compress(5, "application/json", "application/problem+json"))

		api.Post("/api/auth/login", s.handleLogin)
		api.Post("/api/auth/logout", s.handleLogout)
		api.Get("/api/tv/matrix", s.handleGetTVMatrix)
		api.Get("/api/tv/series", s.handleGetTVSeries)
		api.Get("/api/tv/presets", s.handleListTVPresets)
		api.Get("/api/tv/targets/{id}/mtr", s.handleListTVTargetMTR)
		api.Post("/api/tv/targets/{id}/mtr/run", s.handleTriggerTVTargetMTR)
		api.Get("/api/share/series", s.handleGetShareSeries)
		api.Get("/api/share/mtr", s.handleListShareMTR)

		// Protected API Routes (Authenticated Sessions with Role-Based Access Control)
		api.Group(func(pr chi.Router) {
			pr.Use(s.requireAuth)

			// All authenticated roles (admin, operator, readonly)
			pr.Get("/api/auth/me", s.handleMe)
			pr.Get("/api/matrix", s.handleGetMatrix)
			pr.Get("/api/probes", s.handleListProbes)
			pr.Get("/api/groups", s.handleListGroups)
			pr.Get("/api/targets", s.handleListTargets)
			pr.Get("/api/targets/{id}", s.handleGetTarget)
			pr.Get("/api/targets/{id}/series", s.handleGetTargetSeries)
			pr.Get("/api/targets/{id}/mtr", s.handleListTargetMTR)
			pr.Get("/api/alerts/rules", s.handleListAlertRules)
			pr.Get("/api/alerts/channels", s.handleListAlertChannels)
			pr.Get("/api/alerts/routes", s.handleListNotificationRoutes)
			pr.Get("/api/alerts/incidents", s.handleListIncidents)

			// Operational Target & Alert Management (admin + operator; 403 for readonly)
			pr.Group(func(or chi.Router) {
				or.Use(s.requireOperatorOrAdmin)

				or.Post("/api/targets", s.handleCreateTarget)
				or.Put("/api/targets/{id}", s.handleUpdateTarget)
				or.Delete("/api/targets/{id}", s.handleDeleteTarget)
				or.Post("/api/targets/{id}/mute", s.handleMuteTarget)
				or.Post("/api/targets/{id}/mtr/run", s.handleTriggerTargetMTR)
				or.Post("/api/targets/{id}/share-link", s.handleCreateTargetShareLink)

				or.Post("/api/groups/{id}/mute", s.handleMuteGroup)

				or.Post("/api/alerts/rules", s.handleCreateAlertRule)
				or.Put("/api/alerts/rules/{id}", s.handleUpdateAlertRule)
				or.Delete("/api/alerts/rules/{id}", s.handleDeleteAlertRule)

				or.Post("/api/alerts/incidents/{id}/ack", s.handleAcknowledgeIncident)
				or.Post("/api/alerts/incidents/{id}/acknowledge", s.handleAcknowledgeIncident)
				or.Post("/api/alerts/incidents/{id}/close", s.handleCloseIncident)
				or.Post("/api/alerts/incidents/{id}/resolve", s.handleCloseIncident)
			})

			// System Administration, Probes, Channels & Security Settings (admin only)
			pr.Group(func(ar chi.Router) {
				ar.Use(s.requireAdmin)

				ar.Put("/api/auth/password", s.handleUpdatePassword)
				ar.Get("/api/cluster/status", s.handleGetClusterStatus)

				ar.Post("/api/tv/presets", s.handleCreateTVPreset)
				ar.Put("/api/tv/presets/{id}", s.handleUpdateTVPreset)
				ar.Delete("/api/tv/presets/{id}", s.handleDeleteTVPreset)

				ar.Post("/api/probes", s.handleCreateProbe)
				ar.Put("/api/probes/{id}", s.handleUpdateProbe)
				ar.Delete("/api/probes/{id}", s.handleDeleteProbe)
				ar.Post("/api/probes/{id}/rotate-token", s.handleRotateProbeToken)

				ar.Post("/api/groups", s.handleCreateGroup)
				ar.Put("/api/groups/{id}", s.handleUpdateGroup)
				ar.Delete("/api/groups/{id}", s.handleDeleteGroup)
				ar.Put("/api/groups/{id}/targets", s.handleSetGroupTargets)
				ar.Put("/api/groups/{id}/alerting", s.handleSetGroupAlerting)

				ar.Post("/api/targets/presets", s.handleSeedPresets)
				ar.Post("/api/targets/{id}/simulate", s.handleSimulateTarget)

				ar.Post("/api/alerts/channels", s.handleCreateAlertChannel)
				ar.Put("/api/alerts/channels/{id}", s.handleUpdateAlertChannel)
				ar.Delete("/api/alerts/channels/{id}", s.handleDeleteAlertChannel)
				ar.Post("/api/alerts/channels/{id}/test", s.handleTestAlertChannel)

				ar.Post("/api/alerts/routes", s.handleCreateNotificationRoute)
				ar.Put("/api/alerts/routes/{id}", s.handleUpdateNotificationRoute)
				ar.Delete("/api/alerts/routes/{id}", s.handleDeleteNotificationRoute)
				ar.Post("/api/alerts/routes/{id}/test", s.handleTestNotificationRoute)

				ar.Put("/api/alerts/status", s.handleSetAlertingStatus)
				ar.Delete("/api/alerts/incidents", s.handleClearIncidents)

				ar.Get("/api/settings", s.handleGetSettings)
				ar.Put("/api/settings", s.handleUpdateSettings)
				ar.Get("/api/settings/domain", s.handleGetDomainSettings)
				ar.Put("/api/settings/domain", s.handleUpdateDomainSettings)
				ar.Post("/api/settings/domain/preflight", s.handleDomainPreflight)
				ar.Get("/api/settings/domain/proxy-snippet", s.handleGetDomainProxySnippet)
				ar.Get("/api/settings/domain/internal-ca.crt", s.handleDownloadInternalCA)
				ar.Get("/api/settings/acl", s.handleGetACLSettings)
				ar.Put("/api/settings/acl", s.handleUpdateACLSettings)
			})
		})
	})

	return s, r
}

// ReloadRuntimeState refreshes in-memory TV security, session versions, and IP ACL policy from PostgreSQL
// (called on startup and whenever an HA standby node promotes to primary).
func (s *Server) ReloadRuntimeState(ctx context.Context) {
	if s.store == nil {
		return
	}
	if st, err := s.store.GetSettings(ctx); err == nil {
		s.syncRuntimeTVSecurityFromSettings(st)
	}
	if aclStore, ok := s.store.(SecurityACLStore); ok {
		if adminCfg, err := aclStore.GetAdminConfig(ctx); err == nil {
			s.syncRuntimeAdminSession(adminCfg)
		}
		if aclSt, err := aclStore.GetSecurityACLSettings(ctx); err == nil {
			s.syncRuntimeACLAndSession(aclSt)
		}
	}
}

func (s *Server) isPrimary() bool {
	if s.haRole == nil {
		return true
	}
	return s.haRole.IsPrimary()
}

func (s *Server) currentHARole() string {
	if s.haRole == nil {
		return ha.RolePrimary
	}
	return s.haRole.Role()
}

func (s *Server) standbyGuardMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isPrimary() {
			w.Header().Set("Retry-After", "5")
			writeProblem(w, r, http.StatusServiceUnavailable, "standby_node", "Node is running in HA standby mode; route traffic to the active primary")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type ctxKey string

const requestIDKey ctxKey = "req_id"

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := r.Header.Get("X-Request-Id")
		if reqID == "" {
			reqID = uuid.NewString()
		}
		w.Header().Set("X-Request-Id", reqID)
		ctx := context.WithValue(r.Context(), requestIDKey, reqID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func requestIDFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(requestIDKey).(string)
	return v
}

func structuredLogMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/ws/probe" || r.URL.Path == "/ws/live" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		slog.Info("http request",
			"request_id", requestIDFromCtx(r.Context()),
			"method", r.Method,
			"path", r.URL.Path,
			"status", ww.Status(),
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

func (s *Server) syncRuntimeAdminSession(adminCfg db.AdminUser) {
	ver := adminCfg.SessionVersion
	if ver < 1 {
		ver = 1
	}
	s.sessionMu.Lock()
	s.sessionState.adminUsername = strings.TrimSpace(adminCfg.Username)
	s.sessionState.adminVersion = ver
	s.sessionMu.Unlock()
}

func (s *Server) bumpRuntimeAdminSession() int {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if s.sessionState.adminVersion < 1 {
		s.sessionState.adminVersion = 1
	}
	s.sessionState.adminVersion++
	return s.sessionState.adminVersion
}

func (s *Server) syncRuntimeACLAndSession(st db.SecurityACLSettings) {
	if s.acl != nil {
		if err := s.acl.SetPolicy(ingress.ACLPolicyFromSettings(st)); err != nil {
			slog.Warn("invalid persisted ACL policy ignored", "err", err)
		}
	}
	role := auth.NormalizeRole(st.SubRole)
	if role == "" || role == auth.RoleAdmin {
		role = auth.RoleReadOnly
	}
	ver := st.SubSessionVersion
	if ver < 1 {
		ver = 1
	}
	s.sessionMu.Lock()
	s.sessionState.subEnabled = st.SubUserEnabled
	s.sessionState.subUsername = strings.TrimSpace(st.SubUsername)
	s.sessionState.subRole = role
	s.sessionState.subVersion = ver
	s.sessionMu.Unlock()
}

// ValidateSessionClaims verifies live account status, role binding, and session_version
// so password/username/role changes or disabling an account immediately revokes active JWT cookies.
func (s *Server) ValidateSessionClaims(claims auth.Claims) bool {
	role := auth.NormalizeRole(claims.Role)
	if role == "" {
		return false
	}
	ver := claims.SessionVersion
	if ver < 1 {
		ver = 1
	}

	s.sessionMu.RLock()
	st := s.sessionState
	s.sessionMu.RUnlock()

	switch role {
	case auth.RoleAdmin:
		if st.adminUsername != "" && claims.Username != st.adminUsername {
			return false
		}
		return ver == st.adminVersion
	case auth.RoleOperator, auth.RoleReadOnly:
		if !st.subEnabled || st.subUsername == "" {
			return false
		}
		return claims.Username == st.subUsername && role == st.subRole && ver == st.subVersion
	default:
		return false
	}
}

func (s *Server) authenticatedClaims(r *http.Request) (auth.Claims, bool) {
	c, err := r.Cookie(auth.SessionCookieName)
	if err != nil || c.Value == "" {
		return auth.Claims{}, false
	}
	claims, err := auth.VerifyRoleSessionToken(s.cfg.JWTSecret, c.Value)
	if err != nil || !s.ValidateSessionClaims(claims) {
		return auth.Claims{}, false
	}
	return claims, true
}

func (s *Server) ipACLMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.acl != nil && !s.acl.AllowRequest(r, s.trustedProxies) {
			writeProblem(w, r, http.StatusForbidden, "ip_acl_denied", "Client IP is not permitted by network ACL policy")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) csrfMutationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			if !auth.IsAllowedMutationOrigin(r, s.allowedOriginHosts()) {
				writeProblem(w, r, http.StatusForbidden, "origin_forbidden", "Cross-origin state-changing request is not allowed")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		claims, ok := s.authenticatedClaims(r)
		if !ok {
			writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required or session expired")
			return
		}
		ctx := auth.WithUsername(r.Context(), claims.Username)
		ctx = auth.WithRole(ctx, claims.Role)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) requireRoles(allowed ...string) func(http.Handler) http.Handler {
	allowedSet := make(map[string]bool, len(allowed))
	for _, rl := range allowed {
		allowedSet[rl] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			role := auth.RoleFromCtx(r.Context())
			if !allowedSet[role] {
				writeProblem(w, r, http.StatusForbidden, "insufficient_role", "Your account role does not have permission for this action")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return s.requireRoles(auth.RoleAdmin)(next)
}

func (s *Server) requireOperatorOrAdmin(next http.Handler) http.Handler {
	return s.requireRoles(auth.RoleAdmin, auth.RoleOperator)(next)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":       "urn:smoker:error:" + code,
		"title":      http.StatusText(status),
		"status":     status,
		"detail":     detail,
		"request_id": requestIDFromCtx(r.Context()),
	})
}

func parseUUIDParam(w http.ResponseWriter, r *http.Request, param string) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, param))
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "invalid_uuid", "Invalid UUID parameter: "+param)
		return uuid.Nil, false
	}
	return id, true
}

func handleStoreErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, db.ErrNotFound):
		writeProblem(w, r, http.StatusNotFound, "not_found", "Requested resource was not found")
	case errors.Is(err, db.ErrConflict):
		writeProblem(w, r, http.StatusConflict, "conflict", "Resource already exists or conflicts with existing state")
	case errors.Is(err, db.ErrInvalidInput):
		writeProblem(w, r, http.StatusBadRequest, "invalid_input", "Input violates database constraints")
	default:
		slog.Error("internal store error", "request_id", requestIDFromCtx(r.Context()), "err", err)
		writeProblem(w, r, http.StatusInternalServerError, "internal_error", "Unexpected internal error")
	}
}
