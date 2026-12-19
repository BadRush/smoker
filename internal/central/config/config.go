package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

type CentralConfig struct {
	ListenAddr                string
	DatabaseURL               string
	AdminUsername             string
	AdminPassword             string
	JWTSecret                 string
	AppEncryptionKey          string
	CookieSecure              string // auto | true | false
	LocalProbeAutoEnroll      bool
	LocalProbeName            string
	LocalProbeLocation        string
	LocalProbeToken           string
	SeedPublicMonitors        bool
	NocTVAllowUnauth          bool
	NocTVKioskToken           string
	PublicBaseURL             string
	ExternalAccessMode        string // direct | embedded_tls | external_proxy | tunnel
	Domain                    string
	ACMEEmail                 string
	GatewayAdminURL           string
	GatewayPublicPortsEnabled bool
	AppPort                   int
	LocalGatewayPort          int
	RedisURL                  string
	WebhookAllowPrivateCIDRs  []string
	HAMode                    string // standalone | active_passive
	HADBBindAddr              string
	HADBPort                  int
	HAPeerCIDR                string
}

// NormalizeAccessMode maps legacy and current access mode names into canonical ingress modes.
func NormalizeAccessMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "embedded_tls", "domain", "tls", "caddy", "embedded":
		return "embedded_tls"
	case "external_proxy", "nginx", "proxy":
		return "external_proxy"
	case "tunnel", "cloudflared":
		return "tunnel"
	default:
		return "direct"
	}
}

func LoadCentral() (CentralConfig, error) {
	cfg := CentralConfig{
		ListenAddr:                getEnvDefault("LISTEN_ADDR", ":8080"),
		DatabaseURL:               strings.TrimSpace(os.Getenv("DATABASE_URL")),
		AdminUsername:             getEnvDefault("ADMIN_USERNAME", "admin"),
		AdminPassword:             strings.TrimSpace(os.Getenv("ADMIN_PASSWORD")),
		JWTSecret:                 strings.TrimSpace(os.Getenv("JWT_SECRET")),
		AppEncryptionKey:          strings.TrimSpace(os.Getenv("APP_ENCRYPTION_KEY")),
		CookieSecure:              strings.ToLower(getEnvDefault("COOKIE_SECURE", "auto")),
		LocalProbeAutoEnroll:      strings.EqualFold(getEnvDefault("LOCAL_PROBE_AUTO_ENROLL", "true"), "true"),
		LocalProbeName:            getEnvDefault("LOCAL_PROBE_NAME", "Local Central Probe"),
		LocalProbeLocation:        getEnvDefault("LOCAL_PROBE_LOCATION", "Central Host"),
		LocalProbeToken:           strings.TrimSpace(os.Getenv("LOCAL_PROBE_TOKEN")),
		SeedPublicMonitors:        strings.EqualFold(getEnvDefault("SEED_PUBLIC_MONITORS", "true"), "true"),
		NocTVAllowUnauth:          strings.EqualFold(getEnvDefault("NOC_TV_ALLOW_UNAUTH", "false"), "true"),
		NocTVKioskToken:           strings.TrimSpace(os.Getenv("NOC_TV_KIOSK_TOKEN")),
		PublicBaseURL:             strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/"),
		ExternalAccessMode:        NormalizeAccessMode(getEnvDefault("EXTERNAL_ACCESS_MODE", "direct")),
		Domain:                    normalizeInitialDomain(os.Getenv("DOMAIN")),
		ACMEEmail:                 strings.TrimSpace(os.Getenv("ACME_EMAIL")),
		GatewayAdminURL:           strings.TrimRight(getEnvDefault("GATEWAY_ADMIN_URL", "http://gateway:2019"), "/"),
		GatewayPublicPortsEnabled: strings.EqualFold(getEnvDefault("GATEWAY_PUBLIC_PORTS_ENABLED", "false"), "true"),
		AppPort:                   getEnvIntDefault("APP_PORT", 8080),
		LocalGatewayPort:          getEnvIntDefault("LOCAL_GATEWAY_PORT", 18080),
		RedisURL:                  strings.TrimSpace(os.Getenv("REDIS_URL")),
		WebhookAllowPrivateCIDRs:  splitCSVEnv(os.Getenv("WEBHOOK_ALLOW_PRIVATE_CIDRS")),
		HAMode:                    strings.ToLower(getEnvDefault("HA_MODE", "standalone")),
		HADBBindAddr:              strings.TrimSpace(getEnvDefault("HA_DB_BIND_ADDR", "127.0.0.1")),
		HADBPort:                  getEnvIntDefault("HA_DB_PORT", 5432),
		HAPeerCIDR:                strings.TrimSpace(os.Getenv("HA_PEER_CIDR")),
	}

	if cfg.DatabaseURL == "" {
		return cfg, fmt.Errorf("DATABASE_URL is required")
	}
	if len(cfg.JWTSecret) < 16 {
		return cfg, fmt.Errorf("JWT_SECRET must be at least 16 characters")
	}
	if len(cfg.AppEncryptionKey) < 16 {
		return cfg, fmt.Errorf("APP_ENCRYPTION_KEY must be at least 16 characters")
	}
	if cfg.AdminPassword == "" {
		return cfg, fmt.Errorf("ADMIN_PASSWORD is required for initial bootstrap")
	}
	if cfg.LocalProbeAutoEnroll && cfg.LocalProbeToken == "" {
		return cfg, fmt.Errorf("LOCAL_PROBE_TOKEN is required when LOCAL_PROBE_AUTO_ENROLL=true")
	}
	return cfg, nil
}

func normalizeInitialDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" || d == "localhost" {
		return ""
	}
	return d
}

func getEnvDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func getEnvIntDefault(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 65535 {
		return fallback
	}
	return n
}

func splitCSVEnv(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
