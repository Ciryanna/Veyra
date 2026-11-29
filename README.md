<p align="left">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="logo/logo-horizontal-white.svg" />
    <source media="(prefers-color-scheme: light)" srcset="logo/logo-horizontal.svg" />
    <img alt="Veyra" src="logo/logo-horizontal.svg" height="68" />
  </picture>
</p>

# Veyra

自用 BYOK LLM 网关：统一管理你的各家 API Key，一个入口服务你的全部应用。

- **透传优先**：网关不改写协议体（OpenAI chat 只动 `model` 与 `stream_options`；Gemini 连 body 都不动），没有转换损耗，上游错误原样透传。
- **BYOK 专用**：全部上游凭证都是 API Key，没有订阅、没有分发，只给你的应用用——每个应用签发一个虚拟 Key（vkey），按应用看用量与成本。
- **单二进制**：Go + `modernc.org/sqlite`（纯静态、无 CGO）+ `go:embed` 内嵌 Web 控制台。一个可执行文件 + 一个 SQLite 文件就是全部部署物。
- **主机 + 无限副机 Mesh 集群**：一号机为主机（唯一数据库、管理控制台与全部加密上游密钥）；二/三/四号副机全无库内存运行，经 Tailscale 自动拉取加密快照并支持直连任意节点的 Mesh 出站与就近业务接入，零双份配置、零占位记录。

## 快速开始

```bash
# 构建（首次需构建前端；之后只重跑 go build 即可）
cd web && npm install && npm run build && cd ..
go build -o veyra ./cmd/veyra

# 登记上游与模型（CLI 即配置面；--api-key 也可用环境变量 VEYRA_UPSTREAM_KEY 传入避免进 shell 历史）
./veyra provider add --name deepseek --base-url https://api.deepseek.com/v1 --api-key sk-xxx
./veyra model add --provider deepseek --name deepseek-chat --price-in 0.27 --price-out 1.10

# 创建团队并签发虚拟 key（所有 key 必须归属团队，明文只显示这一次）
./veyra team add --name main --desc "主应用团队"
./veyra vkey add --team main --app qa-bot --purpose 生产 --budget-daily 5 --budget-monthly 50

# 启动
./veyra serve                          # 默认 :8080，UI 在 http://localhost:8080
```

调用（OpenAI SDK 把 `base_url` 指向网关即可）：

```bash
curl http://localhost:8080/v1/chat/completions \
  -H "Authorization: Bearer vk-..." \
  -H "Content-Type: application/json" \
  -d '{"model":"deepseek/deepseek-chat","messages":[{"role":"user","content":"你好"}]}'
```

模型名写作 `provider/model` 或虚拟路由名（如 `cn-deepseek`、`free`）。严格白名单默认开启：只有登记在对应 Provider 白名单且启用的模型才允许调用或加入路由，未登记模型一律返回 `403 model_not_allowed`。

## 端点矩阵

| 端点 | 协议 | 认证头（填 vkey） | 上游认证 |
|---|---|---|---|
| `POST /v1/chat/completions` | OpenAI Chat（SSE + tool calls） | `Authorization: Bearer` | Bearer |
| `POST /v1/responses` | OpenAI Responses | Bearer | Bearer |
| `POST /v1/messages` | Anthropic Messages（Claude Code 直连） | `x-api-key` | x-api-key + anthropic-version |
| `POST /v1/systemone` | TypeSafe Jev（System One 决策模型） | Bearer | Bearer |
| `POST /v1beta/models/{provider/}model:method` | Gemini 原生（含 `?alt=sse` 流式与模型列表） | `x-goog-api-key` | x-goog-api-key |
| `POST /v1beta/decisions` / `POST /v1/decisions` | Gemini Decisions API（如 `gemini-decision-1`） | `x-goog-api-key` | x-goog-api-key |
| `GET /v1/models` | OpenAI 模型列表 | Bearer | — |
| `/admin/api/*` + `/` | 管理 API + Web 控制台 | `Bearer $VEYRA_ADMIN_TOKEN` | — |

