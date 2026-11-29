-- 团队公网门户账号与会话：
-- 每个团队最多一条门户登录凭证（team_id 主键，删除团队时级联清理）；
-- 支持独立密码（PBKDF2-SHA256 慢哈希）、RFC 6238 TOTP 二步验证（防 30s 窗口重放）与服务端随机 HttpOnly 会话。

CREATE TABLE team_portal_accounts (
    team_id         INTEGER PRIMARY KEY REFERENCES teams(id) ON DELETE CASCADE,
    password_hash   TEXT    NOT NULL,
    totp_secret     TEXT    NOT NULL DEFAULT '',
    totp_enabled    INTEGER NOT NULL DEFAULT 0,
    last_totp_step  INTEGER NOT NULL DEFAULT 0,
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    last_login_at   INTEGER
);

CREATE TABLE team_portal_sessions (
    token_hash   TEXT    PRIMARY KEY,
    team_id      INTEGER NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL
);

CREATE INDEX idx_team_portal_sessions_team ON team_portal_sessions(team_id);
CREATE INDEX idx_team_portal_sessions_exp  ON team_portal_sessions(expires_at);
