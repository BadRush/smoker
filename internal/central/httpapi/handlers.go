package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"smoker/internal/central/alerts"
	"smoker/internal/central/auth"
	"smoker/internal/central/cache"
	"smoker/internal/central/db"
	"smoker/internal/central/ingest"
	"smoker/internal/protocol"
)

// --- Auth ---

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	if !s.limiter.Allow(r, now) {
		writeProblem(w, r, http.StatusTooManyRequests, "rate_limited", "Too many login attempts; try again in a minute")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid login payload")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Username and password are required")
		return
	}

	var (
		matchedUsername string
		matchedRole     string
		matchedVersion  int
	)

	if user, err := s.store.GetAdminByUsername(r.Context(), req.Username); err == nil {
		if err := auth.CheckPassword(user.PasswordHash, req.Password); err != nil {
			writeProblem(w, r, http.StatusUnauthorized, "invalid_credentials", "Invalid username or password")
			return
		}
		matchedUsername = user.Username
		matchedRole = auth.RoleAdmin
		matchedVersion = user.SessionVersion
		if matchedVersion < 1 {
			matchedVersion = 1
		}
		s.syncRuntimeAdminSession(user)
	} else {
		matchedSub := false
		if aclStore, ok := s.store.(SecurityACLStore); ok {
			if aclSt, aclErr := aclStore.GetSecurityACLSettings(r.Context()); aclErr == nil {
				s.syncRuntimeACLAndSession(aclSt)
				if aclSt.SubUserEnabled && aclSt.SubUsername != "" && aclSt.SubUsername == req.Username && aclSt.SubPasswordHash != "" {
					matchedSub = true
					if err := auth.CheckPassword(aclSt.SubPasswordHash, req.Password); err != nil {
						writeProblem(w, r, http.StatusUnauthorized, "invalid_credentials", "Invalid username or password")
						return
					}
					matchedUsername = aclSt.SubUsername
					matchedRole = auth.NormalizeRole(aclSt.SubRole)
					if matchedRole == "" || matchedRole == auth.RoleAdmin {
						matchedRole = auth.RoleReadOnly
					}
					matchedVersion = aclSt.SubSessionVersion
					if matchedVersion < 1 {
						matchedVersion = 1
					}
				}
			}
		}
		if !matchedSub {
			auth.CheckDummyPassword(req.Password)
			writeProblem(w, r, http.StatusUnauthorized, "invalid_credentials", "Invalid username or password")
			return
		}
	}

	ttl := 7 * 24 * time.Hour
	token, err := auth.SignRoleSessionToken(s.cfg.JWTSecret, matchedUsername, matchedRole, matchedVersion, ttl, now)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "token_error", "Failed to issue session token")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   auth.ShouldUseSecureCookieWithTrust(s.cfg.CookieSecure, r, s.trustedProxies),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(ttl.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]string{
		"username":      matchedUsername,
		"role":          matchedRole,
		"default_route": auth.DefaultRouteForRole(matchedRole),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   auth.ShouldUseSecureCookieWithTrust(s.cfg.CookieSecure, r, s.trustedProxies),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	role := auth.RoleFromCtx(r.Context())
	writeJSON(w, http.StatusOK, map[string]string{
		"username":      auth.UsernameFromCtx(r.Context()),
		"role":          role,
		"default_route": auth.DefaultRouteForRole(role),
	})
}

func (s *Server) handleUpdatePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid JSON payload")
		return
	}
	if len(req.NewPassword) < 8 {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "New password must be at least 8 characters")
		return
	}

	username := auth.UsernameFromCtx(r.Context())
	user, err := s.store.GetAdminByUsername(r.Context(), username)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if err := auth.CheckPassword(user.PasswordHash, req.CurrentPassword); err != nil {
		writeProblem(w, r, http.StatusUnauthorized, "invalid_password", "Current password is incorrect")
		return
	}
	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	if err := s.store.UpdateAdminPassword(r.Context(), username, newHash); err != nil {
		handleStoreErr(w, r, err)
		return
	}

	var nextVer int
	if aclStore, ok := s.store.(SecurityACLStore); ok {
		if updatedAdmin, err := aclStore.GetAdminConfig(r.Context()); err == nil {
			s.syncRuntimeAdminSession(updatedAdmin)
			nextVer = updatedAdmin.SessionVersion
		}
	}
	if nextVer < 1 {
		nextVer = s.bumpRuntimeAdminSession()
	}

	ttl := 7 * 24 * time.Hour
	if tok, err := auth.SignRoleSessionToken(s.cfg.JWTSecret, username, auth.RoleAdmin, nextVer, ttl, time.Now().UTC()); err == nil {
		http.SetCookie(w, &http.Cookie{
			Name:     auth.SessionCookieName,
			Value:    tok,
			Path:     "/",
			HttpOnly: true,
			Secure:   auth.ShouldUseSecureCookieWithTrust(s.cfg.CookieSecure, r, s.trustedProxies),
			SameSite: http.SameSiteLaxMode,
			MaxAge:   int(ttl.Seconds()),
		})
	}

	w.WriteHeader(http.StatusNoContent)
}

// --- Matrix ---

func (s *Server) handleGetMatrix(w http.ResponseWriter, r *http.Request) {
	probes, err := s.store.ListProbes(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	groups, err := s.store.ListGroups(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	targets, err := s.store.ListTargets(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	activeIncidents, err := s.store.CountOpenIncidents(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}

	var cells []ingest.MatrixCell
	if s.cache != nil {
		cells = s.cache.BuildMatrixCells(targets, probes, time.Now().UTC())
	} else {
		cells = []ingest.MatrixCell{}
	}

	st, _ := s.store.GetSettings(r.Context())

	isAdmin := s.isAdminAuthenticated(r)
	publicProbes := make([]db.Probe, len(probes))
	for i, p := range probes {
		if !isAdmin {
			p.IPAddress = ""
			p.PeerIP = ""
			p.AgentVersion = ""
		}
		publicProbes[i] = p
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"probes":           publicProbes,
		"groups":           groups,
		"targets":          targets,
		"cells":            cells,
		"active_incidents": activeIncidents,
		"brand_name":       st.BrandName,
		"is_admin":         isAdmin,
		"role":             s.currentRoleOrEmpty(r),
		"can_run_mtr":      s.canRunManualMTR(r),
		"generated_at":     time.Now().UTC(),
	})
}

func (s *Server) currentRoleOrEmpty(r *http.Request) string {
	claims, ok := s.authenticatedClaims(r)
	if !ok {
		return ""
	}
	return claims.Role
}

func (s *Server) isAdminAuthenticated(r *http.Request) bool {
	claims, ok := s.authenticatedClaims(r)
	return ok && claims.Role == auth.RoleAdmin
}

func (s *Server) canRunManualMTR(r *http.Request) bool {
	claims, ok := s.authenticatedClaims(r)
	return ok && (claims.Role == auth.RoleAdmin || claims.Role == auth.RoleOperator)
}

func (s *Server) syncRuntimeTVSecurityFromSettings(st db.SystemSettings) {
	allow := s.cfg.NocTVAllowUnauth
	if st.NocTVAllowUnauth != nil {
		allow = *st.NocTVAllowUnauth
	}

	token := strings.TrimSpace(s.cfg.NocTVKioskToken)
	if st.NocTVKioskTokenEnc != nil {
		if len(st.NocTVKioskTokenEnc) == 0 {
			token = ""
		} else if len(s.aesKey) > 0 {
			if plain, err := auth.DecryptAESGCM(s.aesKey, st.NocTVKioskTokenEnc); err == nil {
				token = strings.TrimSpace(string(plain))
			}
		}
	}

	s.tvMu.Lock()
	s.tvAllowUnauth = allow
	s.tvKioskToken = token
	s.tvMu.Unlock()

	if u, ok := s.hub.(TVSecurityUpdater); ok && u != nil {
		u.SetNocTVAllowUnauth(allow)
		u.SetNocTVKioskToken(token)
	}
}

func (s *Server) effectiveTVSecurity() (bool, string) {
	s.tvMu.RLock()
	defer s.tvMu.RUnlock()
	return s.tvAllowUnauth, s.tvKioskToken
}

func maskSecretHint(tok string) string {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return ""
	}
	if len(tok) <= 8 {
		return "****"
	}
	return tok[:4] + "..." + tok[len(tok)-4:]
}

func (s *Server) authorizeTVRequest(w http.ResponseWriter, r *http.Request) bool {
	if _, ok := s.authenticatedClaims(r); ok {
		return true
	}
	allowUnauth, kioskToken := s.effectiveTVSecurity()
	if !allowUnauth {
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "Authentication required")
		return false
	}
	if kioskToken != "" {
		queryKey := strings.TrimSpace(r.URL.Query().Get("key"))
		headerKey := strings.TrimSpace(r.Header.Get("X-TV-Kiosk-Key"))
		var cookieKey string
		if c, err := r.Cookie(auth.TVKioskCookieName); err == nil {
			cookieKey = strings.TrimSpace(c.Value)
		}

		matchedViaQueryOrHeader := auth.VerifyTVKioskToken(kioskToken, queryKey) ||
			auth.VerifyTVKioskToken(kioskToken, headerKey)
		if matchedViaQueryOrHeader {
			if !auth.VerifyTVKioskToken(kioskToken, cookieKey) {
				http.SetCookie(w, &http.Cookie{
					Name:     auth.TVKioskCookieName,
					Value:    kioskToken,
					Path:     "/",
					HttpOnly: true,
					Secure:   auth.ShouldUseSecureCookieWithTrust(s.cfg.CookieSecure, r, s.trustedProxies),
					SameSite: http.SameSiteLaxMode,
					MaxAge:   365 * 24 * 3600,
				})
			}
			return true
		}
		if auth.VerifyTVKioskToken(kioskToken, cookieKey) {
			return true
		}
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "Valid NOC TV kiosk key or admin session required")
		return false
	}
	return true
}

