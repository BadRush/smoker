SET lock_timeout = '3s';

ALTER TABLE admin_config
    ADD COLUMN IF NOT EXISTS session_version INTEGER NOT NULL DEFAULT 1;

CREATE TABLE IF NOT EXISTS security_acl_settings (
    id                    SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    ip_acl_enabled        BOOLEAN     NOT NULL DEFAULT FALSE,
    web_allow_cidrs       JSONB       NOT NULL DEFAULT '[]'::jsonb,
    tv_acl_mode           TEXT        NOT NULL DEFAULT 'follow_web'
                          CHECK (tv_acl_mode IN ('follow_web', 'custom', 'open')),
    tv_allow_cidrs        JSONB       NOT NULL DEFAULT '[]'::jsonb,
    probe_acl_mode        TEXT        NOT NULL DEFAULT 'any'
                          CHECK (probe_acl_mode IN ('any', 'custom')),
    probe_allow_cidrs     JSONB       NOT NULL DEFAULT '[]'::jsonb,
    allow_public_share    BOOLEAN     NOT NULL DEFAULT TRUE,
    sub_user_enabled      BOOLEAN     NOT NULL DEFAULT FALSE,
    sub_username          TEXT        NOT NULL DEFAULT '',
    sub_password_hash     TEXT        NOT NULL DEFAULT '',
    sub_role              TEXT        NOT NULL DEFAULT 'readonly'
                          CHECK (sub_role IN ('readonly', 'operator')),
    sub_session_version   INTEGER     NOT NULL DEFAULT 1,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO security_acl_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;
