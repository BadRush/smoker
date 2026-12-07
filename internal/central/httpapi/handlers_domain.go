package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"smoker/internal/central/auth"
	"smoker/internal/central/db"
	"smoker/internal/central/ingress"
)

type domainSettingsResponse struct {
	IngressMode            string            `json:"ingress_mode"`
	Domain                 string            `json:"domain"`
	AliasDomains           []string          `json:"alias_domains"`
	TLSMode                string            `json:"tls_mode"`
	ACMEEmail              string            `json:"acme_email"`
	ACMEStaging            bool              `json:"acme_staging"`
	CloudflareTokenSet     bool              `json:"cloudflare_token_set"`
	CloudflareTokenHint    string            `json:"cloudflare_token_hint"`
	CustomCertSet          bool              `json:"custom_cert_set"`
	CustomKeySet           bool              `json:"custom_key_set"`
	CustomCertPEM          string            `json:"custom_cert_pem"`
	ForceHTTPS             bool              `json:"force_https"`
	HSTSEnabled            bool              `json:"hsts_enabled"`
	BlockDirectIP          bool              `json:"block_direct_ip"`
	TrustedProxyCIDRs      []string          `json:"trusted_proxy_cidrs"`
	SyncPublicBaseURL      bool              `json:"sync_public_base_url"`
	LastApplyStatus        string            `json:"last_apply_status"`
	LastApplyError         string            `json:"last_apply_error"`
	LastAppliedAt          *time.Time        `json:"last_applied_at,omitempty"`
	UpdatedAt              time.Time         `json:"updated_at"`
	EdgeManaged            bool              `json:"edge_managed"`
	EdgeReachable          bool              `json:"edge_reachable"`
	PublicPortsEnabled     bool              `json:"public_ports_enabled"`
	AppPort                int               `json:"app_port"`
	LocalGatewayPort       int               `json:"local_gateway_port"`
	CertStatus             string            `json:"cert_status"`
	CertInfo               *ingress.CertInfo `json:"cert_info,omitempty"`
	TVPublicWarning        bool              `json:"tv_public_warning"`
	EffectivePublicBaseURL string            `json:"effective_public_base_url"`
	EffectiveProbeWSURL    string            `json:"effective_probe_ws_url"`
}

type domainUpdateRequest struct {
	IngressMode          string   `json:"ingress_mode"`
	Domain               string   `json:"domain"`
	AliasDomains         []string `json:"alias_domains"`
	TLSMode              string   `json:"tls_mode"`
	ACMEEmail            string   `json:"acme_email"`
	ACMEStaging          bool     `json:"acme_staging"`
	CloudflareAPIToken   *string  `json:"cloudflare_api_token"`
	ClearCloudflareToken bool     `json:"clear_cloudflare_token"`
	CustomCertPEM        *string  `json:"custom_cert_pem"`
	CustomKeyPEM         *string  `json:"custom_key_pem"`
	ClearCustomCert      bool     `json:"clear_custom_cert"`
	ForceHTTPS           *bool    `json:"force_https"`
	HSTSEnabled          *bool    `json:"hsts_enabled"`
	BlockDirectIP        *bool    `json:"block_direct_ip"`
	TrustedProxyCIDRs    []string `json:"trusted_proxy_cidrs"`
	SyncPublicBaseURL    *bool    `json:"sync_public_base_url"`
}

type domainIdempotencyEntry struct {
	hash      string
	status    int
	body      []byte
	expiresAt time.Time
}

type domainIdempotencyCache struct {
	mu      sync.Mutex
	entries map[string]domainIdempotencyEntry
}

func newDomainIdempotencyCache() *domainIdempotencyCache {
	return &domainIdempotencyCache{
		entries: make(map[string]domainIdempotencyEntry),
	}
}