func (s *Server) handleGetTVMatrix(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeTVRequest(w, r) {
		return
	}

	probes, err := s.store.ListProbes(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	groups, err := s.store.ListGroups(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	allTargets, err := s.store.ListTargets(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	targets := make([]db.Target, 0, len(allTargets))
	for _, t := range allTargets {
		if t.Enabled {
			targets = append(targets, t)
		}
	}
	activeIncidents, err := s.store.CountOpenIncidents(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}

	var cells []ingest.MatrixCell
	if s.cache != nil {
		cells = s.cache.BuildMatrixCells(targets, probes, time.Now().UTC())
	} else {
		cells = []ingest.MatrixCell{}
	}

	st, _ := s.store.GetSettings(r.Context())

	isAdmin := s.isAdminAuthenticated(r)
	publicProbes := make([]db.Probe, len(probes))
	for i, p := range probes {
		if !isAdmin {
			p.IPAddress = ""
			p.PeerIP = ""
			p.AgentVersion = ""
		}
		publicProbes[i] = p
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"probes":           publicProbes,
		"groups":           groups,
		"targets":          targets,
		"cells":            cells,
		"active_incidents": activeIncidents,
		"brand_name":       st.BrandName,
		"is_admin":         isAdmin,
		"role":             s.currentRoleOrEmpty(r),
		"can_run_mtr":      s.canRunManualMTR(r),
		"generated_at":     time.Now().UTC(),
	})
}

var (
	tvSeriesAllowedRanges     = []string{"15m", "1h", "3h", "6h", "12h", "24h", "3d", "7d", "30d"}
	targetSeriesAllowedRanges = []string{"5m", "15m", "1h", "3h", "6h", "12h", "24h", "3d", "7d", "30d", "1y"}
)

func parseSeriesTimestamp(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if sec, err := strconv.ParseInt(raw, 10, 64); err == nil {
		// Accept Unix seconds (or Unix milliseconds if >= 1e11)
		if sec >= 100000000000 {
			return time.UnixMilli(sec).UTC(), nil
		}
		if sec <= 0 {
			return time.Time{}, fmt.Errorf("timestamp must be positive")
		}
		return time.Unix(sec, 0).UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q; expected unix seconds or RFC3339", raw)
}

func parseSeriesWindowParams(r *http.Request, allowed []string, defaultRange string) (db.SeriesWindow, error) {
	q := r.URL.Query()
	rawFrom := strings.TrimSpace(q.Get("from"))
	rawTo := strings.TrimSpace(q.Get("to"))

	if rawFrom != "" || rawTo != "" {
		if rawFrom == "" || rawTo == "" {
			return db.SeriesWindow{}, fmt.Errorf("both 'from' and 'to' query parameters are required for custom range")
		}
		fromT, err := parseSeriesTimestamp(rawFrom)
		if err != nil {
			return db.SeriesWindow{}, fmt.Errorf("invalid 'from': %w", err)
		}
		toT, err := parseSeriesTimestamp(rawTo)
		if err != nil {
			return db.SeriesWindow{}, fmt.Errorf("invalid 'to': %w", err)
		}
		now := time.Now().UTC()
		if toT.After(now.Add(60 * time.Second)) {
			toT = now
		}
		if !fromT.Before(toT) {
			return db.SeriesWindow{}, fmt.Errorf("'from' must be earlier than 'to'")
		}
		span := toT.Sub(fromT)
		if span < time.Minute {
			return db.SeriesWindow{}, fmt.Errorf("custom range must be at least 1 minute")
		}
		if span > 730*24*time.Hour {
			return db.SeriesWindow{}, fmt.Errorf("custom range cannot exceed 730 days")
		}
		return db.SeriesWindow{RangeKey: "custom", From: &fromT, To: &toT}, nil
	}

	rangeKey := strings.TrimSpace(q.Get("range"))
	if rangeKey == "" {
		rangeKey = defaultRange
	}
	for _, okRange := range allowed {
		if rangeKey == okRange {
			return db.SeriesWindow{RangeKey: rangeKey}, nil
		}
	}
	return db.SeriesWindow{}, fmt.Errorf("unsupported range %q; expected one of %s", rangeKey, strings.Join(allowed, ","))
}

func (s *Server) invalidateSeriesCache(ctx context.Context) {
	if s.seriesCache != nil {
		s.seriesCache.Invalidate(ctx)
	}
}

func writeCachedJSON(w http.ResponseWriter, payload []byte, hit bool, backend string) {
	if hit {
		w.Header().Set("X-Smoker-Cache", "HIT")
	} else {
		w.Header().Set("X-Smoker-Cache", "MISS")
	}
	if backend != "" {
		w.Header().Set("X-Smoker-Cache-Backend", backend)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func parseUniqueUUIDCSV(raw string, maxCount int, label string) ([]uuid.UUID, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := make([]uuid.UUID, 0, 8)
	seen := make(map[uuid.UUID]bool, 8)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		parsed, err := uuid.Parse(part)
		if err != nil {
			return nil, fmt.Errorf("Invalid UUID in %s parameter", label)
		}
		if seen[parsed] {
			continue
		}
		seen[parsed] = true
		out = append(out, parsed)
		if maxCount > 0 && len(out) >= maxCount {
			break
		}
	}
	return out, nil
}

func (s *Server) handleGetTVSeries(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeTVRequest(w, r) {
		return
	}

	win, err := parseSeriesWindowParams(r, tvSeriesAllowedRanges, "3h")
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("density"))) {
	case "", "full":
		win.Compact = false
	case "compact":
		win.Compact = true
	default:
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "density must be 'full' or 'compact'")
		return
	}

	targetIDs, err := parseUniqueUUIDCSV(r.URL.Query().Get("ids"), 24, "ids")
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Invalid target UUID in ids parameter")
		return
	}
	probeIDs, err := parseUniqueUUIDCSV(r.URL.Query().Get("probe_ids"), 32, "probe_ids")
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Invalid probe UUID in probe_ids parameter")
		return
	}
	win.ProbeIDs = probeIDs

	if s.seriesCache == nil {
		res, err := s.store.QueryBatchTargetSeriesWindow(r.Context(), targetIDs, win)
		if err != nil {
			handleStoreErr(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	key := cache.BuildBatchKey(targetIDs, win)
	ttl := cache.TTLForWindow(win, time.Now().UTC())
	payload, hit, backend, err := s.seriesCache.GetOrLoad(r.Context(), key, ttl, func(loadCtx context.Context) ([]byte, error) {
		res, qErr := s.store.QueryBatchTargetSeriesWindow(loadCtx, targetIDs, win)
		if qErr != nil {
			return nil, qErr
		}
		return json.Marshal(res)
	})
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeCachedJSON(w, payload, hit, backend)
}

// --- Probes ---

func (s *Server) filterProbesForRequest(r *http.Request, probes []db.Probe) ([]db.Probe, bool) {
	isAdmin := s.isAdminAuthenticated(r)
	out := make([]db.Probe, len(probes))
	for i, p := range probes {
		if !isAdmin {
			p.IPAddress = ""
			p.PeerIP = ""
			p.AgentVersion = ""
		}
		out[i] = p
	}
	return out, isAdmin
}

func (s *Server) handleListProbes(w http.ResponseWriter, r *http.Request) {
	probes, err := s.store.ListProbes(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	filtered, _ := s.filterProbesForRequest(r, probes)
	writeJSON(w, http.StatusOK, filtered)
}

type probePayload struct {
	Name          string `json:"name"`
	LocationLabel string `json:"location_label"`
	ISPAsn        string `json:"isp_asn"`
}

func parseProbePayload(w http.ResponseWriter, r *http.Request) (probePayload, bool) {
	var req probePayload
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid JSON payload")
		return req, false
	}
	req.Name = strings.TrimSpace(req.Name)
	req.LocationLabel = strings.TrimSpace(req.LocationLabel)
	req.ISPAsn = strings.TrimSpace(req.ISPAsn)
	if len(req.Name) < 2 || len(req.Name) > 80 {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Probe name must be 2..80 characters")
		return req, false
	}
	if len(req.LocationLabel) > 120 {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Location label must be <= 120 characters")
		return req, false
	}
	if len(req.ISPAsn) > 120 {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "ISP / ASN must be <= 120 characters")
		return req, false
	}
	return req, true
}

func (s *Server) handleCreateProbe(w http.ResponseWriter, r *http.Request) {
	req, ok := parseProbePayload(w, r)
	if !ok {
		return
	}

	plaintext, hash, err := auth.GenerateProbeToken()
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "token_gen_error", "Failed to generate probe token")
		return
	}
	probe, err := s.store.CreateProbe(r.Context(), req.Name, req.LocationLabel, req.ISPAsn, hash)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	s.invalidateSeriesCache(r.Context())
	writeJSON(w, http.StatusCreated, map[string]any{
		"probe": probe,
		"token": plaintext,
	})
}

