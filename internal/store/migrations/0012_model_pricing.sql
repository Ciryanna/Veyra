-- 0012: 模型级计费。价格挂在目录模型上（一个模型一份标准价），不再按供应商区分；
-- usage_events 记录 catalog_slug 快照供按模型聚合。

ALTER TABLE catalog_models ADD COLUMN price_in_nano  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE catalog_models ADD COLUMN price_out_nano INTEGER NOT NULL DEFAULT 0;

ALTER TABLE usage_events ADD COLUMN catalog_slug TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_usage_catalog_time ON usage_events(catalog_slug, created_at);
