package ingress

import (
	"fmt"
	"strings"

	"smoker/internal/central/auth"
	"smoker/internal/central/db"
)

const (
	LetsEncryptStagingCA = "https://acme-staging-v02.api.letsencrypt.org/directory"
	DefaultCSPHeader     = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' ws: wss:; frame-ancestors 'self'; base-uri 'self'; form-action 'self'"
)

// ApplyPayload carries persisted ingress settings plus decrypted ephemeral credentials for Caddy JSON generation.
type ApplyPayload struct {
	Settings           db.IngressSettings
	CloudflareAPIToken string
	CustomKeyPEM       string
}

// BuildCaddyConfig synthesizes a complete, strictly typed Caddy 2 JSON document.
// Zero raw template interpolation is used, preventing reverse-proxy config injection.
func BuildCaddyConfig(p ApplyPayload) (map[string]any, error) {
	st := p.Settings
	mode := strings.ToLower(strings.TrimSpace(st.IngressMode))
	if mode == "" {
		mode = "direct"
	}
	domain := strings.ToLower(strings.TrimSpace(st.Domain))
	aliases := cleanStringSlice(st.AliasDomains)
	allHosts := make([]string, 0, 1+len(aliases))
	if domain != "" {
		allHosts = append(allHosts, domain)
		allHosts = append(allHosts, aliases...)
	}

	trustedCIDRs := st.TrustedProxyCIDRs
	if len(trustedCIDRs) == 0 {
		trustedCIDRs = auth.DefaultTrustedProxyCIDRs()
	}

	strictDomainActive := mode != "direct" && domain != "" && st.BlockDirectIP

	servers := map[string]any{
		// Kernel-isolated loopback listener (127.0.0.1:18080 -> :8081) for smoker-probe-local & SSH recovery.
		// Never redirects or blocks Host so local telemetry and admin recovery are always immune to DNS/TLS faults.
		"loopback": map[string]any{
			"listen": []string{":8081"},
			"automatic_https": map[string]any{
				"disable": true,
			},
			"routes": proxyRoutes(false, false, true),
		},
	}

	// Internal/LAN application port (:8080)
	appHTTPRoutes := buildHTTPGuardRoutes(domain, aliases, strictDomainActive, false, false, false)
	servers["app_http"] = map[string]any{
		"listen": []string{":8080"},
		"automatic_https": map[string]any{
			"disable": true,
		},
		"trusted_proxies": map[string]any{
			"source": "static",
			"ranges": trustedCIDRs,
		},
		"trusted_proxies_strict": 1,
		"routes":                 appHTTPRoutes,
	}

	apps := map[string]any{}

	if mode == "embedded_tls" && domain != "" {
		tlsMode := strings.ToLower(strings.TrimSpace(st.TLSMode))
		if tlsMode == "" || tlsMode == "off" {
			tlsMode = "acme_http"
		}

		// Public HTTP (:80): handle alias/HTTPS 308 redirects, ACME HTTP-01 challenges (handled automatically by Caddy),
		// and strictly reject raw IP / foreign Host requests with empty 403.
		servers["public_http"] = map[string]any{
			"listen": []string{":80"},
			"automatic_https": map[string]any{
				"disable": true,
			},
			"trusted_proxies": map[string]any{
				"source": "static",
				"ranges": trustedCIDRs,
			},
			"trusted_proxies_strict": 1,
			"routes":                 buildHTTPGuardRoutes(domain, aliases, strictDomainActive, st.ForceHTTPS, false, true),
		}

		// Public HTTPS (:443): TLS 1.3 / Modern TLS 1.2 + strict_sni_host + OWASP security headers.
		httpsRoutes := buildHTTPSRoutes(domain, aliases, st.HSTSEnabled, strictDomainActive)
		autoHTTPS := map[string]any{
			"disable_redirects": true,
		}
		if tlsMode == "custom_pem" {
			autoHTTPS["disable_certificates"] = true
		}

		servers["public_https"] = map[string]any{
			"listen":          []string{":443"},
			"strict_sni_host": true,
			"automatic_https": autoHTTPS,
			"trusted_proxies": map[string]any{
				"source": "static",
				"ranges": trustedCIDRs,
			},
			"trusted_proxies_strict": 1,
			"tls_connection_policies": []map[string]any{
				{
					"match": map[string]any{
						"sni": allHosts,
					},
					"protocol_min": "tls1.2",
				},
			},
			"routes": httpsRoutes,
		}

		tlsApp, pkiApp, err := buildTLSAndPKIApps(tlsMode, allHosts, st, p.CloudflareAPIToken, p.CustomKeyPEM)
		if err != nil {
			return nil, err
		}
		if tlsApp != nil {
			apps["tls"] = tlsApp
		}
		if pkiApp != nil {
			apps["pki"] = pkiApp
		}
	} else {
		// Non-embedded modes (direct / external_proxy / tunnel): keep internal :80 listener active
		// so cloudflared (http://gateway:80) and internal E2E clients continue working seamlessly.
		servers["internal_http"] = map[string]any{
			"listen": []string{":80"},
			"automatic_https": map[string]any{
				"disable": true,
			},
			"trusted_proxies": map[string]any{
				"source": "static",
				"ranges": trustedCIDRs,
			},
			"trusted_proxies_strict": 1,
			"routes":                 buildHTTPGuardRoutes(domain, aliases, strictDomainActive, false, st.HSTSEnabled, false),
		}
	}

	apps["http"] = map[string]any{
		"servers": servers,
	}

	return map[string]any{
		"admin": map[string]any{
			"listen":         "0.0.0.0:2019",
			"enforce_origin": true,
			"origins": []string{
				"gateway:2019",
				"127.0.0.1:2019",
				"localhost:2019",
			},
		},
		"apps": apps,
	}, nil
}

