-- 0008: 团队四维可组合共享预算（每日/每周/每月/累计，与单 Key 预算模型完全一致，全部已配置维度同时生效）

ALTER TABLE teams ADD COLUMN budget_daily_nano   INTEGER NOT NULL DEFAULT 0;
ALTER TABLE teams ADD COLUMN budget_weekly_nano  INTEGER NOT NULL DEFAULT 0;
ALTER TABLE teams ADD COLUMN budget_monthly_nano INTEGER NOT NULL DEFAULT 0;
ALTER TABLE teams ADD COLUMN budget_total_nano   INTEGER NOT NULL DEFAULT 0;

-- 无损迁移历史单周期团队预算到对应的独立维度列
UPDATE teams SET budget_daily_nano   = budget_nano WHERE budget_nano > 0 AND budget_period = 'daily';
UPDATE teams SET budget_weekly_nano  = budget_nano WHERE budget_nano > 0 AND budget_period = 'weekly';
UPDATE teams SET budget_monthly_nano = budget_nano WHERE budget_nano > 0 AND (budget_period = 'monthly' OR budget_period = '');
UPDATE teams SET budget_total_nano   = budget_nano WHERE budget_nano > 0 AND budget_period = 'total';