三种凭证头指向同一个 vkey 空间：客户端用哪个生态的 SDK 就发哪个头。provider `kind` 与端点形态强绑定（`anthropic` 走 `/v1/messages`、`gemini` 走 `/v1beta/models/*`），不匹配会在网关层被早拒绝而不是拿到上游的诡异错误。

## CLI 参考

```
veyra serve                                启动网关
veyra node add --id ID --name N [--internal-url U] [--public-url U] [--ingress]
veyra node list|rotate-token|remove
veyra provider add --name N --kind K --base-url U --api-key K [--node ID] [--region R]
veyra provider list|enable|disable|remove
veyra model add --provider P --name N [--upstream U] [--price-in F] [--price-out F]
veyra model list|enable|disable|remove
veyra route add --name N [--kind K] [--strategy priority|weighted] [--desc D] --target P/M[:prio[:weight]]
veyra route list|enable|disable|remove
veyra team add --name N [--desc D] [--budget-usd F] [--budget-period daily|weekly|monthly|total] [--allow R1,R2]
veyra team list|remove
veyra vkey add --team T --app A [--purpose P] [--budget-daily F] [--budget-weekly F] [--budget-monthly F] [--budget-total F]
veyra vkey budget --app T/A [--budget-daily F] [--budget-weekly F] [--budget-monthly F] [--budget-total F]
veyra vkey list [--team T] | rotate|remove
veyra dim add --key K [--label L] [--desc D]
veyra dim list|enable|disable|remove
veyra usage [--by team|vkey|provider|dim:K] [--team T] [--dim-key K --dim-value V] [--since 24h|7d|30d] [--export FILE|-]
veyra crypto migrate
```

- `--kind`：`openai-compat`（默认）｜`anthropic`｜`gemini`｜`systemone`
- `--base-url`：与 OpenAI SDK 的 `base_url` 一致（通常含 `/v1`）；anthropic 填 `https://api.anthropic.com/v1`；gemini 填 `https://generativelanguage.googleapis.com/v1beta`
- `--price-in/--price-out`：USD / 百万 token（如 `0.27`）。**非零即更新**，0/缺省保留原价
- `vkey rotate <team/name>`：原地轮换凭证（旧 key 立即失效，保留团队归属、四维预算与历史账单）
- `X-Veyra-<key>` 自定义统计维度：先用 `veyra dim add --key user --label 客户` 或控制台「登记维度」登记字段名，客户端在任意协议请求头附带 `X-Veyra-User: alice` 即可按维度聚合、下钻与导出 CSV；全部 `X-Veyra-*` 头在转发上游前自动剥离，不向上游泄露内部标识

## 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `VEYRA_LISTEN` | `:8080` | 监听地址 |
| `VEYRA_DB` | `veyra.db` | SQLite 文件路径 |
| `VEYRA_ENV` | `prod` | `dev` 输出文本日志 + debug 级别 |
| `VEYRA_ADMIN_TOKEN` | 空 | 管理端令牌；**空 = 不注册管理路由**（纯转发面） |
| `VEYRA_ROLE` | `standalone` | `hub`（主机）｜`worker`（无库副机）｜`standalone`（兼容 `primary`/`egress`） |
| `VEYRA_NODE_ID` | 主机 `node-1` | 当前节点 ID；副机必填（如 `node-2`、`jp-edge`） |
| `VEYRA_HUB_URL` / `VEYRA_NODE_TOKEN` | 空 | 副机连接主机内网口基址与一次性签发的 `vn-...` 节点令牌 |
| `VEYRA_INTERNAL_LISTEN` / `VEYRA_INTERNAL_URL` | 副机 `:9090` | 节点 Tailscale 内网监听端口与本机对外宣告的 Tailscale 内网基址 |
| `VEYRA_SYNC_INTERVAL` | `10s` | 副机从主机同步只读内存快照的周期 |
| `VEYRA_EGRESS_URL` / `VEYRA_EGRESS_KEY` | 空 | 旧版 `primary` 节点兼容参数 |
| `VEYRA_CB_THRESHOLD` | `5` | 上游连续失败熔断阈值（仅计网络错误与 `502`/`503`/`504`；`0` 关闭熔断） |
| `VEYRA_CB_COOLDOWN` | `30s` | 熔断冷却时长，到期进入半开放行单个探测请求 |
| `VEYRA_RETRY_MAX` | `1` | 首字节前瞬时网络错误最大重试次数（`0`–`3`；已收到响应或进入 SSE 后绝不重试） |
| `VEYRA_CRYPTO_KEY` | 空 | 可选上游 API Key 静态加密口令（AES-256-GCM，`enc:v1:`；留空保持明文兼容） |

