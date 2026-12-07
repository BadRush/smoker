package ingress

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/mail"
	"net/netip"
	"strings"
	"time"

	"smoker/internal/central/auth"
)

const (
	MaxAliasDomains = 5
	MaxTrustedCIDRs = 32
	MaxPEMBytes     = 64 * 1024
)

type CertInfo struct {
	Subject         string    `json:"subject"`
	Issuer          string    `json:"issuer"`
	DNSNames        []string  `json:"dns_names"`
	NotBefore       time.Time `json:"not_before"`
	NotAfter        time.Time `json:"not_after"`
	DaysUntilExpiry int       `json:"days_until_expiry"`
	KeyAlgorithm    string    `json:"key_algorithm,omitempty"`
	Expired         bool      `json:"expired"`
	ExpiringSoon    bool      `json:"expiring_soon"`
}

// ValidateDomain enforces strict RFC 1123 FQDN syntax and rejects IP literals, schemes, paths, wildcards, and control chars.
func ValidateDomain(raw string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" {
		return "", fmt.Errorf("domain is required")
	}
	if len(d) > 253 {
		return "", fmt.Errorf("domain exceeds 253 characters")
	}
	if strings.ContainsAny(d, " \t\r\n/:?#@*\\;\"'<>|") {
		return "", fmt.Errorf("domain must be a bare hostname without scheme, port, path, or wildcard (e.g. smoker.example.com)")
	}
	if strings.HasPrefix(d, ".") || strings.HasSuffix(d, ".") {
		return "", fmt.Errorf("domain must not start or end with a dot")
	}
	if _, err := netip.ParseAddr(strings.Trim(d, "[]")); err == nil {
		return "", fmt.Errorf("domain must be a hostname, not a raw IP address")
	}

	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("domain must contain at least two labels (e.g. smoker.example.com or smoker.lan)")
	}
	for i, lbl := range labels {
		if len(lbl) < 1 || len(lbl) > 63 {
			return "", fmt.Errorf("invalid domain label %q", lbl)
		}
		if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return "", fmt.Errorf("domain label %q cannot start or end with a hyphen", lbl)
		}
		allDigits := true
		for j := 0; j < len(lbl); j++ {
			c := lbl[j]
			isLower := c >= 'a' && c <= 'z'
			isDigit := c >= '0' && c <= '9'
			if !isDigit {
				allDigits = false
			}
			if !isLower && !isDigit && c != '-' {
				return "", fmt.Errorf("domain label %q contains invalid character %q", lbl, c)
			}
		}
		if i == len(labels)-1 && allDigits {
			return "", fmt.Errorf("domain TLD %q cannot be all numeric", lbl)
		}
	}
	return d, nil
}

// ValidateAliasDomains validates and deduplicates up to MaxAliasDomains redirect aliases.
func ValidateAliasDomains(canonical string, rawAliases []string) ([]string, error) {
	if len(rawAliases) == 0 {
		return []string{}, nil
	}
	seen := map[string]bool{
		strings.ToLower(strings.TrimSpace(canonical)): true,
	}
	out := make([]string, 0, len(rawAliases))
	for _, raw := range rawAliases {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		clean, err := ValidateDomain(trimmed)
		if err != nil {
			return nil, fmt.Errorf("alias %q: %w", trimmed, err)
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
		if len(out) > MaxAliasDomains {
			return nil, fmt.Errorf("at most %d alias domains are allowed", MaxAliasDomains)
		}
	}
	return out, nil
}

// ValidateACMEEmail validates an optional ACME notification email address.
func ValidateACMEEmail(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", nil
	}
	if len(clean) > 128 || strings.ContainsAny(clean, "\r\n") {
		return "", fmt.Errorf("acme_email is invalid or too long")
	}
	addr, err := mail.ParseAddress(clean)
	if err != nil || addr.Address != clean || !strings.Contains(clean, "@") {
		return "", fmt.Errorf("acme_email must be a valid email address")
	}
	return clean, nil
}

// ValidateTrustedCIDRs validates trusted reverse proxy CIDRs/IPs and falls back to defaults when empty.
func ValidateTrustedCIDRs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return auth.DefaultTrustedProxyCIDRs(), nil
	}
	if len(raw) > MaxTrustedCIDRs {
		return nil, fmt.Errorf("at most %d trusted proxy CIDRs are allowed", MaxTrustedCIDRs)
	}
	m, err := auth.NewTrustedProxyMatcher(raw)
	if err != nil {
		return nil, err
	}
	cidrs := m.CIDRs()
	if len(cidrs) == 0 {
		return auth.DefaultTrustedProxyCIDRs(), nil
	}
	return cidrs, nil
}

