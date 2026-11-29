-- 团队 / 应用分组与细分用途虚拟 Key 支持。
--
-- 设计取舍：
--  * teams 承载独立分组与可选的团队级共享周期预算（budget_nano=0 表示不限）。
--  * vkeys 增加可空 team_id（ON DELETE SET NULL 保证删团队不误杀现网凭证，
--    原有 Key 自动退回“未分组”）、label（团队内短名，如 prod/test/dev）与
--    purpose（用途标签，如 生产/测试/开发）。
--  * 保留 vkeys.app_name UNIQUE 作为规范全局标识（有团队时为 "<team>/<label>"，
--    无团队时为原 app_name），100% 兼容存量数据与既有 CLI/API。

CREATE TABLE teams (
    id            INTEGER PRIMARY KEY,
    name          TEXT NOT NULL UNIQUE,
    description   TEXT NOT NULL DEFAULT '',
    budget_nano   INTEGER NOT NULL DEFAULT 0,
    budget_period TEXT NOT NULL DEFAULT 'monthly'
                  CHECK (budget_period IN ('total', 'daily', 'monthly')),
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
);

ALTER TABLE vkeys ADD COLUMN team_id INTEGER REFERENCES teams(id) ON DELETE SET NULL;
ALTER TABLE vkeys ADD COLUMN label TEXT NOT NULL DEFAULT '';
ALTER TABLE vkeys ADD COLUMN purpose TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_vkeys_team ON vkeys(team_id);
CREATE UNIQUE INDEX idx_vkeys_team_label ON vkeys(team_id, label) WHERE team_id IS NOT NULL AND label <> '';