配置只走环境变量；providers/models/vkeys 等业务数据一律进 SQLite（CLI/UI 管理）。

## 多节点 Mesh 集群（一号机主机 + 无限副机扩展）

```
客户端/应用 ──> 任意已开启接入的节点（主机或副机，共享同一套团队/预算/vk 密钥）
                 │
                 ├── 命中本节点 Provider ──> 本机直接出站调用上游
                 └── 命中其他节点 Provider ──Tailscale直连──> 目标节点 /internal/relay ──> 上游
```

- **主机（`node-1`）**：托管 SQLite、管理控制台与全部加密上游密钥（AES-256-GCM 静态加密）；可随时通过控制台或 `veyra node add` 添加 `node-2`、`node-3`…
- **副机（`VEYRA_ROLE=worker`）**：**零 SQLite、零本地控制台、零管理暴露面**。启动后每 10s 从主机拉取只读内存快照（`X-Veyra-*` 白名单、四维预算、路由与解密后的上游凭据），本地 0ms 鉴权计费，每 2s 将 `usage_events` 异步批量回传主机入库。
- **按需对外接入**：每台节点均可在主机「集群节点」面板独立开关「对外 API 接入（`ingress_enabled`）」——关闭时该节点对外返回 503，但仍保留 `/internal/relay` 供其他节点经内网调它出站。

```bash
# 1. 主机（一号机）启动，物理拆分公网业务/门户口与内网超管/集群内部口
VEYRA_ROLE=hub \
VEYRA_LISTEN=:8080 \
VEYRA_ADMIN_LISTEN=100.64.0.1:8081 \
VEYRA_INTERNAL_URL=http://100.64.0.1:8081 \
VEYRA_ADMIN_TOKEN=<超管令牌> \
VEYRA_CRYPTO_KEY=<静态加密主口令> \
./veyra serve

# 2. 在主机登记二号机、并将需要海外出口的 Provider 分配到 node-2
./veyra node add --id node-2 --name "二号机 · 东京" --internal-url http://100.64.0.2:9090 --ingress
./veyra provider add --name openai --base-url https://api.openai.com/v1 --api-key sk-xxx --node node-2

# 3. 在东京机器启动无库副机（即使不开放公网业务口，也可设 VEYRA_LISTEN=off 只作内网出口）
VEYRA_ROLE=worker \
VEYRA_NODE_ID=node-2 \
VEYRA_HUB_URL=http://100.64.0.1:8081 \
VEYRA_NODE_TOKEN=vn-... \
VEYRA_INTERNAL_LISTEN=100.64.0.2:9090 \
VEYRA_INTERNAL_URL=http://100.64.0.2:9090 \
VEYRA_LISTEN=:8080 \
./veyra serve
```

## 公网部署：双监听隔离与团队门户

面向公网部署时，可通过 `VEYRA_ADMIN_LISTEN` 将**内网超管面**与**公网转发 + 团队门户面**物理拆开：

