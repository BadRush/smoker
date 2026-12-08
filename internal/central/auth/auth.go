package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	SessionCookieName = "smoker_session"
	TVKioskCookieName = "smoker_tv_kiosk"

	RoleAdmin    = "admin"
	RoleOperator = "operator"
	RoleReadOnly = "readonly"
)

type ctxKey string

const (
	usernameCtxKey ctxKey = "smoker_username"
	roleCtxKey     ctxKey = "smoker_role"
)

var (
	ErrUnauthorized   = errors.New("unauthorized")
	dummyPasswordHash []byte
)

func init() {
	h, err := bcrypt.GenerateFromPassword([]byte("smoker_dummy_constant_time_pw"), 12)
	if err == nil {
		dummyPasswordHash = h
	}
}

// CheckDummyPassword performs a constant-time bcrypt work factor check to prevent username timing enumeration.
func CheckDummyPassword(password string) {
	if len(dummyPasswordHash) > 0 {
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(password))
	}
}

func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", fmt.Errorf("password must be at least 8 characters")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func CheckPassword(hash, password string) error {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
}

func GenerateProbeToken() (plaintext string, sha256Hex string, err error) {
	buf := make([]byte, 32)
	if _, err = rand.Read(buf); err != nil {
		return "", "", err
	}
	plaintext = "smk_live_" + base64.RawURLEncoding.EncodeToString(buf)
	return plaintext, HashProbeToken(plaintext), nil
}

func HashProbeToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func ConstantTimeEqualHex(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func VerifyTVKioskToken(expected, candidate string) bool {
	exp := strings.TrimSpace(expected)
	cand := strings.TrimSpace(candidate)
	if exp == "" || len(exp) != len(cand) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(exp), []byte(cand)) == 1
}

type Claims struct {
	Username       string `json:"username"`
	Role           string `json:"role,omitempty"`
	SessionVersion int    `json:"ver,omitempty"`
	jwt.RegisteredClaims
}

func NormalizeRole(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleAdmin:
		return RoleAdmin
	case RoleOperator:
		return RoleOperator
	case RoleReadOnly:
		return RoleReadOnly
	default:
		return ""
	}
}

func DefaultRouteForRole(role string) string {
	if NormalizeRole(role) == RoleAdmin {
		return "/"
	}
	return "/tv"
}

func SignSessionToken(secret, username string, ttl time.Duration, now time.Time) (string, error) {
	return SignRoleSessionToken(secret, username, RoleAdmin, 1, ttl, now)
}

func SignRoleSessionToken(secret, username, role string, sessionVersion int, ttl time.Duration, now time.Time) (string, error) {
	normRole := NormalizeRole(role)
	if normRole == "" {
		normRole = RoleAdmin
	}
	if sessionVersion < 1 {
		sessionVersion = 1
	}
	claims := Claims{
		Username:       username,
		Role:           normRole,
		SessionVersion: sessionVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   username,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			Issuer:    "smoker-central",
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return tok.SignedString([]byte(secret))
}

func VerifySessionToken(secret, tokenStr string) (string, error) {
	claims, err := VerifyRoleSessionToken(secret, tokenStr)
	if err != nil {
		return "", err
	}
	return claims.Username, nil
}

func VerifyRoleSessionToken(secret, tokenStr string) (Claims, error) {
	var zero Claims
	tok, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return []byte(secret), nil
	})
	if err != nil || !tok.Valid {
		return zero, ErrUnauthorized
	}
	claims, ok := tok.Claims.(*Claims)
	if !ok || strings.TrimSpace(claims.Username) == "" {
		return zero, ErrUnauthorized
	}
	if claims.Role == "" {
		claims.Role = RoleAdmin
	} else if NormalizeRole(claims.Role) == "" {
		return zero, ErrUnauthorized
	} else {
		claims.Role = NormalizeRole(claims.Role)
	}
	if claims.SessionVersion < 1 {
		claims.SessionVersion = 1
	}
	return *claims, nil
}

func WithUsername(ctx context.Context, username string) context.Context {
	return context.WithValue(ctx, usernameCtxKey, username)
}

func UsernameFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(usernameCtxKey).(string)
	return v
}

func WithRole(ctx context.Context, role string) context.Context {
	norm := NormalizeRole(role)
	if norm == "" {
		norm = RoleAdmin
	}
	return context.WithValue(ctx, roleCtxKey, norm)
}

