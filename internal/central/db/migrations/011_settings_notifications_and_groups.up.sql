SET lock_timeout = '3s';

ALTER TABLE system_settings
    ADD COLUMN IF NOT EXISTS public_base_url              TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS alert_timezone               TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS default_confirm_critical_sec INTEGER NOT NULL DEFAULT 25,
    ADD COLUMN IF NOT EXISTS default_confirm_warn_sec     INTEGER NOT NULL DEFAULT 60,
    ADD COLUMN IF NOT EXISTS default_recover_sec          INTEGER NOT NULL DEFAULT 45,
    ADD COLUMN IF NOT EXISTS noc_tv_allow_unauth          BOOLEAN,
    ADD COLUMN IF NOT EXISTS noc_tv_kiosk_token_enc       BYTEA;

ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_default_confirm_critical_sec_check;
ALTER TABLE system_settings
    ADD CONSTRAINT system_settings_default_confirm_critical_sec_check
    CHECK (default_confirm_critical_sec BETWEEN 0 AND 3600);

ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_default_confirm_warn_sec_check;
ALTER TABLE system_settings
    ADD CONSTRAINT system_settings_default_confirm_warn_sec_check
    CHECK (default_confirm_warn_sec BETWEEN 0 AND 3600);

ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_default_recover_sec_check;
ALTER TABLE system_settings
    ADD CONSTRAINT system_settings_default_recover_sec_check
    CHECK (default_recover_sec BETWEEN 0 AND 3600);

ALTER TABLE target_groups
    ADD COLUMN IF NOT EXISTS default_channel_ids JSONB NOT NULL DEFAULT '[]'::jsonb;
