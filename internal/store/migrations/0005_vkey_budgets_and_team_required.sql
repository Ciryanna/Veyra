-- 0005: 团队预算支持 weekly + 单 Key 四维可组合预算（每日/每周/每月/累计）+ 消除孤立 Key

-- 1. 重建 teams 表，放宽 budget_period 的 CHECK 约束以支持 weekly
CREATE TABLE teams_new (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    name           TEXT    NOT NULL UNIQUE,
    description    TEXT    NOT NULL DEFAULT '',
    budget_nano    INTEGER NOT NULL DEFAULT 0,
    budget_period  TEXT    NOT NULL DEFAULT 'monthly' CHECK(budget_period IN ('total','daily','weekly','monthly')),
    allowed_models TEXT    NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL
);

INSERT INTO teams_new (id, name, description, budget_nano, budget_period, allowed_models, created_at, updated_at)
SELECT id, name, description, budget_nano, budget_period, allowed_models, created_at, updated_at
FROM teams;

DROP TABLE teams;
ALTER TABLE teams_new RENAME TO teams;

-- 2. 单 Key 四维独立预算列（每日/每周/每月/累计，均可单独或组合启用）
ALTER TABLE vkeys ADD COLUMN budget_daily_nano INTEGER NOT NULL DEFAULT 0;
ALTER TABLE vkeys ADD COLUMN budget_weekly_nano INTEGER NOT NULL DEFAULT 0;
ALTER TABLE vkeys ADD COLUMN budget_monthly_nano INTEGER NOT NULL DEFAULT 0;
ALTER TABLE vkeys ADD COLUMN budget_total_nano INTEGER NOT NULL DEFAULT 0;

-- 将旧单周期预算字段迁移到对应的独立维度列
UPDATE vkeys SET budget_daily_nano = budget_nano WHERE budget_nano > 0 AND budget_period = 'daily';
UPDATE vkeys SET budget_monthly_nano = budget_nano WHERE budget_nano > 0 AND (budget_period = 'monthly' OR budget_period = '');
UPDATE vkeys SET budget_total_nano = budget_nano WHERE budget_nano > 0 AND budget_period = 'total';

-- 3. 历史库若存在未分组（team_id IS NULL）虚拟 Key，自动创建 default 团队并归属
INSERT OR IGNORE INTO teams (name, description, budget_nano, budget_period, allowed_models, created_at, updated_at)
SELECT 'default', '自动迁移历史未分组 Key 产生的默认团队', 0, 'monthly', '',
       CAST(strftime('%s', 'now') AS INTEGER) * 1000,
       CAST(strftime('%s', 'now') AS INTEGER) * 1000
WHERE EXISTS (SELECT 1 FROM vkeys WHERE team_id IS NULL);

UPDATE vkeys
SET team_id = (SELECT id FROM teams WHERE name = 'default'),
    label = CASE WHEN label <> '' THEN label ELSE app_name END,
    app_name = CASE
        WHEN instr(app_name, '/') > 0 THEN app_name
        ELSE 'default/' || app_name
    END
WHERE team_id IS NULL;