func buildTLSAndPKIApps(tlsMode string, subjects []string, st db.IngressSettings, cfToken, keyPEM string) (map[string]any, map[string]any, error) {
	switch tlsMode {
	case "acme_http":
		var issuers []map[string]any
		if st.ACMEStaging {
			acme := map[string]any{
				"module": "acme",
				"ca":     LetsEncryptStagingCA,
			}
			if st.ACMEEmail != "" {
				acme["email"] = st.ACMEEmail
			}
			issuers = append(issuers, acme)
		} else {
			acme := map[string]any{"module": "acme"}
			if st.ACMEEmail != "" {
				acme["email"] = st.ACMEEmail
			}
			zerossl := map[string]any{"module": "zerossl"}
			issuers = append(issuers, acme, zerossl)
		}
		return map[string]any{
			"automation": map[string]any{
				"policies": []map[string]any{
					{
						"subjects": subjects,
						"issuers":  issuers,
					},
				},
			},
		}, nil, nil

	case "acme_dns_cloudflare":
		if strings.TrimSpace(cfToken) == "" {
			return nil, nil, fmt.Errorf("cloudflare API token is required for acme_dns_cloudflare TLS mode")
		}
		issuer := map[string]any{
			"module": "acme",
			"challenges": map[string]any{
				"dns": map[string]any{
					"provider": map[string]any{
						"name":      "cloudflare",
						"api_token": cfToken,
					},
				},
			},
		}
		if st.ACMEEmail != "" {
			issuer["email"] = st.ACMEEmail
		}
		if st.ACMEStaging {
			issuer["ca"] = LetsEncryptStagingCA
		}
		return map[string]any{
			"automation": map[string]any{
				"policies": []map[string]any{
					{
						"subjects": subjects,
						"issuers":  []map[string]any{issuer},
					},
				},
			},
		}, nil, nil

	case "custom_pem":
		if strings.TrimSpace(st.CustomCertPEM) == "" || strings.TrimSpace(keyPEM) == "" {
			return nil, nil, fmt.Errorf("custom certificate PEM and private key PEM are required for custom_pem TLS mode")
		}
		return map[string]any{
			"certificates": map[string]any{
				"load_pem": []map[string]any{
					{
						"certificate": strings.TrimSpace(st.CustomCertPEM),
						"key":         strings.TrimSpace(keyPEM),
					},
				},
			},
		}, nil, nil

	case "internal_ca":
		return map[string]any{
				"automation": map[string]any{
					"policies": []map[string]any{
						{
							"subjects": subjects,
							"issuers": []map[string]any{
								{
									"module": "internal",
									"ca":     "local",
								},
							},
						},
					},
				},
			}, map[string]any{
				"certificate_authorities": map[string]any{
					"local": map[string]any{
						"name":          "Smoker Internal Root CA",
						"install_trust": false,
					},
				},
			}, nil

	default:
		return nil, nil, fmt.Errorf("unsupported tls_mode %q", tlsMode)
	}
}

