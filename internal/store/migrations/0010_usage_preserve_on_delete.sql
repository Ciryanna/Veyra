-- 0010: 允许删除已有历史用量记录的 vkey 与 provider（ON DELETE SET NULL），
-- 同时在 usage_events 快照 vkey_name / team_id / team_name / provider_name，确保审计账单与团队四维预算不丢失。

CREATE TABLE usage_events_new (
    id            INTEGER PRIMARY KEY,
    vkey_id       INTEGER REFERENCES vkeys(id) ON DELETE SET NULL,
    vkey_name     TEXT    NOT NULL DEFAULT '',
    team_id       INTEGER REFERENCES teams(id) ON DELETE SET NULL,
    team_name     TEXT    NOT NULL DEFAULT '',
    provider_id   INTEGER REFERENCES providers(id) ON DELETE SET NULL,
    provider_name TEXT    NOT NULL DEFAULT '',
    model         TEXT    NOT NULL,
    endpoint      TEXT    NOT NULL,
    input_tokens  INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    status_code   INTEGER NOT NULL DEFAULT 0,
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    cost_nano     INTEGER NOT NULL DEFAULT 0,
    error_msg     TEXT,
    created_at    INTEGER NOT NULL
);

INSERT INTO usage_events_new (
    id, vkey_id, vkey_name, team_id, team_name,
    provider_id, provider_name, model, endpoint,
    input_tokens, output_tokens, status_code, duration_ms,
    cost_nano, error_msg, created_at
)
SELECT
    e.id,
    e.vkey_id,
    COALESCE(v.app_name, ''),
    v.team_id,
    COALESCE(t.name, ''),
    e.provider_id,
    COALESCE(p.name, ''),
    e.model,
    e.endpoint,
    e.input_tokens,
    e.output_tokens,
    e.status_code,
    e.duration_ms,
    e.cost_nano,
    e.error_msg,
    e.created_at
FROM usage_events e
LEFT JOIN vkeys v ON v.id = e.vkey_id
LEFT JOIN teams t ON t.id = v.team_id
LEFT JOIN providers p ON p.id = e.provider_id;

DROP TABLE usage_events;
ALTER TABLE usage_events_new RENAME TO usage_events;

CREATE INDEX idx_usage_vkey_time ON usage_events(vkey_id, created_at);
CREATE INDEX idx_usage_team_time ON usage_events(team_id, created_at);
CREATE INDEX idx_usage_provider_time ON usage_events(provider_id, created_at);
