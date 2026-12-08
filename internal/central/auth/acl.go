package auth

import (
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
)

const (
	MaxACLCIDRs = 64

	LoopbackBypassHeader = "X-Smoker-Loopback"
)

// ACLPolicy represents the runtime network IP allowlist configuration across Smoker's ingress zones.
type ACLPolicy struct {
	IPACLEnabled     bool     `json:"ip_acl_enabled"`
	WebAllowCIDRs    []string `json:"web_allow_cidrs"`
	TVACLMode        string   `json:"tv_acl_mode"` // follow_web | custom | open
	TVAllowCIDRs     []string `json:"tv_allow_cidrs"`
	ProbeACLMode     string   `json:"probe_acl_mode"` // any | custom
	ProbeAllowCIDRs  []string `json:"probe_allow_cidrs"`
	AllowPublicShare bool     `json:"allow_public_share"`
}

func DefaultACLPolicy() ACLPolicy {
	return ACLPolicy{
		IPACLEnabled:     false,
		WebAllowCIDRs:    []string{},
		TVACLMode:        "follow_web",
		TVAllowCIDRs:     []string{},
		ProbeACLMode:     "any",
		ProbeAllowCIDRs:  []string{},
		AllowPublicShare: true,
	}
}

// NormalizeAndValidateCIDRs validates and canonicalizes IP/CIDR entries (bare IPv4 -> /32, IPv6 -> /128).
func NormalizeAndValidateCIDRs(raw []string) ([]string, []netip.Prefix, error) {
	if len(raw) == 0 {
		return []string{}, nil, nil
	}
	seen := make(map[string]bool, len(raw))
	cleaned := make([]string, 0, len(raw))
	prefixes := make([]netip.Prefix, 0, len(raw))

	for _, entry := range raw {
		s := strings.TrimSpace(entry)
		if s == "" {
			continue
		}
		var p netip.Prefix
		if !strings.Contains(s, "/") {
			addr, err := netip.ParseAddr(s)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid IP or CIDR %q: %w", s, err)
			}
			addr = addr.Unmap()
			bits := 32
			if addr.Is6() {
				bits = 128
			}
			p = netip.PrefixFrom(addr, bits)
		} else {
			parsed, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, nil, fmt.Errorf("invalid CIDR %q: %w", s, err)
			}
			p = parsed.Masked()
		}
		canon := p.String()
		if seen[canon] {
			continue
		}
		seen[canon] = true
		cleaned = append(cleaned, canon)
		prefixes = append(prefixes, p)
		if len(cleaned) > MaxACLCIDRs {
			return nil, nil, fmt.Errorf("at most %d CIDR entries are allowed per zone", MaxACLCIDRs)
		}
	}
	return cleaned, prefixes, nil
}

