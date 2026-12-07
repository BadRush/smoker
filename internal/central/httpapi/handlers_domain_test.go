package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"smoker/internal/central/auth"
	"smoker/internal/central/config"
	"smoker/internal/central/db"
	"smoker/internal/central/ingress"
)

type mockEdgeClient struct {
	healthy    bool
	applyErr   error
	applyCalls int
	lastConfig map[string]any
	caPEM      []byte
}

func (m *mockEdgeClient) Apply(_ context.Context, cfg map[string]any) error {
	m.applyCalls++
	m.lastConfig = cfg
	return m.applyErr
}
func (m *mockEdgeClient) Healthy(context.Context) bool { return m.healthy }
func (m *mockEdgeClient) FetchInternalCA(context.Context) ([]byte, error) {
	if len(m.caPEM) == 0 {
		return nil, errors.New("ca not ready")
	}
	return m.caPEM, nil
}
func (m *mockEdgeClient) ProbeLiveCert(context.Context, string) (*ingress.CertInfo, error) {
	return nil, nil
}

type mockIngressStore struct {
	cur db.IngressSettings
}

func (s *mockIngressStore) GetIngressSettings(context.Context) (db.IngressSettings, error) {
	return s.cur, nil
}
func (s *mockIngressStore) UpdateIngressSettings(_ context.Context, in db.IngressUpdateInput) (db.IngressSettings, error) {
	s.cur.IngressMode = in.IngressMode
	s.cur.Domain = in.Domain
	s.cur.AliasDomains = in.AliasDomains
	s.cur.TLSMode = in.TLSMode
	s.cur.ACMEEmail = in.ACMEEmail
	s.cur.ACMEStaging = in.ACMEStaging
	if in.UpdateCloudflareToken {
		s.cur.CloudflareAPITokenEnc = in.CloudflareAPITokenEnc
	}
	if in.UpdateCustomCert {
		s.cur.CustomCertPEM = in.CustomCertPEM
	}
	if in.UpdateCustomKey {
		s.cur.CustomKeyPEMEnc = in.CustomKeyPEMEnc
	}
	s.cur.ForceHTTPS = in.ForceHTTPS
	s.cur.HSTSEnabled = in.HSTSEnabled
	s.cur.BlockDirectIP = in.BlockDirectIP
	s.cur.TrustedProxyCIDRs = in.TrustedProxyCIDRs
	s.cur.SyncPublicBaseURL = in.SyncPublicBaseURL
	s.cur.LastApplyStatus = in.LastApplyStatus
	s.cur.LastApplyError = in.LastApplyError
	s.cur.LastAppliedAt = in.LastAppliedAt
	s.cur.UpdatedAt = time.Now().UTC()
	return s.cur, nil
}
func (s *mockIngressStore) RecordIngressApplyResult(_ context.Context, status, errMsg string, appliedAt *time.Time) error {
	s.cur.LastApplyStatus = status
	s.cur.LastApplyError = errMsg
	s.cur.LastAppliedAt = appliedAt
	return nil
}

