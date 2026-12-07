SET lock_timeout = '3s';

CREATE TABLE IF NOT EXISTS ingress_settings (
    id                        SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    ingress_mode              TEXT        NOT NULL DEFAULT 'direct'
                              CHECK (ingress_mode IN ('direct', 'embedded_tls', 'external_proxy', 'tunnel')),
    domain                    TEXT        NOT NULL DEFAULT '',
    alias_domains             JSONB       NOT NULL DEFAULT '[]'::jsonb,
    tls_mode                  TEXT        NOT NULL DEFAULT 'off'
                              CHECK (tls_mode IN ('off', 'acme_http', 'acme_dns_cloudflare', 'custom_pem', 'internal_ca')),
    acme_email                TEXT        NOT NULL DEFAULT '',
    acme_staging              BOOLEAN     NOT NULL DEFAULT FALSE,
    cloudflare_api_token_enc  BYTEA,
    custom_cert_pem           TEXT        NOT NULL DEFAULT '',
    custom_key_pem_enc        BYTEA,
    force_https               BOOLEAN     NOT NULL DEFAULT TRUE,
    hsts_enabled              BOOLEAN     NOT NULL DEFAULT FALSE,
    block_direct_ip           BOOLEAN     NOT NULL DEFAULT TRUE,
    trusted_proxy_cidrs       JSONB       NOT NULL DEFAULT '["127.0.0.1/32","::1/128","10.0.0.0/8","172.16.0.0/12","192.168.0.0/16","fc00::/7"]'::jsonb,
    sync_public_base_url      BOOLEAN     NOT NULL DEFAULT TRUE,
    last_apply_status         TEXT        NOT NULL DEFAULT 'idle'
                              CHECK (last_apply_status IN ('idle', 'applied', 'failed')),
    last_apply_error          TEXT        NOT NULL DEFAULT '',
    last_applied_at           TIMESTAMPTZ,
    updated_at                TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO ingress_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