// CIDRsContainIP reports whether rawIP falls inside at least one of the provided CIDRs.
func CIDRsContainIP(cidrs []string, rawIP string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	_, prefixes, err := NormalizeAndValidateCIDRs(cidrs)
	if err != nil {
		return false
	}
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ACLEvaluator enforces zone-aware IP/CIDR allowlists in memory with zero allocations on hot paths.
type ACLEvaluator struct {
	mu            sync.RWMutex
	policy        ACLPolicy
	webPrefixes   []netip.Prefix
	tvPrefixes    []netip.Prefix
	probePrefixes []netip.Prefix
}

func NewACLEvaluator() *ACLEvaluator {
	return &ACLEvaluator{
		policy: DefaultACLPolicy(),
	}
}

func (e *ACLEvaluator) SetPolicy(in ACLPolicy) error {
	tvMode := strings.ToLower(strings.TrimSpace(in.TVACLMode))
	switch tvMode {
	case "", "follow_web":
		tvMode = "follow_web"
	case "custom", "open":
	default:
		return fmt.Errorf("tv_acl_mode must be follow_web, custom, or open")
	}

	probeMode := strings.ToLower(strings.TrimSpace(in.ProbeACLMode))
	switch probeMode {
	case "", "any":
		probeMode = "any"
	case "custom":
	default:
		return fmt.Errorf("probe_acl_mode must be any or custom")
	}

	webClean, webPrefs, err := NormalizeAndValidateCIDRs(in.WebAllowCIDRs)
	if err != nil {
		return fmt.Errorf("web_allow_cidrs: %w", err)
	}
	tvClean, tvPrefs, err := NormalizeAndValidateCIDRs(in.TVAllowCIDRs)
	if err != nil {
		return fmt.Errorf("tv_allow_cidrs: %w", err)
	}
	probeClean, probePrefs, err := NormalizeAndValidateCIDRs(in.ProbeAllowCIDRs)
	if err != nil {
		return fmt.Errorf("probe_allow_cidrs: %w", err)
	}

	if in.IPACLEnabled {
		if len(webPrefs) == 0 {
			return fmt.Errorf("web_allow_cidrs must contain at least one IP/CIDR when IP ACL is enabled")
		}
		if tvMode == "custom" && len(tvPrefs) == 0 {
			return fmt.Errorf("tv_allow_cidrs must contain at least one IP/CIDR when TV ACL mode is custom")
		}
		if probeMode == "custom" && len(probePrefs) == 0 {
			return fmt.Errorf("probe_allow_cidrs must contain at least one IP/CIDR when Probe ACL mode is custom")
		}
	}

	e.mu.Lock()
	e.policy = ACLPolicy{
		IPACLEnabled:     in.IPACLEnabled,
		WebAllowCIDRs:    webClean,
		TVACLMode:        tvMode,
		TVAllowCIDRs:     tvClean,
		ProbeACLMode:     probeMode,
		ProbeAllowCIDRs:  probeClean,
		AllowPublicShare: in.AllowPublicShare,
	}
	e.webPrefixes = webPrefs
	e.tvPrefixes = tvPrefs
	e.probePrefixes = probePrefs
	e.mu.Unlock()
	return nil
}

func (e *ACLEvaluator) Policy() ACLPolicy {
	if e == nil {
		return DefaultACLPolicy()
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.policy
}

func (e *ACLEvaluator) AllowRequest(r *http.Request, trusted *TrustedProxyMatcher) bool {
	if e == nil {
		return true
	}
	path := r.URL.Path
	if isAlwaysPublicInfraPath(path) {
		return true
	}

	// Kernel-isolated loopback listener (:8081 -> host 127.0.0.1:18080) or direct host loopback always bypasses IP ACL.
	if r.Header.Get(LoopbackBypassHeader) == "1" && (trusted == nil || trusted.IsTrustedAddr(r.RemoteAddr)) {
		return true
	}
	if remoteIP, ok := parseRemoteAddrIP(r.RemoteAddr); ok && remoteIP.IsLoopback() &&
		strings.TrimSpace(r.Header.Get("X-Forwarded-For")) == "" &&
		strings.TrimSpace(r.Header.Get("X-Real-IP")) == "" {
		return true
	}

	e.mu.RLock()
	pol := e.policy
	webPrefs := e.webPrefixes
	tvPrefs := e.tvPrefixes
	probePrefs := e.probePrefixes
	e.mu.RUnlock()

	if !pol.IPACLEnabled {
		return true
	}

	ipStr := ClientIP(r, trusted)
	clientAddr, err := netip.ParseAddr(strings.TrimSpace(ipStr))
	if err != nil {
		return false
	}
	clientAddr = clientAddr.Unmap()

	// 1. Probe WebSocket Uplink
	if path == "/ws/probe" {
		if pol.ProbeACLMode == "any" {
			return true
		}
		return matchPrefixes(probePrefs, clientAddr)
	}

	// 2. Isolated Share Graph Links
	if path == "/share" || strings.HasPrefix(path, "/share/") || strings.HasPrefix(path, "/api/share/") ||
		(path == "/ws/live" && strings.TrimSpace(r.URL.Query().Get("scope")) == "share") {
		if pol.AllowPublicShare {
			return true
		}
		return matchPrefixes(webPrefs, clientAddr)
	}

	// 3. NOC TV Wallboard
	if path == "/tv" || strings.HasPrefix(path, "/tv/") || path == "/display" || strings.HasPrefix(path, "/api/tv/") ||
		(path == "/ws/live" && strings.TrimSpace(r.URL.Query().Get("scope")) == "tv") {
		switch pol.TVACLMode {
		case "open":
			return true
		case "custom":
			return matchPrefixes(tvPrefs, clientAddr)
		default:
			return matchPrefixes(webPrefs, clientAddr)
		}
	}

	// 4. Web UI, Login, Dashboard, Targets, Alerts, Settings & Protected API
	return matchPrefixes(webPrefs, clientAddr)
}

func isAlwaysPublicInfraPath(path string) bool {
	if path == "/healthz" || path == "/readyz" || path == "/api/healthz" ||
		path == "/favicon.ico" || path == "/icon.svg" || path == "/manifest.webmanifest" {
		return true
	}
	if strings.HasPrefix(path, "/.well-known/acme-challenge/") || strings.HasPrefix(path, "/_next/") {
		return true
	}
	return false
}

func matchPrefixes(prefixes []netip.Prefix, addr netip.Addr) bool {
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