// ValidateCustomPEM verifies a PEM certificate chain & private key pair, modern key strength, expiry, and SAN coverage.
func ValidateCustomPEM(certPEM, keyPEM, canonical string, aliases []string, now time.Time) (CertInfo, error) {
	certPEM = strings.TrimSpace(certPEM)
	keyPEM = strings.TrimSpace(keyPEM)
	if certPEM == "" || keyPEM == "" {
		return CertInfo{}, fmt.Errorf("both certificate PEM and private key PEM are required")
	}
	if len(certPEM) > MaxPEMBytes || len(keyPEM) > MaxPEMBytes {
		return CertInfo{}, fmt.Errorf("PEM payload exceeds maximum 64KB size")
	}

	pair, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return CertInfo{}, fmt.Errorf("certificate and private key do not form a valid pair: %w", err)
	}
	if len(pair.Certificate) == 0 {
		return CertInfo{}, fmt.Errorf("certificate chain is empty")
	}

	keyAlg, err := verifyModernPrivateKey(pair.PrivateKey)
	if err != nil {
		return CertInfo{}, err
	}

	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return CertInfo{}, fmt.Errorf("parse leaf certificate: %w", err)
	}

	info := BuildCertInfo(leaf, keyAlg, now)
	if info.Expired {
		return info, fmt.Errorf("certificate expired on %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if now.Before(leaf.NotBefore.Add(-5 * time.Minute)) {
		return info, fmt.Errorf("certificate is not valid until %s", leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	if canonical != "" {
		if err := leaf.VerifyHostname(canonical); err != nil {
			return info, fmt.Errorf("certificate does not cover canonical domain %q: %w", canonical, err)
		}
	}
	for _, alias := range aliases {
		if err := leaf.VerifyHostname(alias); err != nil {
			return info, fmt.Errorf("certificate does not cover alias domain %q: %w", alias, err)
		}
	}
	return info, nil
}

// InspectCertPEM extracts non-secret leaf certificate metadata from a stored PEM chain.
func InspectCertPEM(certPEM string, now time.Time) *CertInfo {
	block, _ := pem.Decode([]byte(strings.TrimSpace(certPEM)))
	if block == nil {
		return nil
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil
	}
	info := BuildCertInfo(leaf, "", now)
	return &info
}

// BuildCertInfo extracts structured validity and SAN metadata from an X.509 leaf certificate.
func BuildCertInfo(leaf *x509.Certificate, keyAlg string, now time.Time) CertInfo {
	days := int(leaf.NotAfter.Sub(now).Hours() / 24)
	if leaf.NotAfter.Before(now) {
		days = -int(now.Sub(leaf.NotAfter).Hours()/24) - 1
	}
	issuer := strings.TrimSpace(leaf.Issuer.CommonName)
	if issuer == "" && len(leaf.Issuer.Organization) > 0 {
		issuer = leaf.Issuer.Organization[0]
	}
	if issuer == "" {
		issuer = leaf.Issuer.String()
	}
	subject := strings.TrimSpace(leaf.Subject.CommonName)
	if subject == "" && len(leaf.DNSNames) > 0 {
		subject = leaf.DNSNames[0]
	}
	dnsNames := make([]string, len(leaf.DNSNames))
	copy(dnsNames, leaf.DNSNames)

	return CertInfo{
		Subject:         subject,
		Issuer:          issuer,
		DNSNames:        dnsNames,
		NotBefore:       leaf.NotBefore.UTC(),
		NotAfter:        leaf.NotAfter.UTC(),
		DaysUntilExpiry: days,
		KeyAlgorithm:    keyAlg,
		Expired:         now.After(leaf.NotAfter),
		ExpiringSoon:    !now.After(leaf.NotAfter) && days <= 14,
	}
}

func verifyModernPrivateKey(key any) (string, error) {
	switch k := key.(type) {
	case *rsa.PrivateKey:
		bits := k.N.BitLen()
		if bits < 2048 {
			return "", fmt.Errorf("RSA private key is too weak (%d bits; minimum 2048 bits required)", bits)
		}
		return fmt.Sprintf("RSA-%d", bits), nil
	case *ecdsa.PrivateKey:
		switch k.Curve {
		case elliptic.P256():
			return "ECDSA-P256", nil
		case elliptic.P384():
			return "ECDSA-P384", nil
		case elliptic.P521():
			return "ECDSA-P521", nil
		default:
			return "", fmt.Errorf("unsupported ECDSA curve (use P-256, P-384, or P-521)")
		}
	case ed25519.PrivateKey:
		return "Ed25519", nil
	default:
		return "", fmt.Errorf("unsupported private key algorithm (use RSA >= 2048, ECDSA P-256+, or Ed25519)")
	}
}
