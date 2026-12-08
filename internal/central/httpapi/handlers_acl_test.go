package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"smoker/internal/central/auth"
	"smoker/internal/central/config"
	"smoker/internal/central/db"
)

// aclFakeStore extends fakeStore with SecurityACLStore persistence for RBAC / IP ACL tests.
type aclFakeStore struct {
	*fakeStore
	acl db.SecurityACLSettings
}

func (s *aclFakeStore) GetAdminConfig(context.Context) (db.AdminUser, error) {
	return db.AdminUser{Username: "admin", PasswordHash: s.adminHash, SessionVersion: 1}, nil
}

func (s *aclFakeStore) GetSecurityACLSettings(context.Context) (db.SecurityACLSettings, error) {
	return s.acl, nil
}

func (s *aclFakeStore) UpdateSecurityACLSettings(_ context.Context, in db.SecurityACLUpdateInput) (db.SecurityACLSettings, error) {
	prev := s.acl
	next := prev
	next.IPACLEnabled = in.IPACLEnabled
	next.WebAllowCIDRs = in.WebAllowCIDRs
	next.TVACLMode = in.TVACLMode
	next.TVAllowCIDRs = in.TVAllowCIDRs
	next.ProbeACLMode = in.ProbeACLMode
	next.ProbeAllowCIDRs = in.ProbeAllowCIDRs
	next.AllowPublicShare = in.AllowPublicShare
	next.SubUserEnabled = in.SubUserEnabled
	next.SubUsername = in.SubUsername
	next.SubRole = in.SubRole
	if in.UpdateSubPassword {
		next.SubPasswordHash = in.SubPasswordHash
	}
	if next.SubSessionVersion < 1 {
		next.SubSessionVersion = 1
	}
	if prev.SubUserEnabled != next.SubUserEnabled || prev.SubUsername != next.SubUsername ||
		prev.SubRole != next.SubRole || in.UpdateSubPassword {
		next.SubSessionVersion++
	}
	next.UpdatedAt = time.Now().UTC()
	s.acl = next
	return next, nil
}

func newACLTestRouter(t *testing.T, subRole string) (http.Handler, *aclFakeStore) {
	t.Helper()
	adminHash, err := auth.HashPassword("admin-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	subHash, err := auth.HashPassword("ops-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	st := &aclFakeStore{
		fakeStore: &fakeStore{adminHash: adminHash},
		acl: db.SecurityACLSettings{
			TVACLMode:         "follow_web",
			ProbeACLMode:      "any",
			AllowPublicShare:  true,
			WebAllowCIDRs:     []string{},
			TVAllowCIDRs:      []string{},
			ProbeAllowCIDRs:   []string{},
			SubUserEnabled:    true,
			SubUsername:       "ops-noc",
			SubPasswordHash:   subHash,
			SubRole:           subRole,
			SubSessionVersion: 1,
		},
	}
	router := NewRouter(Dependencies{
		Config: config.CentralConfig{JWTSecret: "test-jwt-secret-acl-rbac-32-characters"},
		Store:  st,
		Hub:    &fakeHub{},
	})
	return router, st
}

func loginAs(t *testing.T, router http.Handler, username, password string) (*http.Cookie, map[string]string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s expected 200, got %d: %s", username, rec.Code, rec.Body.String())
	}
	var resp map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			return c, resp
		}
	}
	t.Fatalf("login %s did not set session cookie", username)
	return nil, nil
}