func (s *Server) handleUpdateProbe(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	req, ok := parseProbePayload(w, r)
	if !ok {
		return
	}
	probe, err := s.store.UpdateProbe(r.Context(), id, req.Name, req.LocationLabel, req.ISPAsn)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if s.hub != nil {
		s.hub.UpdateProbeMeta(probe)
	}
	s.invalidateSeriesCache(r.Context())
	writeJSON(w, http.StatusOK, probe)
}

func (s *Server) handleDeleteProbe(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteProbe(r.Context(), id); err != nil {
		var inUse *db.ProbeInUseError
		if errors.As(err, &inUse) {
			writeProblem(w, r, http.StatusConflict, "probe_in_use",
				"Cannot remove probe while explicitly assigned to target(s): "+strings.Join(inUse.TargetNames, ", "))
			return
		}
		handleStoreErr(w, r, err)
		return
	}
	s.invalidateSeriesCache(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRotateProbeToken(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	plaintext, hash, err := auth.GenerateProbeToken()
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "token_gen_error", "Failed to rotate probe token")
		return
	}
	probe, err := s.store.RotateProbeToken(r.Context(), id, hash)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"probe": probe,
		"token": plaintext,
	})
}

// --- Target Groups ---

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.store.ListGroups(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, groups)
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name              string      `json:"name"`
		ParentID          *uuid.UUID  `json:"parent_id"`
		Description       string      `json:"description"`
		SortOrder         int         `json:"sort_order"`
		DefaultChannelIDs []uuid.UUID `json:"default_channel_ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid group payload")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 80 {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Group name must be 1..80 characters")
		return
	}
	g, err := s.store.CreateGroup(r.Context(), req.Name, req.ParentID, strings.TrimSpace(req.Description), req.SortOrder, req.DefaultChannelIDs)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

func (s *Server) handleUpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Name              string      `json:"name"`
		ParentID          *uuid.UUID  `json:"parent_id"`
		Description       string      `json:"description"`
		SortOrder         int         `json:"sort_order"`
		DefaultChannelIDs []uuid.UUID `json:"default_channel_ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid group payload")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 80 {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Group name must be 1..80 characters")
		return
	}
	if req.ParentID != nil && *req.ParentID == id {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Group cannot be its own parent")
		return
	}
	g, err := s.store.UpdateGroup(r.Context(), id, req.Name, req.ParentID, strings.TrimSpace(req.Description), req.SortOrder, req.DefaultChannelIDs)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var reassignTo *uuid.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("reassign_to")); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "reassign_to must be a valid group UUID")
			return
		}
		if parsed == id {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "reassign_to cannot match the group being deleted")
			return
		}
		reassignTo = &parsed
	}
	if err := s.store.DeleteGroupWithReassign(r.Context(), id, reassignTo); err != nil {
		handleStoreErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleSetGroupTargets(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		TargetIDs []uuid.UUID `json:"target_ids"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid target membership payload")
		return
	}
	assigned, err := s.store.SetGroupTargets(r.Context(), id, req.TargetIDs)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"group_id":       id,
		"assigned_count": assigned,
	})
}

func (s *Server) handleMuteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	mutedUntil, ok := parseMuteUntilPayload(w, r)
	if !ok {
		return
	}
	updated, err := s.store.SetGroupMute(r.Context(), id, mutedUntil)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    map[string]any{"group_id": id, "muted_until": mutedUntil, "updated_count": updated},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"group_id":      id,
		"updated_count": updated,
		"muted_until":   mutedUntil,
	})
}

func (s *Server) handleSetGroupAlerting(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		AlertsEnabled *bool `json:"alerts_enabled"`
	}
	if err := decodeJSON(w, r, &req); err != nil || req.AlertsEnabled == nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "alerts_enabled boolean is required")
		return
	}
	updated, err := s.store.SetGroupAlertingEnabled(r.Context(), id, *req.AlertsEnabled)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    map[string]any{"group_id": id, "alerts_enabled": *req.AlertsEnabled, "updated_count": updated},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"group_id":       id,
		"alerts_enabled": *req.AlertsEnabled,
		"updated_count":  updated,
	})
}

// --- Targets ---

type targetRequest struct {
	GroupID               *uuid.UUID     `json:"group_id"`
	Name                  string         `json:"name"`
	Host                  string         `json:"host"`
	ProbeType             string         `json:"probe_type"`
	PortOrPath            string         `json:"port_or_path"`
	IntervalSec           *int           `json:"interval_sec"`
	TimeoutMs             *int           `json:"timeout_ms"`
	Enabled               *bool          `json:"enabled"`
	AlertsEnabled         *bool          `json:"alerts_enabled"`
	AutoMTROnLoss         *bool          `json:"auto_mtr_on_loss"`
	MTRLossThreshold      *int           `json:"mtr_loss_threshold"`
	PinnedOnTV            *bool          `json:"pinned_on_tv"`
	LatencyWarnMs         *int           `json:"latency_warn_ms"`
	ProbeLatencyOverrides map[string]int `json:"probe_latency_overrides"`
	AssignAllProbes       *bool          `json:"assign_all_probes"`
	ProbeIDs              []uuid.UUID    `json:"probe_ids"`
}

func validateTargetInput(req targetRequest) (db.TargetInput, string) {
	name := strings.TrimSpace(req.Name)
	host := strings.TrimSpace(req.Host)
	pt := strings.ToLower(strings.TrimSpace(req.ProbeType))
	if len(name) < 1 || len(name) > 100 {
		return db.TargetInput{}, "Target name must be 1..100 characters"
	}
	if len(host) < 1 || len(host) > 255 || strings.ContainsAny(host, " \t\n\r") {
		return db.TargetInput{}, "Target host must be a valid IP, hostname, or URL without spaces"
	}
	switch pt {
	case "icmp", "icmp6", "tcp", "tcp6", "http", "http6", "dns", "dns6":
	default:
		return db.TargetInput{}, "probe_type must be one of: icmp, icmp6, tcp, tcp6, http, http6, dns, dns6"
	}
	if strings.HasSuffix(pt, "6") {
		candidateHost := host
		if strings.Contains(candidateHost, "://") {
			if u, err := url.Parse(candidateHost); err == nil {
				candidateHost = u.Hostname()
			}
		} else if h, _, err := net.SplitHostPort(candidateHost); err == nil && strings.HasPrefix(candidateHost, "[") {
			candidateHost = h
		}
		candidateHost = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(candidateHost), "["), "]")
		if ip := net.ParseIP(candidateHost); ip != nil && ip.To4() != nil {
			return db.TargetInput{}, "IPv6 probe_type requires an IPv6 address or hostname, got IPv4 literal"
		}
	}
	if pt == "tcp" || pt == "tcp6" {
		port, err := strconv.Atoi(strings.TrimSpace(req.PortOrPath))
		if err != nil || port < 1 || port > 65535 {
			return db.TargetInput{}, "TCP probe requires port_or_path between 1 and 65535"
		}
	}

	interval := 5
	if req.IntervalSec != nil {
		interval = *req.IntervalSec
	}
	if interval < 1 || interval > 300 {
		return db.TargetInput{}, "interval_sec must be between 1 and 300"
	}

	timeout := 1000
	if req.TimeoutMs != nil {
		timeout = *req.TimeoutMs
	}
	if timeout < 100 || timeout > 10000 {
		return db.TargetInput{}, "timeout_ms must be between 100 and 10000"
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	alertsEnabled := true
	if req.AlertsEnabled != nil {
		alertsEnabled = *req.AlertsEnabled
	}
	autoMTR := true
	if req.AutoMTROnLoss != nil {
		autoMTR = *req.AutoMTROnLoss
	}
	mtrThresh := 3
	if req.MTRLossThreshold != nil {
		mtrThresh = *req.MTRLossThreshold
	}
	if mtrThresh < 1 || mtrThresh > 60 {
		return db.TargetInput{}, "mtr_loss_threshold must be between 1 and 60"
	}
	pinnedOnTV := false
	if req.PinnedOnTV != nil {
		pinnedOnTV = *req.PinnedOnTV
	}
	latencyWarnMs := 0
	if req.LatencyWarnMs != nil {
		latencyWarnMs = *req.LatencyWarnMs
	}
	if latencyWarnMs < 0 || latencyWarnMs > 10000 {
		return db.TargetInput{}, "latency_warn_ms must be between 0 and 10000"
	}
	assignAll := true
	if req.AssignAllProbes != nil {
		assignAll = *req.AssignAllProbes
	}
	cleanProbeIDs := make([]uuid.UUID, 0, len(req.ProbeIDs))
	assignedSet := make(map[string]bool)
	if !assignAll {
		seen := make(map[uuid.UUID]bool, len(req.ProbeIDs))
		for _, pid := range req.ProbeIDs {
			if pid == uuid.Nil || seen[pid] {
				continue
			}
			seen[pid] = true
			cleanProbeIDs = append(cleanProbeIDs, pid)
			assignedSet[pid.String()] = true
		}
		if len(cleanProbeIDs) == 0 {
			return db.TargetInput{}, "At least one probe must be selected when assign_all_probes is false"
		}
	}
	cleanOverrides := make(map[string]int)
	for k, v := range req.ProbeLatencyOverrides {
		if _, err := uuid.Parse(k); err == nil && v > 0 && v <= 10000 {
			if assignAll || assignedSet[k] {
				cleanOverrides[k] = v
			}
		}
	}

	return db.TargetInput{
		GroupID:               req.GroupID,
		Name:                  name,
		Host:                  host,
		ProbeType:             pt,
		PortOrPath:            strings.TrimSpace(req.PortOrPath),
		IntervalSec:           interval,
		TimeoutMs:             timeout,
		Enabled:               enabled,
		AlertsEnabled:         alertsEnabled,
		AutoMTROnLoss:         autoMTR,
		MTRLossThreshold:      mtrThresh,
		PinnedOnTV:            pinnedOnTV,
		LatencyWarnMs:         latencyWarnMs,
		ProbeLatencyOverrides: cleanOverrides,
		AssignAllProbes:       assignAll,
		ProbeIDs:              cleanProbeIDs,
	}, ""
}

func (s *Server) handleListTargets(w http.ResponseWriter, r *http.Request) {
	targets, err := s.store.ListTargets(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, targets)
}

func (s *Server) handleGetTarget(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	t, err := s.store.GetTarget(r.Context(), id)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleCreateTarget(w http.ResponseWriter, r *http.Request) {
	var req targetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid target payload")
		return
	}
	in, errMsg := validateTargetInput(req)
	if errMsg != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	t, err := s.store.CreateTarget(r.Context(), in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	s.invalidateSeriesCache(r.Context())
	s.syncProbesAsync()
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleUpdateTarget(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req targetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid target payload")
		return
	}
	in, errMsg := validateTargetInput(req)
	if errMsg != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	t, err := s.store.UpdateTarget(r.Context(), id, in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if !t.AlertsEnabled && s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    map[string]any{"target_id": t.ID, "alerts_enabled": false},
		})
	}
	s.invalidateSeriesCache(r.Context())
	s.syncProbesAsync()
	writeJSON(w, http.StatusOK, t)
}

func parseMuteUntilPayload(w http.ResponseWriter, r *http.Request) (*time.Time, bool) {
	var req struct {
		DurationMin *int       `json:"duration_min"`
		DurationSec *int       `json:"duration_sec"`
		Duration    string     `json:"duration"`
		MutedUntil  *time.Time `json:"muted_until"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid mute payload")
			return nil, false
		}
	}
	now := time.Now().UTC()
	var mutedUntil *time.Time
	if req.MutedUntil != nil {
		if req.MutedUntil.After(now) {
			t := req.MutedUntil.UTC()
			mutedUntil = &t
		}
	} else if strings.TrimSpace(req.Duration) != "" {
		dStr := strings.ToLower(strings.TrimSpace(req.Duration))
		switch dStr {
		case "0", "off", "unmute", "clear", "none":
			mutedUntil = nil
		default:
			d, err := time.ParseDuration(dStr)
			if err != nil || d < 0 || d > 30*24*time.Hour {
				writeProblem(w, r, http.StatusBadRequest, "validation_error", "duration must be a valid positive duration up to 720h or 'off'")
				return nil, false
			}
			if d > 0 {
				t := now.Add(d)
				mutedUntil = &t
			}
		}
	} else if req.DurationMin != nil {
		if *req.DurationMin < 0 || *req.DurationMin > 30*1440 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "duration_min must be between 0 and 43200")
			return nil, false
		}
		if *req.DurationMin > 0 {
			t := now.Add(time.Duration(*req.DurationMin) * time.Minute)
			mutedUntil = &t
		}
	} else if req.DurationSec != nil {
		if *req.DurationSec < 0 || *req.DurationSec > 30*86400 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "duration_sec must be between 0 and 2592000")
			return nil, false
		}
		if *req.DurationSec > 0 {
			t := now.Add(time.Duration(*req.DurationSec) * time.Second)
			mutedUntil = &t
		}
	}
	return mutedUntil, true
}

