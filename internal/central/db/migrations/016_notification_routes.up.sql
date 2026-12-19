CREATE TABLE IF NOT EXISTS notification_routes (
    id UUID PRIMARY KEY,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('target', 'group', 'default')),
    target_id UUID NULL REFERENCES targets(id) ON DELETE CASCADE,
    group_id UUID NULL REFERENCES target_groups(id) ON DELETE CASCADE,
    channel_id UUID NOT NULL REFERENCES alert_channels(id) ON DELETE CASCADE,
    telegram_thread_id BIGINT NULL CHECK (telegram_thread_id IS NULL OR telegram_thread_id > 0),
    topic_label TEXT NOT NULL DEFAULT '',
    severity_filter TEXT NOT NULL DEFAULT 'inherit' CHECK (severity_filter IN ('inherit', 'all', 'critical')),
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT notification_routes_scope_chk CHECK (
        (scope_type = 'target' AND target_id IS NOT NULL AND group_id IS NULL) OR
        (scope_type = 'group' AND group_id IS NOT NULL AND target_id IS NULL) OR
        (scope_type = 'default' AND target_id IS NULL AND group_id IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_notification_routes_scope
    ON notification_routes (scope_type, target_id, group_id);

CREATE INDEX IF NOT EXISTS idx_notification_routes_channel
    ON notification_routes (channel_id);