func doReq(router http.Handler, method, path string, cookie *http.Cookie, body any) *httptest.ResponseRecorder {
	var rdr *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestRBACReadOnlyUserIsViewOnly(t *testing.T) {
	t.Parallel()
	router, _ := newACLTestRouter(t, auth.RoleReadOnly)

	cookie, resp := loginAs(t, router, "ops-noc", "ops-pass-123")
	if resp["role"] != auth.RoleReadOnly || resp["default_route"] != "/tv" {
		t.Fatalf("expected readonly role with /tv default route, got %+v", resp)
	}

	for _, path := range []string{"/api/auth/me", "/api/targets", "/api/probes", "/api/alerts/incidents", "/api/matrix", "/api/tv/matrix"} {
		if rec := doReq(router, http.MethodGet, path, cookie, nil); rec.Code != http.StatusOK {
			t.Fatalf("readonly GET %s expected 200, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	targetID := "00000000-0000-0000-0000-000000000001"
	forbidden := []struct{ method, path string }{
		{http.MethodPost, "/api/targets"},
		{http.MethodPost, "/api/targets/" + targetID + "/mute"},
		{http.MethodPost, "/api/targets/" + targetID + "/mtr/run"},
		{http.MethodPost, "/api/targets/" + targetID + "/share-link"},
		{http.MethodPost, "/api/alerts/incidents/" + targetID + "/ack"},
		{http.MethodPost, "/api/probes"},
		{http.MethodGet, "/api/settings"},
		{http.MethodGet, "/api/settings/acl"},
		{http.MethodPut, "/api/alerts/status"},
	}
	for _, f := range forbidden {
		if rec := doReq(router, f.method, f.path, cookie, map[string]any{}); rec.Code != http.StatusForbidden {
			t.Fatalf("readonly %s %s expected 403, got %d", f.method, f.path, rec.Code)
		}
	}
	if rec := doReq(router, http.MethodPost, "/api/tv/targets/"+targetID+"/mtr/run", cookie, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("readonly TV manual MTR expected 403, got %d", rec.Code)
	}

	var matrix map[string]any
	rec := doReq(router, http.MethodGet, "/api/tv/matrix", cookie, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &matrix)
	if matrix["is_admin"] != false || matrix["can_run_mtr"] != false || matrix["role"] != auth.RoleReadOnly {
		t.Fatalf("unexpected readonly TV matrix flags: is_admin=%v can_run_mtr=%v role=%v", matrix["is_admin"], matrix["can_run_mtr"], matrix["role"])
	}
}

func TestRBACOperatorCanManageTargetsAndAlertsOnly(t *testing.T) {
	t.Parallel()
	router, _ := newACLTestRouter(t, auth.RoleOperator)

	cookie, resp := loginAs(t, router, "ops-noc", "ops-pass-123")
	if resp["role"] != auth.RoleOperator || resp["default_route"] != "/tv" {
		t.Fatalf("expected operator role with /tv default route, got %+v", resp)
	}

	targetID := "00000000-0000-0000-0000-000000000001"
	// Operator passes RBAC on operational routes (handler may still return 400/404 for missing fixtures).
	allowed := []struct{ method, path string }{
		{http.MethodPost, "/api/targets"},
		{http.MethodPost, "/api/targets/" + targetID + "/mute"},
		{http.MethodPost, "/api/targets/" + targetID + "/mtr/run"},
		{http.MethodPost, "/api/alerts/incidents/" + targetID + "/ack"},
		{http.MethodPost, "/api/alerts/rules"},
		{http.MethodPost, "/api/tv/targets/" + targetID + "/mtr/run"},
	}
	for _, a := range allowed {
		rec := doReq(router, a.method, a.path, cookie, map[string]any{})
		if rec.Code == http.StatusForbidden || rec.Code == http.StatusUnauthorized {
			t.Fatalf("operator %s %s expected RBAC pass, got %d: %s", a.method, a.path, rec.Code, rec.Body.String())
		}
	}

	forbidden := []struct{ method, path string }{
		{http.MethodPost, "/api/targets/presets"},
		{http.MethodPost, "/api/targets/" + targetID + "/simulate"},
		{http.MethodPost, "/api/probes"},
		{http.MethodPost, "/api/alerts/channels"},
		{http.MethodPut, "/api/alerts/status"},
		{http.MethodDelete, "/api/alerts/incidents"},
		{http.MethodPost, "/api/tv/presets"},
		{http.MethodPut, "/api/settings/acl"},
		{http.MethodPut, "/api/auth/password"},
	}
	for _, f := range forbidden {
		if rec := doReq(router, f.method, f.path, cookie, map[string]any{}); rec.Code != http.StatusForbidden {
			t.Fatalf("operator %s %s expected 403, got %d", f.method, f.path, rec.Code)
		}
	}

	var matrix map[string]any
	rec := doReq(router, http.MethodGet, "/api/matrix", cookie, nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &matrix)
	if matrix["is_admin"] != false || matrix["can_run_mtr"] != true {
		t.Fatalf("unexpected operator matrix flags: %v / %v", matrix["is_admin"], matrix["can_run_mtr"])
	}
}

func TestACLSettingsUpdateRevokesSubUserSessionAndBlocksSelfLockout(t *testing.T) {
	t.Parallel()
	router, _ := newACLTestRouter(t, auth.RoleOperator)

	adminCookie, adminResp := loginAs(t, router, "admin", "admin-pass-123")
	if adminResp["role"] != auth.RoleAdmin || adminResp["default_route"] != "/" {
		t.Fatalf("expected admin default route '/', got %+v", adminResp)
	}
	opCookie, _ := loginAs(t, router, "ops-noc", "ops-pass-123")

	// Unknown user -> generic 401 (dummy bcrypt executed)
	body, _ := json.Marshal(map[string]string{"username": "ghost", "password": "whatever-123"})
	reqGhost := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
	recGhost := httptest.NewRecorder()
	router.ServeHTTP(recGhost, reqGhost)
	if recGhost.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unknown user, got %d", recGhost.Code)
	}

	// GET ACL as admin returns detected IP and never leaks password hash
	recGet := doReq(router, http.MethodGet, "/api/settings/acl", adminCookie, nil)
	if recGet.Code != http.StatusOK || strings.Contains(recGet.Body.String(), "$2a$") {
		t.Fatalf("unexpected GET acl response %d: %s", recGet.Code, recGet.Body.String())
	}
	var got aclSettingsResponse
	_ = json.Unmarshal(recGet.Body.Bytes(), &got)
	if got.DetectedClientIP != "192.0.2.1" || !got.SubPasswordSet || got.SubRole != auth.RoleOperator {
		t.Fatalf("unexpected ACL GET payload: %+v", got)
	}

	// Anti-lockout: enabling IP ACL without covering the admin IP (192.0.2.1) -> 422
	recLock := doReq(router, http.MethodPut, "/api/settings/acl", adminCookie, map[string]any{
		"ip_acl_enabled":   true,
		"web_allow_cidrs":  []string{"10.0.0.0/8"},
		"tv_acl_mode":      "follow_web",
		"probe_acl_mode":   "any",
		"sub_user_enabled": true,
		"sub_username":     "ops-noc",
		"sub_role":         "operator",
	})
	if recLock.Code != http.StatusUnprocessableEntity || !strings.Contains(recLock.Body.String(), "self_lockout_prevented") {
		t.Fatalf("expected 422 self_lockout_prevented, got %d: %s", recLock.Code, recLock.Body.String())
	}

	// Username colliding with admin -> 422
	recDup := doReq(router, http.MethodPut, "/api/settings/acl", adminCookie, map[string]any{
		"sub_user_enabled": true,
		"sub_username":     "ADMIN",
		"sub_role":         "readonly",
	})
	if recDup.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for sub_username colliding with admin, got %d", recDup.Code)
	}

	// Downgrade operator -> readonly revokes existing operator session immediately
	recRole := doReq(router, http.MethodPut, "/api/settings/acl", adminCookie, map[string]any{
		"ip_acl_enabled":   true,
		"web_allow_cidrs":  []string{"192.0.2.0/24"},
		"tv_acl_mode":      "follow_web",
		"probe_acl_mode":   "any",
		"sub_user_enabled": true,
		"sub_username":     "ops-noc",
		"sub_role":         "readonly",
	})
	if recRole.Code != http.StatusOK {
		t.Fatalf("expected 200 on ACL update, got %d: %s", recRole.Code, recRole.Body.String())
	}
	if rec := doReq(router, http.MethodGet, "/api/auth/me", opCookie, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected revoked operator session 401, got %d", rec.Code)
	}
	if rec := doReq(router, http.MethodGet, "/api/auth/me", adminCookie, nil); rec.Code != http.StatusOK {
		t.Fatalf("expected admin session still valid, got %d", rec.Code)
	}

	// IP ACL now active: request from outside 192.0.2.0/24 -> 403 ip_acl_denied; healthz always public
	reqOutside := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	reqOutside.RemoteAddr = "198.51.100.77:5555"
	reqOutside.AddCookie(adminCookie)
	recOutside := httptest.NewRecorder()
	router.ServeHTTP(recOutside, reqOutside)
	if recOutside.Code != http.StatusForbidden || !strings.Contains(recOutside.Body.String(), "ip_acl_denied") {
		t.Fatalf("expected 403 ip_acl_denied from outside IP, got %d: %s", recOutside.Code, recOutside.Body.String())
	}
	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqHealth.RemoteAddr = "198.51.100.77:5555"
	recHealth := httptest.NewRecorder()
	router.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK {
		t.Fatalf("expected /healthz always public, got %d", recHealth.Code)
	}
}

func TestCSRFMutationGuardRejectsCrossOrigin(t *testing.T) {
	t.Parallel()
	router, _ := newACLTestRouter(t, auth.RoleOperator)
	adminCookie, _ := loginAs(t, router, "admin", "admin-pass-123")

	req := httptest.NewRequest(http.MethodPut, "/api/alerts/status", strings.NewReader(`{"enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example.com")
	req.AddCookie(adminCookie)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "origin_forbidden") {
		t.Fatalf("expected 403 origin_forbidden for cross-origin mutation, got %d: %s", rec.Code, rec.Body.String())
	}

	reqSFS := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	reqSFS.Header.Set("Sec-Fetch-Site", "cross-site")
	recSFS := httptest.NewRecorder()
	router.ServeHTTP(recSFS, reqSFS)
	if recSFS.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Sec-Fetch-Site cross-site mutation, got %d", recSFS.Code)
	}
}
