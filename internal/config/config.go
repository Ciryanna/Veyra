// Package config 汇集全部启动配置。
//
// 刻意只走环境变量（参考 ciryanna-account 的形态）：单二进制 + 一个 SQLite 文件
// + env。providers/vkeys/model 等业务数据一律进数据库由 CLI/UI 管理，
// 配置文件不承载业务状态，避免"改了文件不生效/重启被回滚"两类事故。
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Role 是本节点在多节点集群或级联拓扑中的身份：
//
//	standalone — 默认单机模式（即 node-1 控制面，也支持扩展副机）。
//	hub        — 控制面主机（node-1）：持有数据库、超管控制台、团队门户与全部副机调度。
//	worker     — 无状态副机节点：不建数据库、不启超管端，定期从主机同步只读内存快照并异步回传用量。
//	primary    — 兼容旧二跳模式（国内主节点转发 overseas 到单一 egress）。
//	egress     — 兼容旧二跳模式（单一海外出口节点）。
type Role string

const (
	RoleStandalone Role = "standalone"
	RoleHub        Role = "hub"
	RoleWorker     Role = "worker"
	RolePrimary    Role = "primary"
	RoleEgress     Role = "egress"
)

type Config struct {
	Env             string // "dev" | "prod"
	ListenAddr      string // HTTP 监听地址（公网转发面 + 团队门户；worker 可设 off 关闭对外接入口）
	AdminListenAddr string // 可选：内网/Tailscale 专属超管监听地址（如 100.x.y.z:8081）；设置后公网口不挂 /admin/* 与 /internal/*
	DBPath          string // SQLite 文件路径（worker 模式不使用）
	AdminToken      string // 管理端令牌；空 = 不注册管理路由
	Role            Role

	// 多节点集群参数：
	NodeID             string        // VEYRA_NODE_ID：主机默认 node-1；worker 模式必填
	HubURL             string        // VEYRA_HUB_URL：worker 必填，主机内网基址（如 http://100.64.0.1:8081）
	NodeToken          string        // VEYRA_NODE_TOKEN：worker 必填，主机签发的 vn-... 令牌
	InternalListenAddr string        // VEYRA_INTERNAL_LISTEN：worker 内网监听口（默认 :9090，承载 /internal/relay 与探活）
	InternalURL        string        // VEYRA_INTERNAL_URL：本机可被集群其他节点直连的 Tailscale 内网基址
	SyncInterval       time.Duration // VEYRA_SYNC_INTERVAL：worker 同步快照间隔（默认 10s）

	// EgressURL/EgressKey 仅兼容旧 primary 模式使用。
	EgressURL string
	EgressKey string

	// 上游容错配置：三态熔断器 + 首字节前瞬时网络错误重试。
	CBThreshold int           // VEYRA_CB_THRESHOLD，默认 5（0 = 关闭熔断）
	CBCooldown  time.Duration // VEYRA_CB_COOLDOWN，默认 30s
	RetryMax    int           // VEYRA_RETRY_MAX，默认 1（范围 0-3）

	// 上游 API Key 静态落盘加密密钥（可选；留空则保持明文兼容）。
	CryptoKey string // VEYRA_CRYPTO_KEY
}