func (s *Server) handleMuteTarget(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	mutedUntil, ok := parseMuteUntilPayload(w, r)
	if !ok {
		return
	}
	target, err := s.store.SetTargetMute(r.Context(), id, mutedUntil)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, target)
}

func (s *Server) handleDeleteTarget(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteTarget(r.Context(), id); err != nil {
		handleStoreErr(w, r, err)
		return
	}
	s.invalidateSeriesCache(r.Context())
	s.syncProbesAsync()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) syncProbesAsync() {
	if s.hub == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.hub.SyncAllProbes(ctx)
	}()
}

func (s *Server) handleSeedPresets(w http.ResponseWriter, r *http.Request) {
	res, err := s.store.SeedPublicMonitors(r.Context(), false)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if res.TargetsCreated > 0 {
		s.invalidateSeriesCache(r.Context())
		s.syncProbesAsync()
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) enrichTargetSeries(res *db.TargetSeriesResponse) {
	if s.cache == nil || len(res.Series) == 0 {
		return
	}
	probes := make([]db.Probe, 0, len(res.Series))
	for _, ps := range res.Series {
		probes = append(probes, db.Probe{ID: ps.ProbeID})
	}
	cells := s.cache.BuildMatrixCells([]db.Target{res.Target}, probes, time.Now().UTC())
	byProbe := make(map[uuid.UUID]ingest.MatrixCell, len(cells))
	for _, c := range cells {
		byProbe[c.ProbeID] = c
	}
	for i := range res.Series {
		if c, ok := byProbe[res.Series[i].ProbeID]; ok {
			res.Series[i].BaselineMs = c.BaselineMs
			res.Series[i].WarnMs = c.WarnMs
		}
	}
}

func (s *Server) loadTargetSeriesBytes(ctx context.Context, targetID uuid.UUID, win db.SeriesWindow) ([]byte, bool, string, error) {
	load := func(loadCtx context.Context) ([]byte, error) {
		res, qErr := s.store.QueryTargetSeriesWindow(loadCtx, targetID, win)
		if qErr != nil {
			return nil, qErr
		}
		s.enrichTargetSeries(&res)
		return json.Marshal(res)
	}
	if s.seriesCache == nil {
		raw, err := load(ctx)
		return raw, false, "", err
	}
	key := cache.BuildTargetKey("target", targetID, win)
	ttl := cache.TTLForWindow(win, time.Now().UTC())
	return s.seriesCache.GetOrLoad(ctx, key, ttl, load)
}

func (s *Server) handleGetTargetSeries(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	win, err := parseSeriesWindowParams(r, targetSeriesAllowedRanges, "5m")
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	payload, hit, backend, err := s.loadTargetSeriesBytes(r.Context(), id, win)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeCachedJSON(w, payload, hit, backend)
}

func (s *Server) handleListTargetMTR(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	limit := 25
	if q := r.URL.Query().Get("limit"); q != "" {
		if parsed, err := strconv.Atoi(q); err == nil && parsed > 0 && parsed <= 100 {
			limit = parsed
		}
	}
	snaps, err := s.store.ListMTRSnapshots(r.Context(), id, limit)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, snaps)
}

func (s *Server) handleListTVTargetMTR(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeTVRequest(w, r) {
		return
	}
	s.handleListTargetMTR(w, r)
}

func (s *Server) handleTriggerTVTargetMTR(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.authenticatedClaims(r)
	if !ok {
		writeProblem(w, r, http.StatusUnauthorized, "unauthorized", "Login required to trigger manual MTR")
		return
	}
	if claims.Role != auth.RoleAdmin && claims.Role != auth.RoleOperator {
		writeProblem(w, r, http.StatusForbidden, "insufficient_role", "Read-only accounts cannot trigger manual MTR")
		return
	}
	s.handleTriggerTargetMTR(w, r)
}

type shareTargetDTO struct {
	ID                    uuid.UUID      `json:"id"`
	Name                  string         `json:"name"`
	Host                  string         `json:"host"`
	ProbeType             string         `json:"probe_type"`
	PortOrPath            string         `json:"port_or_path"`
	IntervalSec           int            `json:"interval_sec"`
	LatencyWarnMs         int            `json:"latency_warn_ms"`
	ProbeLatencyOverrides map[string]int `json:"probe_latency_overrides"`
}

type shareDefaultWindowDTO struct {
	FromSec int64 `json:"from_sec"`
	ToSec   int64 `json:"to_sec"`
}

type shareSeriesResponse struct {
	Target        shareTargetDTO         `json:"target"`
	Range         string                 `json:"range"`
	BucketSec     int                    `json:"bucket_sec"`
	FromUnix      *int64                 `json:"from_unix,omitempty"`
	ToUnix        *int64                 `json:"to_unix,omitempty"`
	Series        []db.ProbeSeries       `json:"series"`
	DefaultWindow *shareDefaultWindowDTO `json:"default_window,omitempty"`
	ExpiresAt     *time.Time             `json:"expires_at,omitempty"`
	BrandName     string                 `json:"brand_name"`
	IsAdmin       bool                   `json:"is_admin"`
}

func (s *Server) authorizeShareRequest(w http.ResponseWriter, r *http.Request) (auth.ShareTokenClaims, bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	token := strings.TrimSpace(r.Header.Get("X-Share-Token"))
	if token == "" {
		writeProblem(w, r, http.StatusUnauthorized, "invalid_share_token", "Share token is required")
		return auth.ShareTokenClaims{}, false
	}
	claims, err := auth.VerifyShareToken(s.cfg.JWTSecret, token, time.Now().UTC())
	if err != nil {
		if errors.Is(err, auth.ErrExpiredShareToken) {
			writeProblem(w, r, http.StatusUnauthorized, "share_token_expired", "This shared graph link has expired")
			return auth.ShareTokenClaims{}, false
		}
		writeProblem(w, r, http.StatusUnauthorized, "invalid_share_token", "Invalid shared graph link")
		return auth.ShareTokenClaims{}, false
	}
	return claims, true
}