func TestDomainSettingsEndpointsSecurityAndFlow(t *testing.T) {
	t.Parallel()

	jwtSecret := "test-jwt-secret-domain-endpoints-32chars"
	aesKey := auth.DeriveAESKey("test-aes-key-domain-endpoints-32chars!!")

	igStore := &mockIngressStore{
		cur: db.IngressSettings{
			IngressMode:       "direct",
			TLSMode:           "off",
			ForceHTTPS:        true,
			BlockDirectIP:     true,
			SyncPublicBaseURL: true,
			TrustedProxyCIDRs: auth.DefaultTrustedProxyCIDRs(),
			AliasDomains:      []string{},
			LastApplyStatus:   "idle",
		},
	}
	edge := &mockEdgeClient{
		healthy: true,
		caPEM:   []byte("-----BEGIN CERTIFICATE-----\nROOTCA\n-----END CERTIFICATE-----\n"),
	}
	mgr := ingress.NewManager(igStore, edge, aesKey, true, 8080, 18080)

	fStore := &fakeStore{
		settings: &db.SystemSettings{
			RawRetentionDays: 14,
			AggRetentionDays: 730,
			DefaultQuorumMin: 2,
			AlertingEnabled:  true,
		},
	}

	router := NewRouter(Dependencies{
		Config: config.CentralConfig{
			JWTSecret:        jwtSecret,
			NocTVAllowUnauth: true,
			CookieSecure:     "auto",
			AppPort:          8080,
			LocalGatewayPort: 18080,
		},
		Store:   fStore,
		Hub:     &fakeHub{},
		Ingress: mgr,
		AESKey:  aesKey,
	})

	tok, err := auth.SignSessionToken(jwtSecret, "admin", time.Hour, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: auth.SessionCookieName, Value: tok}

	// 1. Unauthenticated request is rejected with 401
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/settings/domain", nil)
	unauthRec := httptest.NewRecorder()
	router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated GET /api/settings/domain, got %d", unauthRec.Code)
	}

	// 2. Cross-origin PUT mutation is rejected with 403
	csrfReq := httptest.NewRequest(http.MethodPut, "https://smoker.isp.co.id/api/settings/domain", bytes.NewBufferString(`{"ingress_mode":"direct"}`))
	csrfReq.AddCookie(cookie)
	csrfReq.Header.Set("Origin", "https://evil.tld")
	csrfRec := httptest.NewRecorder()
	router.ServeHTTP(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin PUT /api/settings/domain, got %d", csrfRec.Code)
	}

	// 3. Valid PUT with Cloudflare DNS-01 encrypts token, applies to Caddy, syncs effective URLs, and flags TV public warning
	payload := `{
		"ingress_mode": "embedded_tls",
		"domain": "smoker.isp.co.id",
		"alias_domains": ["noc.isp.co.id"],
		"tls_mode": "acme_dns_cloudflare",
		"acme_email": "noc@isp.co.id",
		"cloudflare_api_token": "cf_live_super_secret_token_987654321",
		"force_https": true,
		"hsts_enabled": true,
		"block_direct_ip": true,
		"sync_public_base_url": true
	}`
	putReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:18080/api/settings/domain", bytes.NewBufferString(payload))
	putReq.AddCookie(cookie)
	putReq.Header.Set("Origin", "http://127.0.0.1:18080")
	putReq.Header.Set("Idempotency-Key", "idem-domain-1")
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid PUT /api/settings/domain, got %d: %s", putRec.Code, putRec.Body.String())
	}

	var domResp domainSettingsResponse
	if err := json.Unmarshal(putRec.Body.Bytes(), &domResp); err != nil {
		t.Fatalf("unmarshal domain response: %v", err)
	}
	if domResp.Domain != "smoker.isp.co.id" || !domResp.CloudflareTokenSet || !domResp.TVPublicWarning {
		t.Fatalf("unexpected domain response: %+v", domResp)
	}
	if strings.Contains(putRec.Body.String(), "cf_live_super_secret_token_987654321") {
		t.Fatalf("plaintext Cloudflare API token leaked in HTTP response!")
	}
	if domResp.EffectivePublicBaseURL != "https://smoker.isp.co.id" || domResp.EffectiveProbeWSURL != "wss://smoker.isp.co.id/ws/probe" {
		t.Fatalf("expected synced effective URLs, got base=%q ws=%q", domResp.EffectivePublicBaseURL, domResp.EffectiveProbeWSURL)
	}
	if edge.applyCalls != 1 {
		t.Fatalf("expected 1 edge Apply call, got %d", edge.applyCalls)
	}

	// 4. Replaying same Idempotency-Key returns cached response without re-calling Caddy Apply
	replayReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:18080/api/settings/domain", bytes.NewBufferString(payload))
	replayReq.AddCookie(cookie)
	replayReq.Header.Set("Origin", "http://127.0.0.1:18080")
	replayReq.Header.Set("Idempotency-Key", "idem-domain-1")
	replayRec := httptest.NewRecorder()
	router.ServeHTTP(replayRec, replayReq)
	if replayRec.Code != http.StatusOK || edge.applyCalls != 1 {
		t.Fatalf("expected idempotent replay without second apply, code=%d calls=%d", replayRec.Code, edge.applyCalls)
	}

	// Reusing Idempotency-Key with different payload -> 422
	conflictReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:18080/api/settings/domain", bytes.NewBufferString(`{"ingress_mode":"direct"}`))
	conflictReq.AddCookie(cookie)
	conflictReq.Header.Set("Origin", "http://127.0.0.1:18080")
	conflictReq.Header.Set("Idempotency-Key", "idem-domain-1")
	conflictRec := httptest.NewRecorder()
	router.ServeHTTP(conflictRec, conflictReq)
	if conflictRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on Idempotency-Key conflict, got %d", conflictRec.Code)
	}

	// 5. GET /api/settings reflects auto-synced effective_public_base_url from embedded domain
	setReq := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	setReq.AddCookie(cookie)
	setRec := httptest.NewRecorder()
	router.ServeHTTP(setRec, setReq)
	if setRec.Code != http.StatusOK || !strings.Contains(setRec.Body.String(), `"effective_public_base_url":"https://smoker.isp.co.id"`) {
		t.Fatalf("expected /api/settings to inherit canonical domain URL, got %d: %s", setRec.Code, setRec.Body.String())
	}

	// 6. Proxy snippet & Internal CA download endpoints
	snipReq := httptest.NewRequest(http.MethodGet, "/api/settings/domain/proxy-snippet?engine=nginx", nil)
	snipReq.AddCookie(cookie)
	snipRec := httptest.NewRecorder()
	router.ServeHTTP(snipRec, snipReq)
	if snipRec.Code != http.StatusOK || !strings.Contains(snipRec.Body.String(), "smoker.isp.co.id") {
		t.Fatalf("expected nginx snippet with domain, got %d: %s", snipRec.Code, snipRec.Body.String())
	}

	caReq := httptest.NewRequest(http.MethodGet, "/api/settings/domain/internal-ca.crt", nil)
	caReq.AddCookie(cookie)
	caRec := httptest.NewRecorder()
	router.ServeHTTP(caRec, caReq)
	if caRec.Code != http.StatusOK || !strings.Contains(caRec.Body.String(), "BEGIN CERTIFICATE") {
		t.Fatalf("expected root CA PEM download, got %d: %s", caRec.Code, caRec.Body.String())
	}
}