func RoleFromCtx(ctx context.Context) string {
	v, _ := ctx.Value(roleCtxKey).(string)
	if v == "" {
		return RoleAdmin
	}
	return v
}

// DefaultTrustedProxyCIDRs returns RFC 1918 / loopback / ULA prefixes used by Docker bridge networks and local reverse proxies.
func DefaultTrustedProxyCIDRs() []string {
	return []string{
		"127.0.0.1/32",
		"::1/128",
		"10.0.0.0/8",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"fc00::/7",
	}
}

// TrustedProxyMatcher evaluates whether an HTTP connection originates from a trusted reverse proxy CIDR.
type TrustedProxyMatcher struct {
	mu              sync.RWMutex
	raw             []string
	prefixes        []netip.Prefix
	trustCloudflare bool
}

func DefaultTrustedProxyMatcher() *TrustedProxyMatcher {
	m, _ := NewTrustedProxyMatcher(DefaultTrustedProxyCIDRs())
	return m
}

func NewTrustedProxyMatcher(cidrs []string) (*TrustedProxyMatcher, error) {
	m := &TrustedProxyMatcher{}
	if err := m.SetCIDRs(cidrs); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *TrustedProxyMatcher) SetCIDRs(cidrs []string) error {
	parsed := make([]netip.Prefix, 0, len(cidrs))
	cleaned := make([]string, 0, len(cidrs))
	for _, raw := range cidrs {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if !strings.Contains(s, "/") {
			addr, err := netip.ParseAddr(s)
			if err != nil {
				return fmt.Errorf("invalid trusted proxy IP/CIDR %q: %w", s, err)
			}
			bits := 32
			if addr.Is6() {
				bits = 128
			}
			p := netip.PrefixFrom(addr.Unmap(), bits)
			parsed = append(parsed, p)
			cleaned = append(cleaned, p.String())
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return fmt.Errorf("invalid trusted proxy CIDR %q: %w", s, err)
		}
		p = p.Masked()
		parsed = append(parsed, p)
		cleaned = append(cleaned, p.String())
	}

	m.mu.Lock()
	m.raw = cleaned
	m.prefixes = parsed
	m.mu.Unlock()
	return nil
}

func (m *TrustedProxyMatcher) CIDRs() []string {
	if m == nil {
		return DefaultTrustedProxyCIDRs()
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, len(m.raw))
	copy(out, m.raw)
	return out
}

func (m *TrustedProxyMatcher) SetTrustCloudflare(allow bool) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.trustCloudflare = allow
	m.mu.Unlock()
}

func (m *TrustedProxyMatcher) TrustCloudflare() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.trustCloudflare
}

func (m *TrustedProxyMatcher) IsTrustedIP(addr netip.Addr) bool {
	if m == nil || !addr.IsValid() {
		return false
	}
	a := addr.Unmap()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func (m *TrustedProxyMatcher) IsTrustedAddr(remoteAddr string) bool {
	addr, ok := parseRemoteAddrIP(remoteAddr)
	if !ok {
		return false
	}
	return m.IsTrustedIP(addr)
}

func parseRemoteAddrIP(remoteAddr string) (netip.Addr, bool) {
	host := strings.TrimSpace(remoteAddr)
	if host == "" {
		return netip.Addr{}, false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.Trim(host, "[]"))
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func ShouldUseSecureCookie(mode string, r *http.Request) bool {
	return ShouldUseSecureCookieWithTrust(mode, r, nil)
}

func ShouldUseSecureCookieWithTrust(mode string, r *http.Request, trusted *TrustedProxyMatcher) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "true":
		return true
	case "false":
		return false
	default:
		if r.TLS != nil {
			return true
		}
		if trusted != nil && !trusted.IsTrustedAddr(r.RemoteAddr) {
			return false
		}
		proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
		// In multi-hop chains, take the rightmost/outermost normalized value if comma-separated.
		if idx := strings.IndexByte(proto, ','); idx >= 0 {
			proto = strings.TrimSpace(proto[:idx])
		}
		return proto == "https"
	}
}

