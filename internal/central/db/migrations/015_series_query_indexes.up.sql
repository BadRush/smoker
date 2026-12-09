-- migrate:no-tx

CREATE INDEX IF NOT EXISTS idx_agg_1m_target_probe_bucket ON agg_1m (target_id, probe_id, bucket DESC);
CREATE INDEX IF NOT EXISTS idx_agg_5m_target_probe_bucket ON agg_5m (target_id, probe_id, bucket DESC);
CREATE INDEX IF NOT EXISTS idx_agg_1h_target_probe_bucket ON agg_1h (target_id, probe_id, bucket DESC);