func (c *domainIdempotencyCache) lookup(key, reqHash string, now time.Time) (status int, body []byte, conflict bool, ok bool) {
	if c == nil || key == "" {
		return 0, nil, false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.entries {
		if now.After(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	entry, exists := c.entries[key]
	if !exists {
		return 0, nil, false, false
	}
	if entry.hash != reqHash {
		return 0, nil, true, true
	}
	return entry.status, entry.body, false, true
}

func (c *domainIdempotencyCache) store(key, reqHash string, status int, body []byte, now time.Time) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) > 256 {
		for k, e := range c.entries {
			if now.After(e.expiresAt) {
				delete(c.entries, k)
			}
		}
	}
	cp := make([]byte, len(body))
	copy(cp, body)
	c.entries[key] = domainIdempotencyEntry{
		hash:      reqHash,
		status:    status,
		body:      cp,
		expiresAt: now.Add(5 * time.Minute),
	}
}

func (s *Server) currentIngress() db.IngressSettings {
	if s.ingress != nil {
		return s.ingress.Cached()
	}
	return db.IngressSettings{
		IngressMode:       "direct",
		TLSMode:           "off",
		ForceHTTPS:        true,
		BlockDirectIP:     true,
		SyncPublicBaseURL: true,
		TrustedProxyCIDRs: auth.DefaultTrustedProxyCIDRs(),
		AliasDomains:      []string{},
		LastApplyStatus:   "idle",
	}
}

func (s *Server) allowedOriginHosts() []string {
	st := s.currentIngress()
	var hosts []string
	if d := strings.ToLower(strings.TrimSpace(st.Domain)); d != "" {
		hosts = append(hosts, d)
	}
	for _, a := range st.AliasDomains {
		if clean := strings.ToLower(strings.TrimSpace(a)); clean != "" {
			hosts = append(hosts, clean)
		}
	}
	return hosts
}

func (s *Server) effectivePublicBaseURL(override string) string {
	return ingress.EffectivePublicBaseURL(s.currentIngress(), override, s.cfg.PublicBaseURL)
}

func (s *Server) tvPublicWarningFor(st db.IngressSettings) bool {
	if st.IngressMode == "direct" || strings.TrimSpace(st.Domain) == "" {
		return false
	}
	allowUnauth, kioskToken := s.effectiveTVSecurity()
	return allowUnauth && strings.TrimSpace(kioskToken) == ""
}

func (s *Server) buildDomainResponse(ctx context.Context, st db.IngressSettings) domainSettingsResponse {
	now := time.Now().UTC()
	var cfHint string
	if len(st.CloudflareAPITokenEnc) > 0 && len(s.aesKey) > 0 {
		if plain, err := auth.DecryptAESGCM(s.aesKey, st.CloudflareAPITokenEnc); err == nil {
			cfHint = maskSecretHint(string(plain))
		}
	}

	edgeManaged := s.ingress != nil && s.ingress.Edge() != nil
	edgeReachable := false
	publicPorts := false
	appPort := s.cfg.AppPort
	if appPort <= 0 {
		appPort = 8080
	}
	localPort := s.cfg.LocalGatewayPort
	if localPort <= 0 {
		localPort = 18080
	}
	if s.ingress != nil {
		publicPorts = s.ingress.PublicPortsEnabled()
		appPort = s.ingress.AppPort()
		localPort = s.ingress.LocalGatewayPort()
		if edge := s.ingress.Edge(); edge != nil {
			edgeReachable = edge.Healthy(ctx)
		}
	}

	var certInfo *ingress.CertInfo
	certStatus := "none"
	switch st.IngressMode {
	case "embedded_tls":
		if st.TLSMode == "custom_pem" && strings.TrimSpace(st.CustomCertPEM) != "" {
			certInfo = ingress.InspectCertPEM(st.CustomCertPEM, now)
		}
		if certInfo == nil && edgeReachable && strings.TrimSpace(st.Domain) != "" && s.ingress != nil && s.ingress.Edge() != nil {
			if live, err := s.ingress.Edge().ProbeLiveCert(ctx, st.Domain); err == nil && live != nil {
				certInfo = live
			}
		}
		if certInfo != nil {
			if certInfo.Expired {
				certStatus = "expired"
			} else if certInfo.ExpiringSoon {
				certStatus = "expiring"
			} else {
				certStatus = "active"
			}
		} else if !publicPorts && st.TLSMode == "acme_http" {
			certStatus = "awaiting_ports"
		} else {
			certStatus = "provisioning"
		}
	case "external_proxy", "tunnel":
		certStatus = "external"
	default:
		certStatus = "none"
	}

	explicitOverride := ""
	if s.store != nil {
		if sysSt, err := s.store.GetSettings(ctx); err == nil {
			explicitOverride = sysSt.PublicBaseURL
		}
	}

	aliases := st.AliasDomains
	if aliases == nil {
		aliases = []string{}
	}
	cidrs := st.TrustedProxyCIDRs
	if len(cidrs) == 0 {
		cidrs = auth.DefaultTrustedProxyCIDRs()
	}

	return domainSettingsResponse{
		IngressMode:            st.IngressMode,
		Domain:                 st.Domain,
		AliasDomains:           aliases,
		TLSMode:                st.TLSMode,
		ACMEEmail:              st.ACMEEmail,
		ACMEStaging:            st.ACMEStaging,
		CloudflareTokenSet:     len(st.CloudflareAPITokenEnc) > 0,
		CloudflareTokenHint:    cfHint,
		CustomCertSet:          strings.TrimSpace(st.CustomCertPEM) != "",
		CustomKeySet:           len(st.CustomKeyPEMEnc) > 0,
		CustomCertPEM:          st.CustomCertPEM,
		ForceHTTPS:             st.ForceHTTPS,
		HSTSEnabled:            st.HSTSEnabled,
		BlockDirectIP:          st.BlockDirectIP,
		TrustedProxyCIDRs:      cidrs,
		SyncPublicBaseURL:      st.SyncPublicBaseURL,
		LastApplyStatus:        st.LastApplyStatus,
		LastApplyError:         st.LastApplyError,
		LastAppliedAt:          st.LastAppliedAt,
		UpdatedAt:              st.UpdatedAt,
		EdgeManaged:            edgeManaged,
		EdgeReachable:          edgeReachable,
		PublicPortsEnabled:     publicPorts,
		AppPort:                appPort,
		LocalGatewayPort:       localPort,
		CertStatus:             certStatus,
		CertInfo:               certInfo,
		TVPublicWarning:        s.tvPublicWarningFor(st),
		EffectivePublicBaseURL: ingress.EffectivePublicBaseURL(st, explicitOverride, s.cfg.PublicBaseURL),
		EffectiveProbeWSURL:    ingress.EffectiveProbeWSURL(st),
	}
}

func (s *Server) handleGetDomainSettings(w http.ResponseWriter, r *http.Request) {
	if s.ingress == nil {
		writeJSON(w, http.StatusOK, s.buildDomainResponse(r.Context(), s.currentIngress()))
		return
	}
	var st db.IngressSettings
	if igStore, ok := s.store.(ingress.Store); ok {
		loaded, err := igStore.GetIngressSettings(r.Context())
		if err != nil {
			handleStoreErr(w, r, err)
			return
		}
		st = loaded
	} else {
		st = s.ingress.Cached()
	}
	writeJSON(w, http.StatusOK, s.buildDomainResponse(r.Context(), st))
}

func (s *Server) handleUpdateDomainSettings(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAllowedMutationOrigin(r, s.allowedOriginHosts()) {
		writeProblem(w, r, http.StatusForbidden, "origin_forbidden", "Cross-origin domain configuration mutation is not allowed")
		return
	}
	if s.ingress == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "ingress_unavailable", "Ingress manager is not configured")
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, 256*1024))
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_request", "Failed to read request body")
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	reqHashSum := sha256.Sum256(rawBody)
	reqHash := hex.EncodeToString(reqHashSum[:])
	now := time.Now().UTC()

	if status, cachedBody, conflict, ok := s.domainIdem.lookup(idemKey, reqHash, now); ok {
		if conflict {
			writeProblem(w, r, http.StatusUnprocessableEntity, "idempotency_conflict", "Idempotency-Key was reused with a different request payload")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(cachedBody)
		return
	}

	var req domainUpdateRequest
	dec := json.NewDecoder(strings.NewReader(string(rawBody)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid domain settings payload")
		return
	}

	prev := s.currentIngress()
	if igStore, ok := s.store.(ingress.Store); ok {
		if loaded, err := igStore.GetIngressSettings(r.Context()); err == nil {
			prev = loaded
		}
	}

	mode := strings.ToLower(strings.TrimSpace(req.IngressMode))
	switch mode {
	case "direct", "embedded_tls", "external_proxy", "tunnel":
	default:
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "ingress_mode must be direct, embedded_tls, external_proxy, or tunnel")
		return
	}

	var cleanDomain string
	var cleanAliases []string
	if mode == "direct" {
		cleanDomain = ""
		cleanAliases = []string{}
	} else {
		cleanDomain, err = ingress.ValidateDomain(req.Domain)
		if err != nil {
			writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
			return
		}
		cleanAliases, err = ingress.ValidateAliasDomains(cleanDomain, req.AliasDomains)
		if err != nil {
			writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
			return
		}
	}

	tlsMode := strings.ToLower(strings.TrimSpace(req.TLSMode))
	if mode != "embedded_tls" {
		tlsMode = "off"
	} else {
		switch tlsMode {
		case "acme_http", "acme_dns_cloudflare", "custom_pem", "internal_ca":
		default:
			writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "tls_mode must be acme_http, acme_dns_cloudflare, custom_pem, or internal_ca")
			return
		}
	}

	acmeEmail, err := ingress.ValidateACMEEmail(req.ACMEEmail)
	if err != nil {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
		return
	}

	cidrs, err := ingress.ValidateTrustedCIDRs(req.TrustedProxyCIDRs)
	if err != nil {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
		return
	}

	forceHTTPS := prev.ForceHTTPS
	if req.ForceHTTPS != nil {
		forceHTTPS = *req.ForceHTTPS
	}
	hstsEnabled := prev.HSTSEnabled
	if req.HSTSEnabled != nil {
		hstsEnabled = *req.HSTSEnabled
	}
	if mode != "embedded_tls" {
		hstsEnabled = false
	}
	blockDirectIP := prev.BlockDirectIP
	if req.BlockDirectIP != nil {
		blockDirectIP = *req.BlockDirectIP
	}
	syncPublicBase := prev.SyncPublicBaseURL
	if req.SyncPublicBaseURL != nil {
		syncPublicBase = *req.SyncPublicBaseURL
	}

	in := db.IngressUpdateInput{
		IngressMode:       mode,
		Domain:            cleanDomain,
		AliasDomains:      cleanAliases,
		TLSMode:           tlsMode,
		ACMEEmail:         acmeEmail,
		ACMEStaging:       req.ACMEStaging,
		ForceHTTPS:        forceHTTPS,
		HSTSEnabled:       hstsEnabled,
		BlockDirectIP:     blockDirectIP,
		TrustedProxyCIDRs: cidrs,
		SyncPublicBaseURL: syncPublicBase,
	}

	next := prev
	next.IngressMode = mode
	next.Domain = cleanDomain
	next.AliasDomains = cleanAliases
	next.TLSMode = tlsMode
	next.ACMEEmail = acmeEmail
	next.ACMEStaging = req.ACMEStaging
	next.ForceHTTPS = forceHTTPS
	next.HSTSEnabled = hstsEnabled
	next.BlockDirectIP = blockDirectIP
	next.TrustedProxyCIDRs = cidrs
	next.SyncPublicBaseURL = syncPublicBase

	// Handle Cloudflare API Token encryption
	if req.ClearCloudflareToken {
		in.UpdateCloudflareToken = true
		in.CloudflareAPITokenEnc = nil
		next.CloudflareAPITokenEnc = nil
	} else if req.CloudflareAPIToken != nil {
		tok := strings.TrimSpace(*req.CloudflareAPIToken)
		if tok != "" {
			if len(tok) < 16 || len(tok) > 256 {
				writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "cloudflare_api_token must be between 16 and 256 characters")
				return
			}
			enc, err := auth.EncryptAESGCM(s.aesKey, []byte(tok))
			if err != nil {
				writeProblem(w, r, http.StatusInternalServerError, "encrypt_error", "Failed to encrypt Cloudflare API token")
				return
			}
			in.UpdateCloudflareToken = true
			in.CloudflareAPITokenEnc = enc
			next.CloudflareAPITokenEnc = enc
		}
	}

	if mode == "embedded_tls" && tlsMode == "acme_dns_cloudflare" && len(next.CloudflareAPITokenEnc) == 0 {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", "Cloudflare API token is required for Cloudflare DNS-01 mode")
		return
	}

	// Handle Custom PEM cert/key validation & encryption
	if req.ClearCustomCert {
		in.UpdateCustomCert = true
		in.CustomCertPEM = ""
		in.UpdateCustomKey = true
		in.CustomKeyPEMEnc = nil
		next.CustomCertPEM = ""
		next.CustomKeyPEMEnc = nil
	} else {
		certCandidate := next.CustomCertPEM
		if req.CustomCertPEM != nil && strings.TrimSpace(*req.CustomCertPEM) != "" {
			certCandidate = strings.TrimSpace(*req.CustomCertPEM)
			in.UpdateCustomCert = true
			in.CustomCertPEM = certCandidate
			next.CustomCertPEM = certCandidate
		}

		var keyPlain string
		if req.CustomKeyPEM != nil && strings.TrimSpace(*req.CustomKeyPEM) != "" {
			keyPlain = strings.TrimSpace(*req.CustomKeyPEM)
			enc, err := auth.EncryptAESGCM(s.aesKey, []byte(keyPlain))
			if err != nil {
				writeProblem(w, r, http.StatusInternalServerError, "encrypt_error", "Failed to encrypt custom private key")
				return
			}
			in.UpdateCustomKey = true
			in.CustomKeyPEMEnc = enc
			next.CustomKeyPEMEnc = enc
		} else if len(next.CustomKeyPEMEnc) > 0 && len(s.aesKey) > 0 {
			if decKey, err := auth.DecryptAESGCM(s.aesKey, next.CustomKeyPEMEnc); err == nil {
				keyPlain = strings.TrimSpace(string(decKey))
			}
		}

		if mode == "embedded_tls" && tlsMode == "custom_pem" {
			if _, err := ingress.ValidateCustomPEM(certCandidate, keyPlain, cleanDomain, cleanAliases, now); err != nil {
				writeProblem(w, r, http.StatusUnprocessableEntity, "validation_error", err.Error())
				return
			}
		}
	}

	saved, err := s.ingress.ApplyAndPersist(r.Context(), next, in)
	if err != nil {
		writeProblem(w, r, http.StatusBadGateway, "gateway_apply_failed", err.Error())
		return
	}

	resp := s.buildDomainResponse(r.Context(), saved)
	respBytes, _ := json.Marshal(resp)
	s.domainIdem.store(idemKey, reqHash, http.StatusOK, respBytes, now)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(respBytes)
}