func (s *Server) handleGetShareSeries(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.authorizeShareRequest(w, r)
	if !ok {
		return
	}

	q := r.URL.Query()
	hasExplicitQuery := strings.TrimSpace(q.Get("range")) != "" ||
		strings.TrimSpace(q.Get("from")) != "" ||
		strings.TrimSpace(q.Get("to")) != ""

	var win db.SeriesWindow
	var err error
	if !hasExplicitQuery && claims.FromSec > 0 && claims.ToSec > claims.FromSec {
		fromT := time.Unix(claims.FromSec, 0).UTC()
		toT := time.Unix(claims.ToSec, 0).UTC()
		win = db.SeriesWindow{RangeKey: "custom", From: &fromT, To: &toT}
	} else {
		win, err = parseSeriesWindowParams(r, targetSeriesAllowedRanges, "1h")
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", err.Error())
			return
		}
	}

	rawSeries, hit, backend, err := s.loadTargetSeriesBytes(r.Context(), claims.TargetID, win)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	var res db.TargetSeriesResponse
	if err := json.Unmarshal(rawSeries, &res); err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if hit {
		w.Header().Set("X-Smoker-Cache", "HIT")
	} else {
		w.Header().Set("X-Smoker-Cache", "MISS")
	}
	if backend != "" {
		w.Header().Set("X-Smoker-Cache-Backend", backend)
	}

	brandName := ""
	if st, stErr := s.store.GetSettings(r.Context()); stErr == nil {
		brandName = st.BrandName
	}

	var defaultWin *shareDefaultWindowDTO
	if claims.FromSec > 0 && claims.ToSec > claims.FromSec {
		defaultWin = &shareDefaultWindowDTO{
			FromSec: claims.FromSec,
			ToSec:   claims.ToSec,
		}
	}
	var expiresAt *time.Time
	if claims.ExpiresAt > 0 {
		t := time.Unix(claims.ExpiresAt, 0).UTC()
		expiresAt = &t
	}

	overrides := res.Target.ProbeLatencyOverrides
	if overrides == nil {
		overrides = map[string]int{}
	}

	writeJSON(w, http.StatusOK, shareSeriesResponse{
		Target: shareTargetDTO{
			ID:                    res.Target.ID,
			Name:                  res.Target.Name,
			Host:                  res.Target.Host,
			ProbeType:             res.Target.ProbeType,
			PortOrPath:            res.Target.PortOrPath,
			IntervalSec:           res.Target.IntervalSec,
			LatencyWarnMs:         res.Target.LatencyWarnMs,
			ProbeLatencyOverrides: overrides,
		},
		Range:         res.Range,
		BucketSec:     res.BucketSec,
		FromUnix:      res.FromUnix,
		ToUnix:        res.ToUnix,
		Series:        res.Series,
		DefaultWindow: defaultWin,
		ExpiresAt:     expiresAt,
		BrandName:     brandName,
		IsAdmin:       s.isAdminAuthenticated(r),
	})
}

func (s *Server) handleListShareMTR(w http.ResponseWriter, r *http.Request) {
	claims, ok := s.authorizeShareRequest(w, r)
	if !ok {
		return
	}
	limit := 10
	if q := r.URL.Query().Get("limit"); q != "" {
		if parsed, err := strconv.Atoi(q); err == nil && parsed > 0 && parsed <= 50 {
			limit = parsed
		}
	}
	snaps, err := s.store.ListMTRSnapshots(r.Context(), claims.TargetID, limit)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, snaps)
}

func (s *Server) handleCreateTargetShareLink(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	if _, err := s.store.GetTarget(r.Context(), id); err != nil {
		handleStoreErr(w, r, err)
		return
	}

	var body struct {
		TTLHours *int   `json:"ttl_hours"`
		FromSec  *int64 `json:"from_sec"`
		ToSec    *int64 `json:"to_sec"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &body); err != nil {
			writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid share link payload")
			return
		}
	}

	ttlHours := 168
	explicitBase := ""
	if st, err := s.store.GetSettings(r.Context()); err == nil {
		explicitBase = st.PublicBaseURL
		if st.ShareLinkTTLHours > 0 || st.AlertLinkMode != "" || !st.UpdatedAt.IsZero() {
			ttlHours = st.ShareLinkTTLHours
		}
	}
	effectiveBase := s.effectivePublicBaseURL(explicitBase)
	if body.TTLHours != nil {
		if *body.TTLHours < 0 || *body.TTLHours > 8760 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "ttl_hours must be between 0 and 8760")
			return
		}
		ttlHours = *body.TTLHours
	}

	var fromSec, toSec int64
	if body.FromSec != nil || body.ToSec != nil {
		if body.FromSec == nil || body.ToSec == nil || *body.FromSec <= 0 || *body.ToSec <= *body.FromSec {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "from_sec and to_sec must both be provided with from_sec < to_sec")
			return
		}
		fromSec = *body.FromSec
		toSec = *body.ToSec
	}

	var expUnix int64
	var expiresAt *time.Time
	if ttlHours > 0 {
		expT := time.Now().UTC().Add(time.Duration(ttlHours) * time.Hour)
		expUnix = expT.Unix()
		expiresAt = &expT
	}

	tok, err := auth.SignShareToken(s.cfg.JWTSecret, auth.ShareTokenClaims{
		TargetID:  id,
		ExpiresAt: expUnix,
		FromSec:   fromSec,
		ToSec:     toSec,
	})
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "share_token_sign_failed", "Failed to generate share link")
		return
	}

	path := "/share/" + tok
	fullURL := path
	if effectiveBase != "" {
		fullURL = effectiveBase + path
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":      tok,
		"path":       path,
		"url":        fullURL,
		"expires_at": expiresAt,
	})
}

func (s *Server) handleTriggerTargetMTR(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	target, err := s.store.GetTarget(r.Context(), id)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	var body struct {
		ProbeID *uuid.UUID `json:"probe_id"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &body); err != nil {
			writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid MTR trigger payload")
			return
		}
	}
	if s.hub == nil {
		writeJSON(w, http.StatusAccepted, map[string]any{"request_ids": []string{}})
		return
	}
	reqIDs, err := s.hub.SendRunMTR(r.Context(), target, body.ProbeID)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "mtr_dispatch_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"request_ids": reqIDs})
}