// IsAllowedOrigin verifies that an Origin or Referer URL matches either the request's own Host
// (same-origin) or one of the configured canonical/alias domains.
func IsAllowedOrigin(originHeader, reqHost string, allowedHosts []string) bool {
	raw := strings.TrimSpace(originHeader)
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	originHostPort := strings.ToLower(strings.TrimSpace(u.Host))
	reqHostPort := strings.ToLower(strings.TrimSpace(reqHost))
	if reqHostPort != "" && originHostPort == reqHostPort {
		return true
	}

	originHostname := strings.ToLower(strings.TrimSpace(u.Hostname()))
	originPort := u.Port()
	if reqHostPort != "" {
		reqHostname := reqHostPort
		if h, p, err := net.SplitHostPort(reqHostPort); err == nil {
			reqHostname = strings.Trim(h, "[]")
			if originHostname == reqHostname && originPort == p {
				return true
			}
		} else if originHostname == strings.Trim(reqHostPort, "[]") && (originPort == "" || originPort == "80" || originPort == "443") {
			return true
		}
	}

	if originPort == "" || originPort == "80" || originPort == "443" {
		for _, allowed := range allowedHosts {
			clean := strings.ToLower(strings.TrimSpace(allowed))
			if clean != "" && originHostname == clean {
				return true
			}
		}
	}
	return false
}

// IsAllowedMutationOrigin enforces same-origin validation on state-changing HTTP requests
// as defense-in-depth alongside SameSite=Lax HttpOnly session cookies.
func IsAllowedMutationOrigin(r *http.Request, allowedHosts []string) bool {
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs == "cross-site" {
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return IsAllowedOrigin(origin, r.Host, allowedHosts)
	}
	if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		return IsAllowedOrigin(referer, r.Host, allowedHosts)
	}
	return true
}

// LoginRateLimiter bounds login attempts per IP within a rolling window.
type LoginRateLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	max      int
	window   time.Duration
	trusted  *TrustedProxyMatcher
}

func NewLoginRateLimiter(maxAttempts int, window time.Duration) *LoginRateLimiter {
	return &LoginRateLimiter{
		attempts: make(map[string][]time.Time),
		max:      maxAttempts,
		window:   window,
		trusted:  DefaultTrustedProxyMatcher(),
	}
}

func (l *LoginRateLimiter) SetTrustedProxies(matcher *TrustedProxyMatcher) {
	l.mu.Lock()
	l.trusted = matcher
	l.mu.Unlock()
}

func (l *LoginRateLimiter) Allow(r *http.Request, now time.Time) bool {
	l.mu.Lock()
	trusted := l.trusted
	l.mu.Unlock()

	ip := ClientIP(r, trusted)
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-l.window)
	if len(l.attempts) > 4096 {
		for k, timestamps := range l.attempts {
			alive := timestamps[:0]
			for _, ts := range timestamps {
				if ts.After(cutoff) {
					alive = append(alive, ts)
				}
			}
			if len(alive) == 0 {
				delete(l.attempts, k)
			} else {
				l.attempts[k] = alive
			}
		}
	}

	prev := l.attempts[ip]
	kept := prev[:0]
	for _, ts := range prev {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= l.max {
		l.attempts[ip] = kept
		return false
	}
	kept = append(kept, now)
	l.attempts[ip] = kept
	return true
}

func clientIP(r *http.Request) string {
	return ClientIP(r, DefaultTrustedProxyMatcher())
}

// ClientIP extracts the real client IP using CIDR-verified right-to-left X-Forwarded-For parsing.
// Forwarded headers are ignored unless r.RemoteAddr belongs to the trusted proxy set,
// and CF-Connecting-IP is only trusted when Cloudflare Tunnel mode is explicitly active.
func ClientIP(r *http.Request, trusted *TrustedProxyMatcher) string {
	remoteAddr, hasRemote := parseRemoteAddrIP(r.RemoteAddr)
	if trusted != nil {
		if !hasRemote || !trusted.IsTrustedIP(remoteAddr) {
			if hasRemote {
				return remoteAddr.String()
			}
			return r.RemoteAddr
		}
	}

	if trusted != nil && trusted.TrustCloudflare() {
		if cfip := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); cfip != "" {
			if addr, err := netip.ParseAddr(cfip); err == nil {
				return addr.Unmap().String()
			}
		}
	}

	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		var leftmostValid netip.Addr
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := strings.TrimSpace(parts[i])
			addr, err := netip.ParseAddr(candidate)
			if err != nil {
				continue
			}
			addr = addr.Unmap()
			leftmostValid = addr
			if trusted == nil || !trusted.IsTrustedIP(addr) {
				return addr.String()
			}
		}
		if leftmostValid.IsValid() {
			return leftmostValid.String()
		}
	}

	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if addr, err := netip.ParseAddr(xri); err == nil {
			return addr.Unmap().String()
		}
	}

	if hasRemote {
		return remoteAddr.String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
