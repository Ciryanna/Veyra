-- 0006: 自定义统计维度（登记字段）与请求标签表
CREATE TABLE usage_dimensions (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    key         TEXT    NOT NULL UNIQUE, -- 小写字母/数字/短横线，如 user / feature / course；对应请求头 X-Veyra-<key>
    label       TEXT    NOT NULL,        -- 展示名，如 用户 / 功能模块
    description TEXT    NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE TABLE usage_event_tags (
    event_id  INTEGER NOT NULL REFERENCES usage_events(id) ON DELETE CASCADE,
    dim_key   TEXT    NOT NULL,
    dim_value TEXT    NOT NULL,
    PRIMARY KEY (event_id, dim_key)
);

CREATE INDEX idx_usage_event_tags_dim ON usage_event_tags(dim_key, dim_value, event_id);
