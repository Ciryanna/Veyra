-- 0009: 集群节点与 Mesh 路由归属（单主机控制面 + 无限副机节点）

CREATE TABLE nodes (
    id              TEXT    PRIMARY KEY,
    name            TEXT    NOT NULL,
    description     TEXT    NOT NULL DEFAULT '',
    is_hub          INTEGER NOT NULL DEFAULT 0,
    internal_url    TEXT    NOT NULL DEFAULT '',
    public_url      TEXT    NOT NULL DEFAULT '',
    ingress_enabled INTEGER NOT NULL DEFAULT 0,
    enabled         INTEGER NOT NULL DEFAULT 1,
    token_hash      TEXT    NOT NULL DEFAULT '',
    status          TEXT    NOT NULL DEFAULT 'offline' CHECK(status IN ('hub','online','offline')),
    last_rtt_ms     INTEGER NOT NULL DEFAULT 0,
    last_seen_at    INTEGER NOT NULL DEFAULT 0,
    version         TEXT    NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);

CREATE TABLE cluster_meta (
    key        TEXT    PRIMARY KEY,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL
);

INSERT INTO nodes (
    id, name, description, is_hub, internal_url, public_url,
    ingress_enabled, enabled, token_hash, status,
    last_rtt_ms, last_seen_at, version, created_at, updated_at
) VALUES (
    'node-1', '一号机（主机）', '控制面主机，保存全量配置、团队、密钥与账单数据库',
    1, '', '', 1, 1, '', 'hub', 0, 0, '',
    CAST(strftime('%s', 'now') AS INTEGER) * 1000,
    CAST(strftime('%s', 'now') AS INTEGER) * 1000
);

ALTER TABLE providers ADD COLUMN node_id TEXT NOT NULL DEFAULT 'node-1';
