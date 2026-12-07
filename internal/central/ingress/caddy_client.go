package ingress

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// EdgeClient abstracts communication with the embedded Caddy 2 Admin API and live TLS status probe.
type EdgeClient interface {
	Apply(ctx context.Context, cfg map[string]any) error
	Healthy(ctx context.Context) bool
	FetchInternalCA(ctx context.Context) ([]byte, error)
	ProbeLiveCert(ctx context.Context, domain string) (*CertInfo, error)
}

type CaddyClient struct {
	adminBaseURL string
	originHeader string
	tlsProbeAddr string
	httpClient   *http.Client
}

func NewCaddyClient(adminBaseURL string) *CaddyClient {
	clean := strings.TrimRight(strings.TrimSpace(adminBaseURL), "/")
	if clean == "" {
		clean = "http://gateway:2019"
	}
	origin := clean
	tlsAddr := "gateway:443"
	if u, err := url.Parse(clean); err == nil && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
		if host := u.Hostname(); host != "" {
			tlsAddr = net.JoinHostPort(host, "443")
		}
	}
	return &CaddyClient{
		adminBaseURL: clean,
		originHeader: origin,
		tlsProbeAddr: tlsAddr,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
}

func (c *CaddyClient) Apply(ctx context.Context, cfg map[string]any) error {
	body, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal caddy config: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.adminBaseURL+"/load", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create caddy load request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", c.originHeader)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("gateway admin API unreachable: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	var caddyErr struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(respBody, &caddyErr) == nil && strings.TrimSpace(caddyErr.Error) != "" {
		return fmt.Errorf("gateway rejected config (%d): %s", resp.StatusCode, strings.TrimSpace(caddyErr.Error))
	}
	return fmt.Errorf("gateway rejected config (%d): %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
}

func (c *CaddyClient) Healthy(ctx context.Context) bool {
	hCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(hCtx, http.MethodGet, c.adminBaseURL+"/config/", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Origin", c.originHeader)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode >= 200 && resp.StatusCode < 300
}

func (c *CaddyClient) FetchInternalCA(ctx context.Context) ([]byte, error) {
	cCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cCtx, http.MethodGet, c.adminBaseURL+"/pki/ca/local/certificates", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Origin", c.originHeader)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gateway admin API unreachable: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("internal CA not initialized yet (status %d)", resp.StatusCode)
	}
	var payload struct {
		RootCertificate string `json:"root_certificate"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || strings.TrimSpace(payload.RootCertificate) == "" {
		return nil, fmt.Errorf("internal CA root certificate is unavailable")
	}
	return []byte(strings.TrimSpace(payload.RootCertificate) + "\n"), nil
}

// ProbeLiveCert connects internally to gateway:443 with SNI=domain to read active certificate metadata.
// No credentials or HTTP payloads are transmitted over this probe connection.
func (c *CaddyClient) ProbeLiveCert(ctx context.Context, domain string) (*CertInfo, error) {
	clean := strings.ToLower(strings.TrimSpace(domain))
	if clean == "" {
		return nil, nil
	}
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 2500 * time.Millisecond},
		Config: &tls.Config{
			ServerName:         clean,
			InsecureSkipVerify: true, // Metadata-only internal inspection (also inspects internal_ca / staging certs)
			MinVersion:         tls.VersionTLS12,
		},
	}
	pCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := dialer.DialContext(pCtx, "tcp", c.tlsProbeAddr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		return nil, fmt.Errorf("unexpected non-TLS connection")
	}
	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		return nil, fmt.Errorf("no peer certificate presented")
	}
	info := BuildCertInfo(state.PeerCertificates[0], "", time.Now().UTC())
	return &info, nil
}