func (s *Server) handleSimulateTarget(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	target, err := s.store.GetTarget(r.Context(), id)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}

	var req struct {
		Mode        string     `json:"mode"`
		DurationSec int        `json:"duration_sec"`
		ProbeID     *uuid.UUID `json:"probe_id"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid simulate payload")
			return
		}
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "high_latency"
	}
	switch mode {
	case "high_latency", "intermittent_loss", "down", "clear":
	default:
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "mode must be high_latency, intermittent_loss, down, or clear")
		return
	}
	durSec := req.DurationSec
	if durSec <= 0 {
		durSec = 30
	}
	if durSec > 120 {
		durSec = 120
	}

	probes, err := s.store.ListProbes(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}

	var probeIDs []uuid.UUID
	if req.ProbeID != nil {
		probeIDs = []uuid.UUID{*req.ProbeID}
	} else if !target.AssignAllProbes && len(target.ProbeIDs) > 0 {
		probeIDs = target.ProbeIDs
	} else {
		for _, p := range probes {
			probeIDs = append(probeIDs, p.ID)
		}
	}

	now := time.Now().UTC()
	if s.cache != nil {
		s.cache.SimulateAnomaly(target.ID, probeIDs, mode, time.Duration(durSec)*time.Second, now)
	}
	s.invalidateSeriesCache(r.Context())
	if s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data: map[string]any{
				"target_id":    target.ID.String(),
				"mode":         mode,
				"duration_sec": durSec,
			},
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"target_id":    target.ID,
		"mode":         mode,
		"duration_sec": durSec,
		"until":        now.Add(time.Duration(durSec) * time.Second),
	})
}

// --- Alerts ---

type alertRuleReq struct {
	Name            string      `json:"name"`
	TargetID        *uuid.UUID  `json:"target_id"`
	GroupID         *uuid.UUID  `json:"group_id"`
	Metric          string      `json:"metric"`
	ThresholdValue  float64     `json:"threshold_value"`
	DurationSec     int         `json:"duration_sec"`
	QuorumMinProbes int         `json:"quorum_min_probes"`
	CooldownSec     int         `json:"cooldown_sec"`
	ConfirmSec      *int        `json:"confirm_sec"`
	RecoverSec      *int        `json:"recover_sec"`
	ChannelIDs      []uuid.UUID `json:"channel_ids"`
	Enabled         *bool       `json:"enabled"`
}

func validateAlertRuleReq(req alertRuleReq) (db.AlertRuleInput, string) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 100 {
		return db.AlertRuleInput{}, "Rule name must be 1..100 characters"
	}
	switch req.Metric {
	case "latency_p95", "loss_pct", "jitter", "probe_offline", "baseline_spike_pct":
	default:
		return db.AlertRuleInput{}, "metric must be latency_p95, loss_pct, jitter, probe_offline, or baseline_spike_pct"
	}
	targetID := req.TargetID
	groupID := req.GroupID
	if req.Metric == "probe_offline" {
		targetID = nil
		groupID = nil
	} else if targetID != nil && groupID != nil {
		return db.AlertRuleInput{}, "target_id and group_id cannot both be specified"
	}
	if req.ThresholdValue < 0 {
		return db.AlertRuleInput{}, "threshold_value must be >= 0"
	}
	if req.DurationSec < 5 || req.DurationSec > 3600 {
		return db.AlertRuleInput{}, "duration_sec must be between 5 and 3600"
	}
	if req.QuorumMinProbes < 1 {
		return db.AlertRuleInput{}, "quorum_min_probes must be >= 1"
	}
	if req.CooldownSec != 0 && (req.CooldownSec < 10 || req.CooldownSec > 86400) {
		return db.AlertRuleInput{}, "cooldown_sec must be 0 (off) or between 10 and 86400"
	}
	confirmSec := 0
	if req.ConfirmSec != nil {
		confirmSec = *req.ConfirmSec
	}
	if confirmSec < 0 || confirmSec > 3600 {
		return db.AlertRuleInput{}, "confirm_sec must be between 0 and 3600"
	}
	recoverSec := 45
	if req.RecoverSec != nil {
		recoverSec = *req.RecoverSec
	}
	if recoverSec < 0 || recoverSec > 3600 {
		return db.AlertRuleInput{}, "recover_sec must be between 0 and 3600"
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	return db.AlertRuleInput{
		Name:            name,
		TargetID:        targetID,
		GroupID:         groupID,
		Metric:          req.Metric,
		ThresholdValue:  req.ThresholdValue,
		DurationSec:     req.DurationSec,
		QuorumMinProbes: req.QuorumMinProbes,
		CooldownSec:     req.CooldownSec,
		ConfirmSec:      confirmSec,
		RecoverSec:      recoverSec,
		ChannelIDs:      req.ChannelIDs,
		Enabled:         enabled,
	}, ""
}

func (s *Server) handleListAlertRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.ListAlertRules(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

func (s *Server) handleCreateAlertRule(w http.ResponseWriter, r *http.Request) {
	var req alertRuleReq
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid rule payload")
		return
	}
	in, errMsg := validateAlertRuleReq(req)
	if errMsg != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	rule, err := s.store.CreateAlertRule(r.Context(), in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, rule)
}

func (s *Server) handleUpdateAlertRule(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req alertRuleReq
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid rule payload")
		return
	}
	in, errMsg := validateAlertRuleReq(req)
	if errMsg != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	rule, err := s.store.UpdateAlertRule(r.Context(), id, in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}

func (s *Server) handleDeleteAlertRule(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteAlertRule(r.Context(), id); err != nil {
		handleStoreErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleListAlertChannels(w http.ResponseWriter, r *http.Request) {
	channels, err := s.store.ListAlertChannels(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, channels)
}

func parseOptionalThreadID(raw json.RawMessage) (int64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, nil
	}
	var asNum int64
	if err := json.Unmarshal(raw, &asNum); err == nil {
		if asNum <= 0 {
			return 0, errors.New("thread_id must be a positive integer")
		}
		return asNum, nil
	}
	var asStr string
	if err := json.Unmarshal(raw, &asStr); err == nil {
		asStr = strings.TrimSpace(asStr)
		if asStr == "" {
			return 0, nil
		}
		n, err := strconv.ParseInt(asStr, 10, 64)
		if err != nil || n <= 0 {
			return 0, errors.New("thread_id must be a positive integer")
		}
		return n, nil
	}
	return 0, errors.New("thread_id must be a positive integer")
}

type alertChannelReq struct {
	Type           string          `json:"type"`
	Name           string          `json:"name"`
	BotToken       string          `json:"bot_token"`
	ChatID         string          `json:"chat_id"`
	ThreadID       json.RawMessage `json:"thread_id"`
	WebhookURL     string          `json:"webhook_url"`
	SeverityFilter *string         `json:"severity_filter"`
	EventsFilter   *string         `json:"events_filter"`
	Enabled        *bool           `json:"enabled"`
}

func parseSeverityFilter(req alertChannelReq, defaultVal string) (string, string) {
	if defaultVal == "" {
		defaultVal = "all"
	}
	raw := defaultVal
	if req.SeverityFilter != nil {
		raw = strings.ToLower(strings.TrimSpace(*req.SeverityFilter))
	} else if req.EventsFilter != nil {
		raw = strings.ToLower(strings.TrimSpace(*req.EventsFilter))
	}
	if raw == "" {
		raw = "all"
	}
	if raw != "all" && raw != "critical" {
		return "", "severity_filter must be 'all' or 'critical'"
	}
	return raw, ""
}

func (s *Server) allowedWebhookPrivateCIDRs() []netip.Prefix {
	if s.notifier != nil {
		if cidrs := s.notifier.AllowedWebhookPrivateCIDRs(); len(cidrs) > 0 {
			return cidrs
		}
	}
	if len(s.cfg.WebhookAllowPrivateCIDRs) > 0 {
		if cidrs, err := alerts.ParseWebhookPrivateCIDRs(s.cfg.WebhookAllowPrivateCIDRs); err == nil {
			return cidrs
		}
	}
	return nil
}

func buildAlertChannelSecret(chType string, req alertChannelReq, existing *alerts.ChannelSecret, allowedPrivate []netip.Prefix) (alerts.ChannelSecret, string, string) {
	var sec alerts.ChannelSecret
	if existing != nil {
		sec = *existing
	}
	switch chType {
	case "telegram":
		botToken := strings.TrimSpace(req.BotToken)
		if botToken != "" {
			sec.BotToken = botToken
		}
		chatID := strings.TrimSpace(req.ChatID)
		if chatID != "" {
			sec.ChatID = chatID
		}
		if sec.BotToken == "" || sec.ChatID == "" {
			return alerts.ChannelSecret{}, "", "bot_token and chat_id are required for Telegram"
		}
		if len(req.ThreadID) > 0 {
			threadID, err := parseOptionalThreadID(req.ThreadID)
			if err != nil {
				return alerts.ChannelSecret{}, "", err.Error()
			}
			sec.ThreadID = threadID
		}
		hint := "chat:" + sec.ChatID
		if sec.ThreadID > 0 {
			hint += " · thread:" + strconv.FormatInt(sec.ThreadID, 10)
		}
		return sec, hint, ""
	case "webhook":
		webhookURL := strings.TrimSpace(req.WebhookURL)
		if webhookURL != "" {
			sec.WebhookURL = webhookURL
		}
		if err := alerts.ValidateWebhookURL(sec.WebhookURL, allowedPrivate); err != nil {
			if errors.Is(err, alerts.ErrWebhookBlocked) {
				return alerts.ChannelSecret{}, "", "Webhook target address is blocked by security policy"
			}
			return alerts.ChannelSecret{}, "", "Valid http(s) webhook_url is required"
		}
		u, _ := url.Parse(sec.WebhookURL)
		tail := u.Path
		if len(tail) > 6 {
			tail = "..." + tail[len(tail)-6:]
		}
		return sec, u.Scheme + "://" + u.Host + tail, ""
	default:
		return alerts.ChannelSecret{}, "", "type must be telegram or webhook"
	}
}

func (s *Server) handleCreateAlertChannel(w http.ResponseWriter, r *http.Request) {
	var req alertChannelReq
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid channel payload")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Type = strings.ToLower(strings.TrimSpace(req.Type))
	if req.Name == "" || len(req.Name) > 80 {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Channel name must be 1..80 characters")
		return
	}
	severityFilter, sfErr := parseSeverityFilter(req, "all")
	if sfErr != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", sfErr)
		return
	}

	sec, hint, errMsg := buildAlertChannelSecret(req.Type, req, nil, s.allowedWebhookPrivateCIDRs())
	if errMsg != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", errMsg)
		return
	}

	plain, err := json.Marshal(sec)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "encode_error", "Failed to encode channel secret")
		return
	}
	enc, err := auth.EncryptAESGCM(s.aesKey, plain)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "encrypt_error", "Failed to encrypt channel secret")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	ch, err := s.store.CreateAlertChannel(r.Context(), req.Type, req.Name, enc, hint, severityFilter, enabled)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, ch)
}

func (s *Server) handleUpdateAlertChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	existingCh, err := s.store.GetAlertChannel(r.Context(), id)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	plainOld, err := auth.DecryptAESGCM(s.aesKey, existingCh.ConfigEncrypted)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "decrypt_error", "Failed to decrypt existing channel credentials")
		return
	}
	var oldSec alerts.ChannelSecret
	if err := json.Unmarshal(plainOld, &oldSec); err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "decode_error", "Corrupt channel configuration")
		return
	}

	var req alertChannelReq
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid channel payload")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = existingCh.Name
	}
	if len(name) > 80 {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "Channel name must be 1..80 characters")
		return
	}
	severityFilter, sfErr := parseSeverityFilter(req, existingCh.SeverityFilter)
	if sfErr != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", sfErr)
		return
	}
	sec, hint, errMsg := buildAlertChannelSecret(existingCh.Type, req, &oldSec, s.allowedWebhookPrivateCIDRs())
	if errMsg != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	plainNew, err := json.Marshal(sec)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "encode_error", "Failed to encode channel secret")
		return
	}
	encNew, err := auth.EncryptAESGCM(s.aesKey, plainNew)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "encrypt_error", "Failed to encrypt channel secret")
		return
	}
	enabled := existingCh.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	updated, err := s.store.UpdateAlertChannel(r.Context(), id, name, encNew, hint, severityFilter, enabled)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteAlertChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	res, err := s.store.DeleteAlertChannel(r.Context(), id)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleTestAlertChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	ch, err := s.store.GetAlertChannel(r.Context(), id)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	plain, err := auth.DecryptAESGCM(s.aesKey, ch.ConfigEncrypted)
	if err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "decrypt_error", "Failed to decrypt channel credentials")
		return
	}
	var sec alerts.ChannelSecret
	if err := json.Unmarshal(plain, &sec); err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "decode_error", "Corrupt channel configuration")
		return
	}

	alertingState := "ON"
	explicitBase := ""
	effectiveTZ := ""
	if st, err := s.store.GetSettings(r.Context()); err == nil {
		if !st.AlertingEnabled {
			alertingState = "OFF"
		}
		explicitBase = st.PublicBaseURL
		if tz := strings.TrimSpace(st.AlertTimezone); tz != "" {
			effectiveTZ = tz
		}
	}
	effectiveBaseURL := s.effectivePublicBaseURL(explicitBase)
	probes, _ := s.store.ListProbes(r.Context())
	onlineProbes := 0
	for _, p := range probes {
		if p.Status != "offline" {
			onlineProbes++
		}
	}
	targets, _ := s.store.ListTargets(r.Context())
	activeTargets := 0
	for _, t := range targets {
		if t.Enabled {
			activeTargets++
		}
	}
	openIncidents, _ := s.store.CountOpenIncidents(r.Context())

	probeUnit := "probes"
	if len(probes) == 1 {
		probeUnit = "probe"
	}
	sevLabel := "All severities"
	if strings.EqualFold(ch.SeverityFilter, "critical") {
		sevLabel = "Critical only"
	}

	msg := alerts.AlertMessage{
		Status:           "TEST",
		Severity:         "test",
		RuleName:         "Channel Verification",
		TargetName:       ch.Name,
		Metric:           "latency_p95",
		QuorumCount:      1,
		QuorumRequired:   1,
		AffectedProbes:   []string{"Local Central Probe"},
		Summary:          fmt.Sprintf("Connected · Alerting %s", alertingState),
		FleetSummary:     fmt.Sprintf("%d/%d %s online · %d active targets (%d open incidents)", onlineProbes, len(probes), probeUnit, activeTargets, openIncidents),
		ChannelSummary:   fmt.Sprintf("%s (%s)", ch.Name, sevLabel),
		DashboardBaseURL: effectiveBaseURL,
		Timezone:         effectiveTZ,
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
	}

	var sendErr error
	switch ch.Type {
	case "telegram":
		sendErr = s.notifier.SendTelegram(r.Context(), sec.BotToken, sec.ChatID, sec.ThreadID, msg)
	case "webhook":
		sendErr = s.notifier.SendWebhook(r.Context(), sec.WebhookURL, msg)
	}
	if sendErr != nil {
		slog.Warn("test alert channel delivery failed", "channel_id", ch.ID.String(), "type", ch.Type, "err", sendErr)
		if ch.Type == "webhook" {
			writeProblem(w, r, http.StatusBadGateway, "delivery_failed", alerts.PublicWebhookDeliveryError(sendErr))
			return
		}
		writeProblem(w, r, http.StatusBadGateway, "delivery_failed", sendErr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Test notification delivered"})
}

func (s *Server) handleListIncidents(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if q := r.URL.Query().Get("limit"); q != "" {
		if parsed, err := strconv.Atoi(q); err == nil && parsed > 0 && parsed <= 100 {
			limit = parsed
		}
	}
	items, err := s.store.ListIncidents(r.Context(), limit)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleSetAlertingStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlertingEnabled *bool `json:"alerting_enabled"`
	}
	if err := decodeJSON(w, r, &req); err != nil || req.AlertingEnabled == nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "alerting_enabled boolean is required")
		return
	}
	st, err := s.store.SetAlertingEnabled(r.Context(), *req.AlertingEnabled)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    map[string]any{"alerting_enabled": st.AlertingEnabled},
		})
	}
	writeJSON(w, http.StatusOK, s.buildSettingsResponse(st))
}

func (s *Server) handleAcknowledgeIncident(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	ackBy := strings.TrimSpace(auth.UsernameFromCtx(r.Context()))
	if ackBy == "" {
		ackBy = "admin"
	}
	inc, err := s.store.AcknowledgeIncident(r.Context(), id, ackBy, time.Now().UTC())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    inc,
		})
	}
	writeJSON(w, http.StatusOK, inc)
}

func (s *Server) handleCloseIncident(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	closedBy := strings.TrimSpace(auth.UsernameFromCtx(r.Context()))
	if closedBy == "" {
		closedBy = "admin"
	}
	inc, err := s.store.CloseIncidentByID(r.Context(), id, closedBy, time.Now().UTC())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if s.incidentState != nil {
		s.incidentState.ClearIncidentState(inc.RuleID, inc.TargetID)
	}
	if s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    inc,
		})
	}
	writeJSON(w, http.StatusOK, inc)
}

func (s *Server) handleClearIncidents(w http.ResponseWriter, r *http.Request) {
	scope := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope")))
	if scope == "" {
		scope = "resolved"
	}
	if scope != "resolved" && scope != "all" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", "scope must be 'resolved' or 'all'")
		return
	}
	deleted, err := s.store.ClearIncidents(r.Context(), scope == "all")
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    map[string]any{"cleared": deleted, "scope": scope},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "scope": scope})
}

// --- Settings ---

type settingsResponse struct {
	RawRetentionDays          int       `json:"raw_retention_days"`
	AggRetentionDays          int       `json:"agg_retention_days"`
	DefaultQuorumMin          int       `json:"default_quorum_min"`
	BrandName                 string    `json:"brand_name"`
	AlertingEnabled           bool      `json:"alerting_enabled"`
	PublicBaseURL             string    `json:"public_base_url"`
	EffectivePublicBaseURL    string    `json:"effective_public_base_url"`
	AlertTimezone             string    `json:"alert_timezone"`
	EffectiveAlertTimezone    string    `json:"effective_alert_timezone"`
	AlertLinkMode             string    `json:"alert_link_mode"`
	ShareLinkTTLHours         int       `json:"share_link_ttl_hours"`
	DefaultConfirmCriticalSec int       `json:"default_confirm_critical_sec"`
	DefaultConfirmWarnSec     int       `json:"default_confirm_warn_sec"`
	DefaultRecoverSec         int       `json:"default_recover_sec"`
	NocTVAllowUnauth          bool      `json:"noc_tv_allow_unauth"`
	NocTVKioskTokenSet        bool      `json:"noc_tv_kiosk_token_set"`
	NocTVKioskTokenHint       string    `json:"noc_tv_kiosk_token_hint"`
	UpdatedAt                 time.Time `json:"updated_at"`
}

func (s *Server) buildSettingsResponse(st db.SystemSettings) settingsResponse {
	effBase := s.effectivePublicBaseURL(st.PublicBaseURL)
	effTZ := strings.TrimSpace(st.AlertTimezone)
	if effTZ == "" {
		effTZ = strings.TrimSpace(os.Getenv("ALERT_TIMEZONE"))
	}
	if effTZ == "" {
		effTZ = strings.TrimSpace(os.Getenv("TZ"))
	}
	if effTZ == "" {
		effTZ = "Asia/Jakarta"
	}

	s.syncRuntimeTVSecurityFromSettings(st)
	allowUnauth, kioskToken := s.effectiveTVSecurity()

	defCrit := st.DefaultConfirmCriticalSec
	defWarn := st.DefaultConfirmWarnSec
	defRec := st.DefaultRecoverSec
	if defCrit == 0 && defWarn == 0 && defRec == 0 && st.UpdatedAt.IsZero() {
		defCrit = 25
		defWarn = 60
		defRec = 45
	}

	alertLinkMode := strings.TrimSpace(st.AlertLinkMode)
	if alertLinkMode != "share" && alertLinkMode != "dashboard" {
		alertLinkMode = "share"
	}
	shareTTLHours := st.ShareLinkTTLHours
	if st.AlertLinkMode == "" && st.ShareLinkTTLHours == 0 && st.UpdatedAt.IsZero() {
		shareTTLHours = 168
	}

	return settingsResponse{
		RawRetentionDays:          st.RawRetentionDays,
		AggRetentionDays:          st.AggRetentionDays,
		DefaultQuorumMin:          st.DefaultQuorumMin,
		BrandName:                 st.BrandName,
		AlertingEnabled:           st.AlertingEnabled,
		PublicBaseURL:             st.PublicBaseURL,
		EffectivePublicBaseURL:    effBase,
		AlertTimezone:             st.AlertTimezone,
		EffectiveAlertTimezone:    effTZ,
		AlertLinkMode:             alertLinkMode,
		ShareLinkTTLHours:         shareTTLHours,
		DefaultConfirmCriticalSec: defCrit,
		DefaultConfirmWarnSec:     defWarn,
		DefaultRecoverSec:         defRec,
		NocTVAllowUnauth:          allowUnauth,
		NocTVKioskTokenSet:        kioskToken != "",
		NocTVKioskTokenHint:       maskSecretHint(kioskToken),
		UpdatedAt:                 st.UpdatedAt,
	}
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.GetSettings(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.buildSettingsResponse(st))
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RawRetentionDays          *int    `json:"raw_retention_days"`
		AggRetentionDays          *int    `json:"agg_retention_days"`
		DefaultQuorumMin          *int    `json:"default_quorum_min"`
		BrandName                 *string `json:"brand_name"`
		AlertingEnabled           *bool   `json:"alerting_enabled"`
		PublicBaseURL             *string `json:"public_base_url"`
		AlertTimezone             *string `json:"alert_timezone"`
		AlertLinkMode             *string `json:"alert_link_mode"`
		ShareLinkTTLHours         *int    `json:"share_link_ttl_hours"`
		DefaultConfirmCriticalSec *int    `json:"default_confirm_critical_sec"`
		DefaultConfirmWarnSec     *int    `json:"default_confirm_warn_sec"`
		DefaultRecoverSec         *int    `json:"default_recover_sec"`
		NocTVAllowUnauth          *bool   `json:"noc_tv_allow_unauth"`
		NocTVKioskToken           *string `json:"noc_tv_kiosk_token"`
		ClearTVKioskToken         bool    `json:"clear_tv_kiosk_token"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid settings payload")
		return
	}

	in := db.SettingsUpdateInput{
		AlertingEnabled:  req.AlertingEnabled,
		NocTVAllowUnauth: req.NocTVAllowUnauth,
	}

	if req.RawRetentionDays != nil {
		if *req.RawRetentionDays < 1 || *req.RawRetentionDays > 90 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "raw_retention_days must be between 1 and 90")
			return
		}
		in.RawRetentionDays = req.RawRetentionDays
	}
	if req.AggRetentionDays != nil {
		if *req.AggRetentionDays < 30 || *req.AggRetentionDays > 3650 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "agg_retention_days must be between 30 and 3650")
			return
		}
		in.AggRetentionDays = req.AggRetentionDays
	}
	if req.DefaultQuorumMin != nil {
		if *req.DefaultQuorumMin < 1 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "default_quorum_min must be >= 1")
			return
		}
		in.DefaultQuorumMin = req.DefaultQuorumMin
	}
	if req.BrandName != nil {
		clean := strings.TrimSpace(*req.BrandName)
		if len(clean) > 80 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "brand_name must be at most 80 characters")
			return
		}
		in.BrandName = &clean
	}
	if req.PublicBaseURL != nil {
		clean := strings.TrimRight(strings.TrimSpace(*req.PublicBaseURL), "/")
		if clean != "" {
			if len(clean) > 256 {
				writeProblem(w, r, http.StatusBadRequest, "validation_error", "public_base_url must be at most 256 characters")
				return
			}
			parsed, err := url.Parse(clean)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				writeProblem(w, r, http.StatusBadRequest, "validation_error", "public_base_url must be a valid http:// or https:// URL")
				return
			}
		}
		in.PublicBaseURL = &clean
	}
	if req.AlertTimezone != nil {
		clean := strings.TrimSpace(*req.AlertTimezone)
		if clean != "" {
			if len(clean) > 64 {
				writeProblem(w, r, http.StatusBadRequest, "validation_error", "alert_timezone must be at most 64 characters")
				return
			}
			if _, err := time.LoadLocation(clean); err != nil {
				writeProblem(w, r, http.StatusBadRequest, "validation_error", "alert_timezone must be a valid IANA timezone (e.g. Asia/Jakarta, UTC)")
				return
			}
		}
		in.AlertTimezone = &clean
	}
	if req.AlertLinkMode != nil {
		clean := strings.ToLower(strings.TrimSpace(*req.AlertLinkMode))
		if clean != "share" && clean != "dashboard" {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "alert_link_mode must be 'share' or 'dashboard'")
			return
		}
		in.AlertLinkMode = &clean
	}
	if req.ShareLinkTTLHours != nil {
		if *req.ShareLinkTTLHours < 0 || *req.ShareLinkTTLHours > 8760 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "share_link_ttl_hours must be between 0 and 8760")
			return
		}
		in.ShareLinkTTLHours = req.ShareLinkTTLHours
	}
	if req.DefaultConfirmCriticalSec != nil {
		if *req.DefaultConfirmCriticalSec < 0 || *req.DefaultConfirmCriticalSec > 3600 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "default_confirm_critical_sec must be between 0 and 3600")
			return
		}
		in.DefaultConfirmCriticalSec = req.DefaultConfirmCriticalSec
	}
	if req.DefaultConfirmWarnSec != nil {
		if *req.DefaultConfirmWarnSec < 0 || *req.DefaultConfirmWarnSec > 3600 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "default_confirm_warn_sec must be between 0 and 3600")
			return
		}
		in.DefaultConfirmWarnSec = req.DefaultConfirmWarnSec
	}
	if req.DefaultRecoverSec != nil {
		if *req.DefaultRecoverSec < 0 || *req.DefaultRecoverSec > 3600 {
			writeProblem(w, r, http.StatusBadRequest, "validation_error", "default_recover_sec must be between 0 and 3600")
			return
		}
		in.DefaultRecoverSec = req.DefaultRecoverSec
	}

	if req.ClearTVKioskToken {
		in.UpdateTVKioskToken = true
		in.NocTVKioskTokenEnc = []byte{}
	} else if req.NocTVKioskToken != nil {
		cleanTok := strings.TrimSpace(*req.NocTVKioskToken)
		if cleanTok != "" {
			if len(cleanTok) < 8 || len(cleanTok) > 128 {
				writeProblem(w, r, http.StatusBadRequest, "validation_error", "noc_tv_kiosk_token must be between 8 and 128 characters")
				return
			}
			enc, err := auth.EncryptAESGCM(s.aesKey, []byte(cleanTok))
			if err != nil {
				writeProblem(w, r, http.StatusInternalServerError, "encrypt_error", "Failed to encrypt TV kiosk token")
				return
			}
			in.UpdateTVKioskToken = true
			in.NocTVKioskTokenEnc = enc
		}
	}

	st, err := s.store.UpdateSettings(r.Context(), in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	if req.AlertingEnabled != nil && s.hub != nil {
		s.hub.BroadcastUI("matrix", protocol.LiveEvent{
			Type:    "incident_update",
			Channel: "matrix",
			Data:    map[string]any{"alerting_enabled": st.AlertingEnabled},
		})
	}
	writeJSON(w, http.StatusOK, s.buildSettingsResponse(st))
}

