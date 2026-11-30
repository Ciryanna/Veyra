-- 0011: 模型目录。以「模型」为中心，手动把虚拟路由与供应商直连挂到某个模型条目下，
-- 超管控制台与团队门户共用同一份目录（团队侧按白名单过滤）。
-- 条目按名称引用路由 / 直连模型（不设外键）：路由或模型被删除后目录不会失效，读取时标记为「已失效」。

CREATE TABLE catalog_models (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    slug        TEXT    NOT NULL UNIQUE,   -- 目录内唯一标识，如 deepseek-v4.1-flash
    name        TEXT    NOT NULL,          -- 展示名，如 DeepSeek V4.1 Flash
    vendor      TEXT    NOT NULL DEFAULT '', -- 厂商 / 家族，如 DeepSeek、千问
    description TEXT    NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1,
    sort_order  INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE TABLE catalog_entries (
    model_id INTEGER NOT NULL REFERENCES catalog_models(id) ON DELETE CASCADE,
    kind     TEXT    NOT NULL CHECK (kind IN ('route', 'direct')),
    ref      TEXT    NOT NULL,             -- route: 路由名；direct: provider/model
    PRIMARY KEY (kind, ref)                -- 一条路由 / 直连只能归属一个目录模型
);

CREATE INDEX idx_catalog_entries_model ON catalog_entries(model_id);
