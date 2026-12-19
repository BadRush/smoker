package auth

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestShouldUseSecureCookie(t *testing.T) {
	t.Parallel()

	plainReq := httptest.NewRequest("GET", "http://smoker.local/", nil)
	if ShouldUseSecureCookie("auto", plainReq) {
		t.Fatalf("expected auto + plain HTTP without X-Forwarded-Proto to be false")
	}

	proxyTLSReq := httptest.NewRequest("GET", "http://gateway/", nil)
	proxyTLSReq.Header.Set("X-Forwarded-Proto", "https")
	if !ShouldUseSecureCookie("auto", proxyTLSReq) {
		t.Fatalf("expected auto + X-Forwarded-Proto=https to be true")
	}

	directTLSReq := httptest.NewRequest("GET", "https://smoker.local/", nil)
	directTLSReq.TLS = &tls.ConnectionState{}
	if !ShouldUseSecureCookie("auto", directTLSReq) {
		t.Fatalf("expected auto + r.TLS to be true")
	}

	if ShouldUseSecureCookie("false", proxyTLSReq) {
		t.Fatalf("expected forced false to override X-Forwarded-Proto")
	}
	if !ShouldUseSecureCookie("true", plainReq) {
		t.Fatalf("expected forced true to return true")
	}

	// Untrusted public client cannot spoof X-Forwarded-Proto: https
	trusted := DefaultTrustedProxyMatcher()
	untrustedSpoof := httptest.NewRequest("GET", "http://smoker.local/", nil)
	untrustedSpoof.RemoteAddr = "198.51.100.9:51234"
	untrustedSpoof.Header.Set("X-Forwarded-Proto", "https")
	if ShouldUseSecureCookieWithTrust("auto", untrustedSpoof, trusted) {
		t.Fatalf("expected untrusted client spoofing X-Forwarded-Proto=https to be ignored")
	}

	trustedProxy := httptest.NewRequest("GET", "http://smoker.local/", nil)
	trustedProxy.RemoteAddr = "172.18.0.5:41234"
	trustedProxy.Header.Set("X-Forwarded-Proto", "https")
	if !ShouldUseSecureCookieWithTrust("auto", trustedProxy, trusted) {
		t.Fatalf("expected trusted proxy X-Forwarded-Proto=https to enable secure cookie")
	}
}

func TestClientIPPrecedenceAndAntiSpoofing(t *testing.T) {
	t.Parallel()

	trusted := DefaultTrustedProxyMatcher()

	req := httptest.NewRequest("POST", "/api/auth/login", nil)
	req.RemoteAddr = "172.18.0.5:43210"
	req.Header.Set("X-Real-IP", "10.0.0.2")
	req.Header.Set("X-Forwarded-For", "198.51.100.4, 10.0.0.2")
	req.Header.Set("CF-Connecting-IP", "2001:db8::42")

	// By default (non-tunnel mode), CF-Connecting-IP MUST NOT be trusted even through local gateway!
	if got := ClientIP(req, trusted); got != "198.51.100.4" {
		t.Fatalf("ClientIP with untrusted CF-Connecting-IP = %q, want 198.51.100.4", got)
	}

	// Only when Cloudflare Tunnel mode is active does ClientIP honor CF-Connecting-IP
	trusted.SetTrustCloudflare(true)
	if got := ClientIP(req, trusted); got != "2001:db8::42" {
		t.Fatalf("ClientIP with TrustCloudflare=true = %q, want 2001:db8::42", got)
	}
	trusted.SetTrustCloudflare(false)

	req.Header.Del("CF-Connecting-IP")
	if got := ClientIP(req, trusted); got != "198.51.100.4" {
		t.Fatalf("ClientIP with right-to-left X-Forwarded-For = %q, want 198.51.100.4", got)
	}

	// Right-to-left XFF blocks left-most spoofed IP when proxy appends real client IP
	req.Header.Set("X-Forwarded-For", "6.6.6.6, 203.0.113.9, 10.0.0.2")
	if got := ClientIP(req, trusted); got != "203.0.113.9" {
		t.Fatalf("ClientIP right-to-left spoof defense = %q, want 203.0.113.9", got)
	}

	req.Header.Del("X-Forwarded-For")
	if got := ClientIP(req, trusted); got != "10.0.0.2" {
		t.Fatalf("ClientIP with X-Real-IP = %q, want 10.0.0.2", got)
	}

	req.Header.Del("X-Real-IP")
	if got := ClientIP(req, trusted); got != "172.18.0.5" {
		t.Fatalf("ClientIP with RemoteAddr = %q, want 172.18.0.5", got)
	}

	// Direct untrusted attacker sending rotating CF-Connecting-IP / X-Forwarded-For MUST be rate-limited by real RemoteAddr
	limiter := NewLoginRateLimiter(2, time.Minute)
	now := time.Now().UTC()
	for i := 0; i < 2; i++ {
		att := httptest.NewRequest("POST", "/api/auth/login", nil)
		att.RemoteAddr = "198.51.100.77:5555"
		att.Header.Set("CF-Connecting-IP", "203.0.113."+string(rune('1'+i)))
		att.Header.Set("X-Forwarded-For", "198.18.0."+string(rune('1'+i)))
		if !limiter.Allow(att, now) {
			t.Fatalf("expected attempt %d to be allowed", i+1)
		}
	}
	attBlocked := httptest.NewRequest("POST", "/api/auth/login", nil)
	attBlocked.RemoteAddr = "198.51.100.77:5556"
	attBlocked.Header.Set("CF-Connecting-IP", "203.0.113.99")
	attBlocked.Header.Set("X-Forwarded-For", "198.18.0.99")
	if limiter.Allow(attBlocked, now) {
		t.Fatalf("expected spoofed headers from untrusted IP to be ignored and rate-limited")
	}
}

