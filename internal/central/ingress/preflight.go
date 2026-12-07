package ingress

import (
	"context"
	"net"
	"net/netip"
	"strings"
	"time"
)

type PreflightRequest struct {
	IngressMode   string   `json:"ingress_mode"`
	Domain        string   `json:"domain"`
	AliasDomains  []string `json:"alias_domains"`
	TLSMode       string   `json:"tls_mode"`
	CustomCertPEM string   `json:"custom_cert_pem"`
	CustomKeyPEM  string   `json:"custom_key_pem"`
}

type PreflightResult struct {
	OK                 bool      `json:"ok"`
	Domain             string    `json:"domain"`
	DNSA               []string  `json:"dns_a"`
	DNSAAAA            []string  `json:"dns_aaaa"`
	DNSResolved        bool      `json:"dns_resolved"`
	PrivateIPDetected  bool      `json:"private_ip_detected"`
	EdgeReachable      bool      `json:"edge_reachable"`
	PublicPortsEnabled bool      `json:"public_ports_enabled"`
	CertValid          *bool     `json:"cert_valid,omitempty"`
	CertInfo           *CertInfo `json:"cert_info,omitempty"`
	Warnings           []string  `json:"warnings"`
	Errors             []string  `json:"errors"`
}

// IPResolver allows deterministic mocking of DNS lookups in unit tests.
type IPResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

func RunPreflight(
	ctx context.Context,
	req PreflightRequest,
	edge EdgeClient,
	resolver IPResolver,
	publicPortsEnabled bool,
	tvPublicWarning bool,
) PreflightResult {
	res := PreflightResult{
		DNSA:               []string{},
		DNSAAAA:            []string{},
		PublicPortsEnabled: publicPortsEnabled,
		Warnings:           []string{},
		Errors:             []string{},
	}

	if resolver == nil {
		resolver = net.DefaultResolver
	}

	pCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	cleanDomain, err := ValidateDomain(req.Domain)
	if err != nil {
		res.Errors = append(res.Errors, err.Error())
		return res
	}
	res.Domain = cleanDomain

	aliases, err := ValidateAliasDomains(cleanDomain, req.AliasDomains)
	if err != nil {
		res.Errors = append(res.Errors, err.Error())
		return res
	}

	if edge != nil {
		res.EdgeReachable = edge.Healthy(pCtx)
		if !res.EdgeReachable {
			res.Warnings = append(res.Warnings, "Embedded gateway Admin API is currently unreachable.")
		}
	}

	ips, dnsErr := resolver.LookupIPAddr(pCtx, cleanDomain)
	if dnsErr != nil || len(ips) == 0 {
		res.Warnings = append(res.Warnings, "DNS lookup returned no A/AAAA records for "+cleanDomain+" yet.")
	} else {
		res.DNSResolved = true
		for _, ipAddr := range ips {
			addr, ok := netip.AddrFromSlice(ipAddr.IP)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() {
				res.PrivateIPDetected = true
			}
			if addr.Is4() {
				res.DNSA = append(res.DNSA, addr.String())
			} else {
				res.DNSAAAA = append(res.DNSAAAA, addr.String())
			}
		}
	}

	mode := strings.ToLower(strings.TrimSpace(req.IngressMode))
	tlsMode := strings.ToLower(strings.TrimSpace(req.TLSMode))

	if mode == "embedded_tls" {
		if !publicPortsEnabled {
			res.Warnings = append(res.Warnings, "Host ports 80 & 443 are not published yet; start with docker-compose.domain.yml.")
		}
		if tlsMode == "acme_http" && res.PrivateIPDetected {
			res.Warnings = append(res.Warnings, "Private RFC1918/LAN IP detected in DNS; public HTTP-01 ACME may fail behind NAT — consider Cloudflare DNS-01 or Internal CA.")
		}
		if tlsMode == "custom_pem" && (strings.TrimSpace(req.CustomCertPEM) != "" || strings.TrimSpace(req.CustomKeyPEM) != "") {
			info, certErr := ValidateCustomPEM(req.CustomCertPEM, req.CustomKeyPEM, cleanDomain, aliases, time.Now().UTC())
			valid := certErr == nil
			res.CertValid = &valid
			if info.Subject != "" {
				res.CertInfo = &info
			}
			if certErr != nil {
				res.Errors = append(res.Errors, certErr.Error())
			} else if info.ExpiringSoon {
				res.Warnings = append(res.Warnings, "Uploaded certificate expires within 14 days.")
			}
		}
	}

	if tvPublicWarning && mode != "direct" {
		res.Warnings = append(res.Warnings, "/tv wallboard is currently accessible without a Kiosk Token.")
	}

	res.OK = len(res.Errors) == 0
	return res
}
