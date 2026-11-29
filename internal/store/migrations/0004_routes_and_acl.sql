-- Provider 严格模型白名单 + 团队级模型/路由访问范围 + 虚拟聚合路由。
--
-- 设计取舍：
--  * teams.allowed_models 存 JSON 字符串数组（空字符串 / '[]' 表示不限）；
--    支持精确路由名（如 "free"、"cn-deepseek"）、精确模型（"deepseek/deepseek-chat"）
--    与 provider 通配（"deepseek/*"）。
--  * routes 承载虚拟模型名（无需含 "/"），同协议纯透传，支持 priority（按优先级顺序降级）
--    与 weighted（按权重分流 + 失败降级）。
--  * route_targets 绑定到具体 provider 与其白名单内的 model_name。

ALTER TABLE teams ADD COLUMN allowed_models TEXT NOT NULL DEFAULT '';

CREATE TABLE routes (
    id          INTEGER PRIMARY KEY,
    name        TEXT NOT NULL UNIQUE,
    kind        TEXT NOT NULL CHECK (kind IN ('openai-compat', 'anthropic', 'gemini', 'systemone')),
    strategy    TEXT NOT NULL DEFAULT 'priority' CHECK (strategy IN ('priority', 'weighted')),
    description TEXT NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

CREATE TABLE route_targets (
    id          INTEGER PRIMARY KEY,
    route_id    INTEGER NOT NULL REFERENCES routes(id) ON DELETE CASCADE,
    provider_id INTEGER NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
    model_name  TEXT NOT NULL,
    priority    INTEGER NOT NULL DEFAULT 1,
    weight      INTEGER NOT NULL DEFAULT 1,
    enabled     INTEGER NOT NULL DEFAULT 1,
    UNIQUE (route_id, provider_id, model_name)
);

CREATE INDEX idx_route_targets_route ON route_targets(route_id, priority, id);
