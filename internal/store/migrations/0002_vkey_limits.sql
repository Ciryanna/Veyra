-- 0002: 为 vkeys 增加按应用维度的预算上限与速率限制（RPM）。
-- 0 = 不限制，完全向后兼容既有 vkey。

ALTER TABLE vkeys ADD COLUMN budget_nano   INTEGER NOT NULL DEFAULT 0;
ALTER TABLE vkeys ADD COLUMN budget_period TEXT    NOT NULL DEFAULT 'monthly'
    CHECK (budget_period IN ('total', 'daily', 'monthly'));
ALTER TABLE vkeys ADD COLUMN rpm_limit     INTEGER NOT NULL DEFAULT 0;