func (s *Server) handleDomainPreflight(w http.ResponseWriter, r *http.Request) {
	if !auth.IsAllowedMutationOrigin(r, s.allowedOriginHosts()) {
		writeProblem(w, r, http.StatusForbidden, "origin_forbidden", "Cross-origin preflight request is not allowed")
		return
	}
	if !s.preflightLimiter.Allow(r, time.Now().UTC()) {
		writeProblem(w, r, http.StatusTooManyRequests, "rate_limited", "Too many preflight requests; try again in a minute")
		return
	}
	var req ingress.PreflightRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "bad_json", "Invalid preflight payload")
		return
	}

	var edge ingress.EdgeClient
	publicPorts := false
	if s.ingress != nil {
		edge = s.ingress.Edge()
		publicPorts = s.ingress.PublicPortsEnabled()
	}
	allowUnauth, kioskTok := s.effectiveTVSecurity()
	tvWarn := allowUnauth && strings.TrimSpace(kioskTok) == ""

	res := ingress.RunPreflight(r.Context(), req, edge, nil, publicPorts, tvWarn)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetDomainProxySnippet(w http.ResponseWriter, r *http.Request) {
	engine := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("engine")))
	if engine == "" {
		engine = "nginx"
	}
	cur := s.currentIngress()
	domain := strings.TrimSpace(r.URL.Query().Get("domain"))
	if domain == "" {
		domain = cur.Domain
	}
	appPort := s.cfg.AppPort
	if s.ingress != nil {
		appPort = s.ingress.AppPort()
	}
	snippet, err := ingress.GenerateProxySnippet(engine, domain, cur.AliasDomains, appPort)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"engine":  engine,
		"domain":  domain,
		"snippet": snippet,
	})
}

func (s *Server) handleDownloadInternalCA(w http.ResponseWriter, r *http.Request) {
	if s.ingress == nil || s.ingress.Edge() == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "ingress_unavailable", "Embedded gateway is not configured")
		return
	}
	pemBytes, err := s.ingress.Edge().FetchInternalCA(r.Context())
	if err != nil {
		writeProblem(w, r, http.StatusBadGateway, "internal_ca_unavailable", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/x-x509-ca-cert")
	w.Header().Set("Content-Disposition", `attachment; filename="smoker-internal-ca.crt"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pemBytes)
}
