package ingress

import (
	"fmt"
	"strings"
)

// GenerateProxySnippet produces hardened, copy-ready external reverse-proxy configs for Nginx, Caddy, or Traefik.
func GenerateProxySnippet(engine, domain string, aliases []string, appPort int) (string, error) {
	if appPort <= 0 || appPort > 65535 {
		appPort = 8080
	}
	cleanDomain := strings.ToLower(strings.TrimSpace(domain))
	if cleanDomain == "" {
		cleanDomain = "smoker.example.com"
	} else {
		var err error
		cleanDomain, err = ValidateDomain(cleanDomain)
		if err != nil {
			return "", err
		}
	}
	cleanAliases, err := ValidateAliasDomains(cleanDomain, aliases)
	if err != nil {
		return "", err
	}

	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "", "nginx":
		var b strings.Builder
		b.WriteString("map $http_upgrade $smoker_connection_upgrade {\n")
		b.WriteString("    default upgrade;\n")
		b.WriteString("    ''      close;\n")
		b.WriteString("}\n\n")
		if len(cleanAliases) > 0 {
			b.WriteString("server {\n")
			b.WriteString("    listen 80;\n")
			b.WriteString("    listen [::]:80;\n")
			b.WriteString("    listen 443 ssl http2;\n")
			b.WriteString("    listen [::]:443 ssl http2;\n")
			b.WriteString("    server_name " + strings.Join(cleanAliases, " ") + ";\n")
			b.WriteString("    server_tokens off;\n")
			b.WriteString("    return 308 https://" + cleanDomain + "$request_uri;\n")
			b.WriteString("}\n\n")
		}
		fmt.Fprintf(&b, `server {
    listen 80;
    listen [::]:80;
    server_name %s;
    server_tokens off;
    return 308 https://%s$request_uri;
}

server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name %s;
    server_tokens off;

    # ssl_certificate     /etc/letsencrypt/live/%s/fullchain.pem;
    # ssl_certificate_key /etc/letsencrypt/live/%s/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_prefer_server_ciphers off;

    client_max_body_size 16m;

    add_header X-Content-Type-Options "nosniff" always;
    add_header X-Frame-Options "SAMEORIGIN" always;
    add_header Referrer-Policy "strict-origin-when-cross-origin" always;
    add_header Permissions-Policy "camera=(), microphone=(), geolocation=(), payment=(), usb=()" always;

    location /ws/ {
        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $smoker_connection_upgrade;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_connect_timeout 15s;
        proxy_read_timeout 3600s;
        proxy_send_timeout 3600s;
        proxy_buffering off;
    }

    location / {
        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $smoker_connection_upgrade;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        proxy_connect_timeout 15s;
        proxy_read_timeout 120s;
    }
}
`, cleanDomain, cleanDomain, cleanDomain, cleanDomain, cleanDomain, appPort, appPort)
		return b.String(), nil

	case "caddy":
		var b strings.Builder
		if len(cleanAliases) > 0 {
			b.WriteString(strings.Join(cleanAliases, ", ") + " {\n")
			b.WriteString("    redir https://" + cleanDomain + "{uri} 308\n")
			b.WriteString("}\n\n")
		}
		fmt.Fprintf(&b, `%s {
    encode zstd gzip
    header {
        -Server
        -X-Powered-By
        X-Content-Type-Options "nosniff"
        X-Frame-Options "SAMEORIGIN"
        Referrer-Policy "strict-origin-when-cross-origin"
        Permissions-Policy "camera=(), microphone=(), geolocation=(), payment=(), usb=()"
    }
    reverse_proxy 127.0.0.1:%d {
        header_up Host {host}
        header_up X-Real-IP {remote_host}
        header_up X-Forwarded-Proto {scheme}
    }
}
`, cleanDomain, appPort)
		return b.String(), nil

	case "traefik":
		rule := fmt.Sprintf("Host(`%s`)", cleanDomain)
		return fmt.Sprintf(`http:
  routers:
    smoker:
      rule: "%s"
      entryPoints:
        - websecure
      tls:
        certResolver: letsencrypt
      middlewares:
        - smoker-headers
      service: smoker-gateway

  middlewares:
    smoker-headers:
      headers:
        contentTypeNosniff: true
        frameDeny: false
        customFrameOptionsValue: SAMEORIGIN
        referrerPolicy: strict-origin-when-cross-origin

  services:
    smoker-gateway:
      loadBalancer:
        servers:
          - url: "http://127.0.0.1:%d"
`, rule, appPort), nil

	default:
		return "", fmt.Errorf("unsupported proxy engine %q (expected nginx, caddy, or traefik)", engine)
	}
}