// LoadFromEnv 读取 VEYRA_* 环境变量。校验失败即启动失败——
// "带错误配置也能跑"会把问题推迟到最难排查的运行期。
func LoadFromEnv() (Config, error) {
	cfg := Config{
		Env:                envOr("VEYRA_ENV", "prod"),
		ListenAddr:         strings.TrimSpace(os.Getenv("VEYRA_LISTEN")),
		AdminListenAddr:    strings.TrimSpace(os.Getenv("VEYRA_ADMIN_LISTEN")),
		DBPath:             strings.TrimSpace(os.Getenv("VEYRA_DB")),
		AdminToken:         strings.TrimSpace(os.Getenv("VEYRA_ADMIN_TOKEN")),
		Role:               Role(envOr("VEYRA_ROLE", string(RoleStandalone))),
		NodeID:             strings.TrimSpace(os.Getenv("VEYRA_NODE_ID")),
		HubURL:             strings.TrimRight(strings.TrimSpace(os.Getenv("VEYRA_HUB_URL")), "/"),
		NodeToken:          strings.TrimSpace(os.Getenv("VEYRA_NODE_TOKEN")),
		InternalListenAddr: strings.TrimSpace(os.Getenv("VEYRA_INTERNAL_LISTEN")),
		InternalURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("VEYRA_INTERNAL_URL")), "/"),
		SyncInterval:       10 * time.Second,
		EgressURL:          strings.TrimRight(strings.TrimSpace(os.Getenv("VEYRA_EGRESS_URL")), "/"),
		EgressKey:          strings.TrimSpace(os.Getenv("VEYRA_EGRESS_KEY")),
		CBThreshold:        5,
		CBCooldown:         30 * time.Second,
		RetryMax:           1,
		CryptoKey:          strings.TrimSpace(os.Getenv("VEYRA_CRYPTO_KEY")),
	}
	if cfg.Role == RoleWorker {
		switch strings.ToLower(cfg.ListenAddr) {
		case "off", "disabled", "none":
			cfg.ListenAddr = ""
		}
		if cfg.InternalListenAddr == "" {
			cfg.InternalListenAddr = ":9090"
		}
	} else {
		if cfg.ListenAddr == "" {
			cfg.ListenAddr = ":8080"
		}
		if cfg.DBPath == "" {
			cfg.DBPath = "veyra.db"
		}
		if cfg.NodeID == "" {
			cfg.NodeID = "node-1"
		}
	}
	if raw := strings.TrimSpace(os.Getenv("VEYRA_SYNC_INTERVAL")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("VEYRA_SYNC_INTERVAL 必须为正数时长（如 10s），当前 %q", raw)
		}
		cfg.SyncInterval = d
	}
	if raw := strings.TrimSpace(os.Getenv("VEYRA_CB_THRESHOLD")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			return Config{}, fmt.Errorf("VEYRA_CB_THRESHOLD 必须为 >= 0 的整数，当前 %q", raw)
		}
		cfg.CBThreshold = n
	}
	if raw := strings.TrimSpace(os.Getenv("VEYRA_CB_COOLDOWN")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return Config{}, fmt.Errorf("VEYRA_CB_COOLDOWN 必须为正数时长（如 30s），当前 %q", raw)
		}
		cfg.CBCooldown = d
	}
	if raw := strings.TrimSpace(os.Getenv("VEYRA_RETRY_MAX")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 || n > 3 {
			return Config{}, fmt.Errorf("VEYRA_RETRY_MAX 只允许 0-3，当前 %q", raw)
		}
		cfg.RetryMax = n
	}
	if cfg.Env != "dev" && cfg.Env != "prod" {
		return Config{}, fmt.Errorf("VEYRA_ENV 只接受 dev|prod，当前 %q", cfg.Env)
	}
	switch cfg.Role {
	case RoleStandalone, RoleHub, RoleWorker, RolePrimary, RoleEgress:
	default:
		return Config{}, fmt.Errorf("VEYRA_ROLE 只接受 standalone|hub|worker|primary|egress，当前 %q", cfg.Role)
	}
	if cfg.Role == RoleWorker {
		if cfg.NodeID == "" || cfg.HubURL == "" || cfg.NodeToken == "" {
			return Config{}, fmt.Errorf("VEYRA_ROLE=worker 需要配置 VEYRA_NODE_ID、VEYRA_HUB_URL 与 VEYRA_NODE_TOKEN")
		}
		if cfg.AdminListenAddr != "" || cfg.AdminToken != "" {
			return Config{}, fmt.Errorf("VEYRA_ROLE=worker 副机不托管管理控制台，无需 VEYRA_ADMIN_LISTEN / VEYRA_ADMIN_TOKEN")
		}
		if cfg.ListenAddr != "" && cfg.ListenAddr == cfg.InternalListenAddr {
			return Config{}, fmt.Errorf("VEYRA_LISTEN 与 VEYRA_INTERNAL_LISTEN 不能相同（%s）", cfg.ListenAddr)
		}
	} else {
		if cfg.DBPath == "" {
			return Config{}, fmt.Errorf("VEYRA_DB 不能为空")
		}
	}
	// primary 必须知道往哪转：缺 egress 配置的 primary 会在运行期把
	// overseas 请求 502 掉，启动期就拒绝。
	if cfg.Role == RolePrimary && (cfg.EgressURL == "" || cfg.EgressKey == "") {
		return Config{}, fmt.Errorf("VEYRA_ROLE=primary 需要 VEYRA_EGRESS_URL 与 VEYRA_EGRESS_KEY")
	}
	// 非 primary 配了 egress 参数：大概率是复制粘贴出错，显式忽略会掩盖它。
	if cfg.Role != RolePrimary && (cfg.EgressURL != "" || cfg.EgressKey != "") {
		return Config{}, fmt.Errorf("VEYRA_EGRESS_URL/VEYRA_EGRESS_KEY 只在 VEYRA_ROLE=primary 时有效")
	}
	if cfg.AdminListenAddr != "" {
		if cfg.AdminToken == "" {
			return Config{}, fmt.Errorf("VEYRA_ADMIN_LISTEN 需要配合 VEYRA_ADMIN_TOKEN 使用")
		}
		if cfg.AdminListenAddr == cfg.ListenAddr {
			return Config{}, fmt.Errorf("VEYRA_ADMIN_LISTEN 不能与 VEYRA_LISTEN 相同（%s）", cfg.ListenAddr)
		}
	}
	return cfg, nil
}

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}