```bash
# 公网端口 (:8080)：只挂 LLM 代理端点（/v1/*、/v1beta/*）与团队门户（/ 与 /portal/api/*），/admin/api/* 直接 404
# 内网 Tailscale 端口 (100.x.y.z:8081)：独享完整超管控制台与 /admin/api/*（沿用 VEYRA_ADMIN_TOKEN，脚本与 CLI 零改动）
VEYRA_LISTEN=:8080 \
VEYRA_ADMIN_LISTEN=100.64.0.10:8081 \
VEYRA_ADMIN_TOKEN=<超管令牌> \
VEYRA_CRYPTO_KEY=<静态加密主口令> \
./veyra serve

# 为团队开通公网门户登录（生成一次性初始密码与 TOTP 密钥/二维码，由超管交付团队扫码导入验证器）
./veyra team portal enable --name main
```

团队负责人登录公网门户（强制手填团队名 + 密码 + 6 位 OTP，服务端 `HttpOnly` Cookie 会话；密码与 OTP 均只能由超管在内网后台或 CLI 重置）后，只能查看本团队用量、管理本团队虚拟 Key 及子预算、只读查看获准模型与超管登记的统计维度，无法访问 Providers、全局路由或其他团队数据。

## 成本核算

- 价格单位为 **USD / 百万 token**（CLI/UI 的人类单位），存储为整数 nanoUSD/token（`$0.27/Mtok` → `270`），一次整数乘加即得成本，无浮点累计误差。
- **记账时锁定**：每次调用的成本按当时的价格表记入 `usage_events`，之后改价不改历史。
- 未定价模型成本记 0（显示 `—`）——与 token 缺失同理，宁可 0 让配置问题可见，不做估算。
- Jev 只收输入费：`--price-in 0.042`，输出价留 0。

## 架构

```
cmd/veyra/          main + CLI 子命令（装配与生命周期，无业务规则）
internal/
  config/           环境变量加载与校验（启动失败优于运行期带病）
  store/            SQLite 访问层（WAL + _txlock=immediate + embed migrations）
  provider/         上游转发（URL 构造、认证头、SSE 逐行透传、usage 提取）
  httpapi/          路由 + 认证 + 透传 + 记账 + 管理 API + embed UI
web/                React 控制台（Vite + Tailwind，产物进 internal/httpapi/webdist）
```

设计要点（详见各包注释）：

- **透传不改写**：OpenAI chat 仅重写 `model`、注入 `stream_options.include_usage`（上游不认识时自动剥掉重发一次）；Gemini 的 model 在 URL 路径里，body 零改动。
- **usage 字段级合并**：一套 `StreamSSE` 兼容四种协议的流式 usage 出现模式（OpenAI 独立 chunk / Anthropic start+delta 分置 / Responses completed 一次给全 / Gemini 累计值）。
- **错误透传**：上游已应答的错误（含 4xx/5xx）原样回传客户端，网关不吞不重写——排查不能断在网关这层。成败都记账。
- **凭证边界**：上游真实 key 只存 egress 节点的库；vkey 只存 SHA-256 哈希；UI/列表永远只回脱敏值。

## 与 Bifrost 的关系

Veyra 是 Bifrost（maximhq/bifrost，Apache 2.0）的极简重写：砍掉 failover/负载均衡/语义缓存/MCP/agent 网关/多租户，只保留"BYOK 统一管理 + 透传 + 记账"这一条主线。provider 层的概念划分与上游对齐，新增 provider 时按上游同名包 port——对照表见 [docs/upstream-mapping.md](docs/upstream-mapping.md)。

## 测试

```bash
go test ./...        # store/provider/httpapi 三层，含双节点级联链路
cd web && npm run build   # 前端类型检查 + 产物
```

## License

[Apache-2.0](LICENSE)。上游 [Bifrost](https://github.com/maximhq/bifrost)（Apache-2.0）的极简重写，对照关系见 [docs/upstream-mapping.md](docs/upstream-mapping.md)。