func buildHTTPGuardRoutes(domain string, aliases []string, strictDomainOnly, forceHTTPS, hstsEnabled, allowACME bool) []map[string]any {
	var routes []map[string]any

	if domain != "" && len(aliases) > 0 {
		routes = append(routes, map[string]any{
			"match": []map[string]any{
				{"host": aliases},
			},
			"handle": []map[string]any{
				stripServerHeaderHandler(),
				{
					"handler":     "static_response",
					"status_code": 308,
					"headers": map[string][]string{
						"Location": {"https://" + domain + "{http.request.uri}"},
					},
				},
			},
			"terminal": true,
		})
	}

	if domain != "" && forceHTTPS {
		// When running public HTTP (:80) with forceHTTPS, redirect canonical domain requests to HTTPS (308).
		// Note: Caddy's HTTP-01 challenge handler intercepts /.well-known/acme-challenge/* automatically
		// when tls.automation is configured; we avoid matching it explicitly here when allowACME is true.
		match := map[string]any{"host": []string{domain}}
		if allowACME {
			match["not"] = []map[string]any{
				{"path": []string{"/.well-known/acme-challenge/*"}},
			}
		}
		routes = append(routes, map[string]any{
			"match": []map[string]any{match},
			"handle": []map[string]any{
				stripServerHeaderHandler(),
				{
					"handler":     "static_response",
					"status_code": 308,
					"headers": map[string][]string{
						"Location": {"https://" + domain + "{http.request.uri}"},
					},
				},
			},
			"terminal": true,
		})
	}

	if strictDomainOnly && domain != "" {
		// Allow only the canonical domain (unless forceHTTPS already redirected it above); block all raw IP / foreign Hosts.
		if !forceHTTPS {
			routes = append(routes, map[string]any{
				"match": []map[string]any{
					{"host": []string{domain}},
				},
				"handle": []map[string]any{
					{
						"handler": "subroute",
						"routes":  proxyRoutes(true, hstsEnabled, false),
					},
				},
				"terminal": true,
			})
		}
		routes = append(routes, rejectUnknownHostRoute())
		return routes
	}

	routes = append(routes, proxyRoutes(true, hstsEnabled, false)...)
	return routes
}

func buildHTTPSRoutes(domain string, aliases []string, hstsEnabled, strictDomainOnly bool) []map[string]any {
	var routes []map[string]any

	if len(aliases) > 0 {
		routes = append(routes, map[string]any{
			"match": []map[string]any{
				{"host": aliases},
			},
			"handle": []map[string]any{
				stripServerHeaderHandler(),
				{
					"handler":     "static_response",
					"status_code": 308,
					"headers": map[string][]string{
						"Location": {"https://" + domain + "{http.request.uri}"},
					},
				},
			},
			"terminal": true,
		})
	}

	routes = append(routes, map[string]any{
		"match": []map[string]any{
			{"host": []string{domain}},
		},
		"handle": []map[string]any{
			{
				"handler": "subroute",
				"routes":  proxyRoutes(true, hstsEnabled, false),
			},
		},
		"terminal": true,
	})

	if strictDomainOnly {
		routes = append(routes, rejectUnknownHostRoute())
	} else {
		routes = append(routes, proxyRoutes(true, hstsEnabled, false)...)
	}
	return routes
}

