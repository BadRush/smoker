package ingress

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"smoker/internal/central/auth"
	"smoker/internal/central/db"
)

func generateTestCert(t *testing.T, dnsNames []string, notBefore, notAfter time.Time, rsaBits int) (string, string) {
	t.Helper()
	var (
		priv any
		pub  any
		err  error
	)
	if rsaBits > 0 {
		k, e := rsa.GenerateKey(rand.Reader, rsaBits)
		if e != nil {
			t.Fatalf("rsa keygen: %v", e)
		}
		priv, pub = k, &k.PublicKey
	} else {
		k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if e != nil {
			t.Fatalf("ecdsa keygen: %v", e)
		}
		priv, pub = k, &k.PublicKey
	}

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		Issuer:       pkix.Name{CommonName: "Test CA"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		DNSNames:     dnsNames,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return string(certPEM), string(keyPEM)
}

func TestValidateDomainAndAliases(t *testing.T) {
	t.Parallel()

	good := []string{"smoker.isp.co.id", "NOC-Ping.Example.NET", "smoker.lan"}
	for _, g := range good {
		got, err := ValidateDomain(g)
		if err != nil || got != strings.ToLower(g) {
			t.Fatalf("ValidateDomain(%q) = (%q, %v), want valid lowercase", g, got, err)
		}
	}

	bad := []string{
		"",
		"localhost",
		"10.10.0.5",
		"2001:db8::1",
		"https://smoker.isp.co.id",
		"smoker.isp.co.id:443",
		"*.isp.co.id",
		"smoker.isp.co.id;return 200",
		"-bad.isp.co.id",
		"bad-.isp.co.id",
		"smoker.123",
	}
	for _, b := range bad {
		if _, err := ValidateDomain(b); err == nil {
			t.Fatalf("ValidateDomain(%q) expected error, got nil", b)
		}
	}

	aliases, err := ValidateAliasDomains("smoker.isp.co.id", []string{
		"WWW.smoker.isp.co.id",
		"smoker.isp.co.id", // duplicate of canonical -> skipped
		"www.smoker.isp.co.id",
		"noc.isp.co.id",
	})
	if err != nil {
		t.Fatalf("ValidateAliasDomains unexpected error: %v", err)
	}
	if len(aliases) != 2 || aliases[0] != "www.smoker.isp.co.id" || aliases[1] != "noc.isp.co.id" {
		t.Fatalf("unexpected aliases: %+v", aliases)
	}

	if _, err := ValidateAliasDomains("a.isp.co.id", []string{"1.a.io", "2.a.io", "3.a.io", "4.a.io", "5.a.io", "6.a.io"}); err == nil {
		t.Fatalf("expected error when exceeding max alias limit")
	}
}

func TestValidateCustomPEM(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()

	certPEM, keyPEM := generateTestCert(t, []string{"smoker.corp.local", "ping.corp.local"}, now.Add(-time.Hour), now.Add(30*24*time.Hour), 0)
	info, err := ValidateCustomPEM(certPEM, keyPEM, "smoker.corp.local", []string{"ping.corp.local"}, now)
	if err != nil {
		t.Fatalf("expected valid ECDSA PEM, got error: %v", err)
	}
	if info.KeyAlgorithm != "ECDSA-P256" || info.Expired {
		t.Fatalf("unexpected CertInfo: %+v", info)
	}

	// Missing alias SAN -> rejected
	if _, err := ValidateCustomPEM(certPEM, keyPEM, "smoker.corp.local", []string{"other.corp.local"}, now); err == nil {
		t.Fatalf("expected SAN mismatch error for uncovered alias")
	}

	// Weak RSA-1024 -> rejected
	weakCert, weakKey := generateTestCert(t, []string{"smoker.corp.local"}, now.Add(-time.Hour), now.Add(24*time.Hour), 1024)
	if _, err := ValidateCustomPEM(weakCert, weakKey, "smoker.corp.local", nil, now); err == nil {
		t.Fatalf("expected weak RSA-1024 key to be rejected")
	}

	// Expired cert -> rejected
	expCert, expKey := generateTestCert(t, []string{"smoker.corp.local"}, now.Add(-48*time.Hour), now.Add(-time.Hour), 0)
	if _, err := ValidateCustomPEM(expCert, expKey, "smoker.corp.local", nil, now); err == nil {
		t.Fatalf("expected expired cert to be rejected")
	}
}

func TestBuildCaddyConfigStrictDomainAndModes(t *testing.T) {
	t.Parallel()

	// 1. Embedded TLS with Cloudflare DNS-01 + Strict Domain-Only + HSTS + Aliases
	cfg, err := BuildCaddyConfig(ApplyPayload{
		Settings: db.IngressSettings{
			IngressMode:       "embedded_tls",
			Domain:            "smoker.isp.co.id",
			AliasDomains:      []string{"noc.isp.co.id"},
			TLSMode:           "acme_dns_cloudflare",
			ACMEEmail:         "noc@isp.co.id",
			ForceHTTPS:        true,
			HSTSEnabled:       true,
			BlockDirectIP:     true,
			TrustedProxyCIDRs: auth.DefaultTrustedProxyCIDRs(),
		},
		CloudflareAPIToken: "cf_secret_token_123456",
	})
	if err != nil {
		t.Fatalf("BuildCaddyConfig(dns_cloudflare) failed: %v", err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal caddy json: %v", err)
	}
	jsonStr := string(raw)

	for _, needle := range []string{
		`"enforce_origin":true`,
		`"loopback"`,
		`":8081"`,
		`"public_https"`,
		`"strict_sni_host":true`,
		`"trusted_proxies_strict":1`,
		`"protocol_min":"tls1.2"`,
		`"Strict-Transport-Security"`,
		`"Referrer-Policy":["no-referrer"]`,
		`"name":"cloudflare"`,
		`"status_code":308`,
		`"status_code":403`,
	} {
		if !strings.Contains(jsonStr, needle) {
			t.Fatalf("expected generated Caddy JSON to contain %s", needle)
		}
	}

	// 2. Internal CA disables install_trust in container
	cfgInt, err := BuildCaddyConfig(ApplyPayload{
		Settings: db.IngressSettings{
			IngressMode:   "embedded_tls",
			Domain:        "smoker.lan",
			TLSMode:       "internal_ca",
			ForceHTTPS:    true,
			BlockDirectIP: true,
		},
	})
	if err != nil {
		t.Fatalf("BuildCaddyConfig(internal_ca) failed: %v", err)
	}
	rawInt, _ := json.Marshal(cfgInt)
	if !strings.Contains(string(rawInt), `"install_trust":false`) || !strings.Contains(string(rawInt), `"module":"internal"`) {
		t.Fatalf("expected internal_ca config with install_trust=false, got: %s", string(rawInt))
	}

	// 3. Custom PEM loads load_pem and disables auto certs
	now := time.Now().UTC()
	certPEM, keyPEM := generateTestCert(t, []string{"smoker.corp.local"}, now.Add(-time.Hour), now.Add(24*time.Hour), 0)
	cfgPEM, err := BuildCaddyConfig(ApplyPayload{
		Settings: db.IngressSettings{
			IngressMode:   "embedded_tls",
			Domain:        "smoker.corp.local",
			TLSMode:       "custom_pem",
			CustomCertPEM: certPEM,
			ForceHTTPS:    true,
			BlockDirectIP: true,
		},
		CustomKeyPEM: keyPEM,
	})
	if err != nil {
		t.Fatalf("BuildCaddyConfig(custom_pem) failed: %v", err)
	}
	rawPEM, _ := json.Marshal(cfgPEM)
	if !strings.Contains(string(rawPEM), `"load_pem"`) || !strings.Contains(string(rawPEM), `"disable_certificates":true`) {
		t.Fatalf("expected custom_pem load_pem + disable_certificates, got: %s", string(rawPEM))
	}
}

func TestCaddyClientOriginAndErrorParsing(t *testing.T) {
	t.Parallel()

	var gotOrigin string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotOrigin = r.Header.Get("Origin")
		switch r.URL.Path {
		case "/config/":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case "/load":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid tls policy"}`))
		case "/pki/ca/local/certificates":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"root_certificate":"-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewCaddyClient(srv.URL)
	if !client.Healthy(context.Background()) {
		t.Fatalf("expected Healthy=true")
	}
	if gotOrigin != srv.URL {
		t.Fatalf("expected Origin header %q, got %q", srv.URL, gotOrigin)
	}

	err := client.Apply(context.Background(), map[string]any{"apps": map[string]any{}})
	if err == nil || !strings.Contains(err.Error(), "invalid tls policy") {
		t.Fatalf("expected parsed Caddy error, got: %v", err)
	}

	ca, err := client.FetchInternalCA(context.Background())
	if err != nil || !strings.Contains(string(ca), "BEGIN CERTIFICATE") {
		t.Fatalf("expected root CA PEM, got (%q, %v)", string(ca), err)
	}
}

type fakeResolver struct {
	ips []net.IPAddr
	err error
}

func (f fakeResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return f.ips, f.err
}

type fakeEdge struct {
	healthy  bool
	applyErr error
	applied  int
}

func (f *fakeEdge) Apply(context.Context, map[string]any) error {
	f.applied++
	return f.applyErr
}
func (f *fakeEdge) Healthy(context.Context) bool                { return f.healthy }
func (f *fakeEdge) FetchInternalCA(context.Context) ([]byte, error) { return []byte("CA"), nil }
func (f *fakeEdge) ProbeLiveCert(context.Context, string) (*CertInfo, error) {
	return nil, nil
}

func TestRunPreflightPrivateIPAndTVWarning(t *testing.T) {
	t.Parallel()

	res := RunPreflight(
		context.Background(),
		PreflightRequest{
			IngressMode: "embedded_tls",
			Domain:      "smoker.internal.isp.net",
			TLSMode:     "acme_http",
		},
		&fakeEdge{healthy: true},
		fakeResolver{ips: []net.IPAddr{{IP: net.ParseIP("10.20.30.5")}}},
		false,
		true,
	)

	if !res.OK || !res.DNSResolved || !res.PrivateIPDetected || !res.EdgeReachable {
		t.Fatalf("unexpected preflight result: %+v", res)
	}
	if len(res.Warnings) < 3 {
		t.Fatalf("expected warnings for ports 80/443, private IP HTTP-01, and open /tv; got %+v", res.Warnings)
	}
}

func TestGenerateProxySnippetEngines(t *testing.T) {
	t.Parallel()

	for _, engine := range []string{"nginx", "caddy", "traefik"} {
		out, err := GenerateProxySnippet(engine, "smoker.isp.co.id", []string{"noc.isp.co.id"}, 8080)
		if err != nil {
			t.Fatalf("GenerateProxySnippet(%s) error: %v", engine, err)
		}
		if !strings.Contains(out, "smoker.isp.co.id") || !strings.Contains(out, "127.0.0.1:8080") {
			t.Fatalf("snippet %s missing domain or upstream:\n%s", engine, out)
		}
	}
}

type fakeIngressStore struct {
	cur     db.IngressSettings
	updated int
}

func (s *fakeIngressStore) GetIngressSettings(context.Context) (db.IngressSettings, error) {
	return s.cur, nil
}
func (s *fakeIngressStore) UpdateIngressSettings(_ context.Context, in db.IngressUpdateInput) (db.IngressSettings, error) {
	s.updated++
	s.cur.IngressMode = in.IngressMode
	s.cur.Domain = in.Domain
	s.cur.LastApplyStatus = in.LastApplyStatus
	return s.cur, nil
}
func (s *fakeIngressStore) RecordIngressApplyResult(_ context.Context, status, errMsg string, appliedAt *time.Time) error {
	s.cur.LastApplyStatus = status
	s.cur.LastApplyError = errMsg
	s.cur.LastAppliedAt = appliedAt
	return nil
}

func TestManagerApplyAndPersistAtomicRollbackOnEdgeFailure(t *testing.T) {
	t.Parallel()

	store := &fakeIngressStore{cur: db.IngressSettings{IngressMode: "direct"}}
	edge := &fakeEdge{healthy: true, applyErr: errors.New("gateway rejected config")}
	mgr := NewManager(store, edge, auth.DeriveAESKey("0123456789abcdef0123456789abcdef"), true, 8080, 18080)

	next := db.IngressSettings{
		IngressMode:   "embedded_tls",
		Domain:        "smoker.isp.co.id",
		TLSMode:       "acme_http",
		ForceHTTPS:    true,
		BlockDirectIP: true,
	}
	_, err := mgr.ApplyAndPersist(context.Background(), next, db.IngressUpdateInput{
		IngressMode: "embedded_tls",
		Domain:      "smoker.isp.co.id",
		TLSMode:     "acme_http",
	})
	if err == nil {
		t.Fatalf("expected error when edge rejects config")
	}
	if store.updated != 0 {
		t.Fatalf("expected DB NOT to be updated on edge apply failure, got updated=%d", store.updated)
	}

	// Succeeds when edge accepts and triggers OnSync hook
	edge.applyErr = nil
	var syncedDomain string
	mgr.OnSync(func(st db.IngressSettings) { syncedDomain = st.Domain })

	saved, err := mgr.ApplyAndPersist(context.Background(), next, db.IngressUpdateInput{
		IngressMode: "embedded_tls",
		Domain:      "smoker.isp.co.id",
		TLSMode:     "acme_http",
	})
	if err != nil {
		t.Fatalf("expected ApplyAndPersist success, got %v", err)
	}
	if saved.LastApplyStatus != "applied" || syncedDomain != "smoker.isp.co.id" {
		t.Fatalf("expected applied + OnSync fired, got saved=%+v synced=%q", saved, syncedDomain)
	}
}

func TestBuildCaddyConfigWithIPACLAndApplyACL(t *testing.T) {
	t.Parallel()

	acl := auth.ACLPolicy{
		IPACLEnabled:     true,
		WebAllowCIDRs:    []string{"203.0.113.10/32", "10.0.0.0/8"},
		TVACLMode:        "custom",
		TVAllowCIDRs:     []string{"192.168.50.0/24"},
		ProbeACLMode:     "custom",
		ProbeAllowCIDRs:  []string{"198.51.100.20/32"},
		AllowPublicShare: false,
	}

	cfg, err := BuildCaddyConfig(ApplyPayload{
		Settings: db.IngressSettings{
			IngressMode:   "embedded_tls",
			Domain:        "smoker.isp.co.id",
			TLSMode:       "acme_http",
			ForceHTTPS:    true,
			BlockDirectIP: true,
		},
		ACL: acl,
	})
	if err != nil {
		t.Fatalf("BuildCaddyConfig with ACL failed: %v", err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal caddy json: %v", err)
	}
	jsonStr := string(raw)

	for _, needle := range []string{
		`"client_ip"`,
		`"203.0.113.10/32"`,
		`"192.168.50.0/24"`,
		`"198.51.100.20/32"`,
		`"X-Smoker-Loopback"`,
		`"CF-Connecting-IP"`,
		`"{http.request.hostport}"`,
	} {
		if !strings.Contains(jsonStr, needle) {
			t.Fatalf("expected Caddy JSON with ACL to contain %s", needle)
		}
	}

	store := &fakeIngressStore{cur: db.IngressSettings{IngressMode: "direct"}}
	edge := &fakeEdge{healthy: true}
	mgr := NewManager(store, edge, auth.DeriveAESKey("0123456789abcdef0123456789abcdef"), true, 8080, 18080)

	if err := mgr.ApplyACL(context.Background(), acl); err != nil {
		t.Fatalf("ApplyACL failed: %v", err)
	}
	if !mgr.CachedACL().IPACLEnabled || edge.applied != 1 {
		t.Fatalf("expected cachedACL enabled and edge applied=1, got cached=%+v applied=%d", mgr.CachedACL(), edge.applied)
	}

	// Verify zstd/gzip encode handler is wired on non-streaming proxy routes but excluded on /ws/*
	if !strings.Contains(jsonStr, `"handler":"encode"`) || !strings.Contains(jsonStr, `"zstd"`) || !strings.Contains(jsonStr, `"gzip"`) {
		t.Fatalf("expected Caddy JSON to include zstd/gzip encode handler")
	}
	wsRoute := reverseProxyRoute(map[string]any{"path": []string{"/ws/*"}}, "central:8080", true, map[string]any{})
	wsRaw, _ := json.Marshal(wsRoute)
	if strings.Contains(string(wsRaw), `"handler":"encode"`) {
		t.Fatalf("expected /ws/* streaming route to exclude encode handler, got: %s", string(wsRaw))
	}
}