func TestIsAllowedOriginAndMutationOrigin(t *testing.T) {
	t.Parallel()

	allowed := []string{"smoker.isp.co.id", "noc.isp.co.id"}

	if !IsAllowedOrigin("", "smoker.isp.co.id", allowed) {
		t.Fatalf("empty origin should be allowed")
	}
	if !IsAllowedOrigin("https://smoker.isp.co.id", "smoker.isp.co.id", allowed) {
		t.Fatalf("same-origin canonical domain should be allowed")
	}
	if !IsAllowedOrigin("https://noc.isp.co.id", "127.0.0.1:8080", allowed) {
		t.Fatalf("configured alias domain should be allowed")
	}
	if !IsAllowedOrigin("http://10.10.0.5:8080", "10.10.0.5:8080", allowed) {
		t.Fatalf("exact same host:port should be allowed")
	}
	if IsAllowedOrigin("https://evil.example.com", "smoker.isp.co.id", allowed) {
		t.Fatalf("cross-origin evil domain must be rejected")
	}
	if IsAllowedOrigin("https://smoker.isp.co.id.evil.com", "smoker.isp.co.id", allowed) {
		t.Fatalf("suffix-spoofed domain must be rejected")
	}

	reqBad := httptest.NewRequest("PUT", "https://smoker.isp.co.id/api/settings/domain", nil)
	reqBad.Header.Set("Origin", "https://attacker.tld")
	if IsAllowedMutationOrigin(reqBad, allowed) {
		t.Fatalf("cross-origin mutation must be rejected")
	}

	reqGood := httptest.NewRequest("PUT", "https://smoker.isp.co.id/api/settings/domain", nil)
	reqGood.Header.Set("Origin", "https://smoker.isp.co.id")
	if !IsAllowedMutationOrigin(reqGood, allowed) {
		t.Fatalf("same-origin mutation must be allowed")
	}
}