// --- TV Display Presets ---

type tvPresetRequest struct {
	Slug      string          `json:"slug"`
	Name      string          `json:"name"`
	Config    json.RawMessage `json:"config"`
	IsDefault bool            `json:"is_default"`
}

func slugifyPresetName(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
		if b.Len() >= 48 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func isValidPresetSlug(slug string) bool {
	if len(slug) < 1 || len(slug) > 64 {
		return false
	}
	for i, r := range slug {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && r != '-' {
			return false
		}
	}
	return slug[len(slug)-1] != '-'
}

func validateTVPresetRequest(req tvPresetRequest) (db.TVPresetInput, string) {
	name := strings.TrimSpace(req.Name)
	if len(name) < 1 || len(name) > 80 {
		return db.TVPresetInput{}, "Preset name must be 1..80 characters"
	}
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	if slug == "" {
		slug = slugifyPresetName(name)
	}
	if !isValidPresetSlug(slug) {
		return db.TVPresetInput{}, "Preset slug must use lowercase letters, digits, and hyphens (1..64 chars)"
	}
	cfgBytes := req.Config
	if len(cfgBytes) == 0 {
		cfgBytes = json.RawMessage(`{}`)
	}
	if len(cfgBytes) > 32768 {
		return db.TVPresetInput{}, "Preset config exceeds 32KB limit"
	}
	var obj map[string]any
	if err := json.Unmarshal(cfgBytes, &obj); err != nil || obj == nil {
		return db.TVPresetInput{}, "Preset config must be a valid JSON object"
	}
	return db.TVPresetInput{
		Slug:      slug,
		Name:      name,
		Config:    cfgBytes,
		IsDefault: req.IsDefault,
	}, ""
}

func (s *Server) handleListTVPresets(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeTVRequest(w, r) {
		return
	}
	presets, err := s.store.ListTVPresets(r.Context())
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, presets)
}

func (s *Server) handleCreateTVPreset(w http.ResponseWriter, r *http.Request) {
	var req tvPresetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid TV preset payload")
		return
	}
	in, errMsg := validateTVPresetRequest(req)
	if errMsg != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	p, err := s.store.CreateTVPreset(r.Context(), in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleUpdateTVPreset(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	var req tvPresetRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid TV preset payload")
		return
	}
	in, errMsg := validateTVPresetRequest(req)
	if errMsg != "" {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", errMsg)
		return
	}
	p, err := s.store.UpdateTVPreset(r.Context(), id, in)
	if err != nil {
		handleStoreErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteTVPreset(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUUIDParam(w, r, "id")
	if !ok {
		return
	}
	if err := s.store.DeleteTVPreset(r.Context(), id); err != nil {
		handleStoreErr(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