func rejectUnknownHostRoute() map[string]any {
	return map[string]any{
		"handle": []map[string]any{
			stripServerHeaderHandler(),
			{
				"handler":     "static_response",
				"status_code": 403,
				"close":       true,
			},
		},
		"terminal": true,
	}
}

func stripServerHeaderHandler() map[string]any {
	return map[string]any{
		"handler": "headers",
		"response": map[string]any{
			"delete": []string{"Server", "X-Powered-By"},
		},
	}
}

func proxyRoutes(withSecurityHeaders, hstsEnabled, loopback bool) []map[string]any {
	var routes []map[string]any

	if withSecurityHeaders {
		setHeaders := map[string][]string{
			"X-Content-Type-Options":    {"nosniff"},
			"X-Frame-Options":           {"SAMEORIGIN"},
			"Referrer-Policy":           {"strict-origin-when-cross-origin"},
			"Permissions-Policy":        {"camera=(), microphone=(), geolocation=(), payment=(), usb=()"},
			"Cross-Origin-Opener-Policy": {"same-origin"},
			"Content-Security-Policy":   {DefaultCSPHeader},
		}
		if hstsEnabled {
			setHeaders["Strict-Transport-Security"] = []string{"max-age=31536000; includeSubDomains"}
		}
		routes = append(routes, map[string]any{
			"handle": []map[string]any{
				{
					"handler": "headers",
					"response": map[string]any{
						"delete": []string{"Server", "X-Powered-By"},
						"set":    setHeaders,
					},
				},
			},
		})
		// Enforce strict no-referrer on isolated read-only share routes so signed share tokens never leak in Referer headers.
		routes = append(routes, map[string]any{
			"match": []map[string]any{
				{"path": []string{"/share/*", "/api/share/*"}},
			},
			"handle": []map[string]any{
				{
					"handler": "headers",
					"response": map[string]any{
						"set": map[string][]string{
							"Referrer-Policy": {"no-referrer"},
							"Cache-Control":   {"no-store"},
						},
					},
				},
			},
		})
	}

	reqHeaders := map[string][]string{
		"Host":      {"{http.request.host}"},
		"X-Real-IP": {"{http.request.remote.host}"},
	}
	if loopback {
		reqHeaders["X-Forwarded-Proto"] = []string{"{http.request.scheme}"}
	}

	routes = append(routes,
		map[string]any{
			"match": []map[string]any{
				{"path": []string{"/ws/*"}},
			},
			"handle": []map[string]any{
				{
					"handler":        "reverse_proxy",
					"flush_interval": -1,
					"upstreams": []map[string]any{
						{"dial": "central:8080"},
					},
					"headers": map[string]any{
						"request": map[string]any{
							"set": reqHeaders,
						},
					},
				},
			},
			"terminal": true,
		},
		map[string]any{
			"match": []map[string]any{
				{"path": []string{"/api/*", "/healthz", "/readyz"}},
			},
			"handle": []map[string]any{
				{
					"handler": "reverse_proxy",
					"upstreams": []map[string]any{
						{"dial": "central:8080"},
					},
					"headers": map[string]any{
						"request": map[string]any{
							"set": reqHeaders,
						},
					},
				},
			},
			"terminal": true,
		},
		map[string]any{
			"handle": []map[string]any{
				{
					"handler": "reverse_proxy",
					"upstreams": []map[string]any{
						{"dial": "web:3000"},
					},
					"headers": map[string]any{
						"request": map[string]any{
							"set": reqHeaders,
						},
					},
				},
			},
			"terminal": true,
		},
	)

	return routes
}

func cleanStringSlice(items []string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		c := strings.ToLower(strings.TrimSpace(s))
		if c != "" {
			out = append(out, c)
		}
	}
	return out
}