func TestRoleSessionTokenAndACLEvaluator(t *testing.T) {
	t.Parallel()

	secret := "test-role-jwt-secret-minimum-32-chars"
	now := time.Now().UTC()
	tok, err := SignRoleSessionToken(secret, "noc-viewer", RoleReadOnly, 3, time.Hour, now)
	if err != nil {
		t.Fatalf("SignRoleSessionToken: %v", err)
	}
	claims, err := VerifyRoleSessionToken(secret, tok)
	if err != nil {
		t.Fatalf("VerifyRoleSessionToken: %v", err)
	}
	if claims.Username != "noc-viewer" || claims.Role != RoleReadOnly || claims.SessionVersion != 3 {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if DefaultRouteForRole(RoleReadOnly) != "/tv" || DefaultRouteForRole(RoleOperator) != "/tv" || DefaultRouteForRole(RoleAdmin) != "/" {
		t.Fatalf("unexpected DefaultRouteForRole mapping")
	}

	trusted := DefaultTrustedProxyMatcher()
	acl := NewACLEvaluator()
	if err := acl.SetPolicy(ACLPolicy{
		IPACLEnabled:     true,
		WebAllowCIDRs:    []string{"203.0.113.0/24", "10.10.0.5"},
		TVACLMode:        "custom",
		TVAllowCIDRs:     []string{"198.51.100.10"},
		ProbeACLMode:     "custom",
		ProbeAllowCIDRs:  []string{"192.0.2.88"},
		AllowPublicShare: true,
	}); err != nil {
		t.Fatalf("SetPolicy failed: %v", err)
	}

	mkReq := func(path, clientIP string) *http.Request {
		r := httptest.NewRequest("GET", path, nil)
		r.RemoteAddr = "172.18.0.5:12345"
		r.Header.Set("X-Forwarded-For", clientIP)
		return r
	}

	if !acl.AllowRequest(mkReq("/api/settings", "203.0.113.42"), trusted) {
		t.Fatalf("expected office CIDR to access Web/API")
	}
	if acl.AllowRequest(mkReq("/api/settings", "198.51.100.10"), trusted) {
		t.Fatalf("expected TV-only IP to be blocked from /api/settings")
	}
	if !acl.AllowRequest(mkReq("/api/tv/matrix", "198.51.100.10"), trusted) {
		t.Fatalf("expected TV CIDR to access /api/tv/matrix")
	}
	if acl.AllowRequest(mkReq("/ws/probe", "203.0.113.42"), trusted) {
		t.Fatalf("expected non-probe IP to be blocked from /ws/probe in custom mode")
	}
	if !acl.AllowRequest(mkReq("/ws/probe", "192.0.2.88"), trusted) {
		t.Fatalf("expected allowed probe IP on /ws/probe")
	}
	if !acl.AllowRequest(mkReq("/share/tok123", "8.8.8.8"), trusted) || !acl.AllowRequest(mkReq("/_next/static/chunk.js", "8.8.8.8"), trusted) {
		t.Fatalf("expected public share link and Next.js static bundles to pass ACL")
	}

	// Loopback escape hatch always bypasses ACL
	loopReq := mkReq("/api/settings", "8.8.8.8")
	loopReq.Header.Set(LoopbackBypassHeader, "1")
	if !acl.AllowRequest(loopReq, trusted) {
		t.Fatalf("expected trusted loopback bypass header to pass ACL")
	}
}

func TestRoleAuthFailClosed(t *testing.T) {
	t.Parallel()

	if got := RoleFromCtx(context.Background()); got != "" {
		t.Fatalf("RoleFromCtx(empty) = %q, want empty string (fail-closed)", got)
	}
	if got := RoleFromCtx(WithRole(context.Background(), "")); got != "" {
		t.Fatalf("RoleFromCtx(WithRole empty) = %q, want empty string", got)
	}
	if got := RoleFromCtx(WithRole(context.Background(), "superuser")); got != "" {
		t.Fatalf("RoleFromCtx(WithRole invalid) = %q, want empty string", got)
	}
	if got := RoleFromCtx(WithRole(context.Background(), RoleOperator)); got != RoleOperator {
		t.Fatalf("RoleFromCtx(WithRole operator) = %q, want operator", got)
	}

	secret := "test-fail-closed-jwt-secret-min-32-chars"
	now := time.Now().UTC()
	if _, err := SignRoleSessionToken(secret, "admin", "", 1, time.Hour, now); err == nil {
		t.Fatalf("expected SignRoleSessionToken to reject empty role")
	}
	if _, err := SignRoleSessionToken(secret, "admin", "invalid-role", 1, time.Hour, now); err == nil {
		t.Fatalf("expected SignRoleSessionToken to reject invalid role")
	}

	// Legacy or crafted JWT missing the role claim MUST be rejected (no fail-open to admin).
	missingRoleTok := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{
		Username:       "admin",
		Role:           "",
		SessionVersion: 1,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   "admin",
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
		},
	})
	signed, err := missingRoleTok.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign legacy token: %v", err)
	}
	if _, err := VerifyRoleSessionToken(secret, signed); err == nil {
		t.Fatalf("expected VerifyRoleSessionToken to reject JWT missing role claim")
	}
}
