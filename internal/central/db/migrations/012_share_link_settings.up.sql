SET lock_timeout = '3s';

ALTER TABLE system_settings
    ADD COLUMN IF NOT EXISTS alert_link_mode      TEXT    NOT NULL DEFAULT 'share',
    ADD COLUMN IF NOT EXISTS share_link_ttl_hours INTEGER NOT NULL DEFAULT 168;

ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_alert_link_mode_check;
ALTER TABLE system_settings
    ADD CONSTRAINT system_settings_alert_link_mode_check
    CHECK (alert_link_mode IN ('share', 'dashboard'));

ALTER TABLE system_settings DROP CONSTRAINT IF EXISTS system_settings_share_link_ttl_hours_check;
ALTER TABLE system_settings
    ADD CONSTRAINT system_settings_share_link_ttl_hours_check
    CHECK (share_link_ttl_hours BETWEEN 0 AND 8760);
