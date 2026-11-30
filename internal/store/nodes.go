package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const HubNodeID = "node-1"

var (
	ErrNodeNotFound     = errors.New("节点不存在")
	ErrNodeHasProviders = errors.New("该节点上仍挂载有 Provider，请先将其迁移到其他节点或删除后再删除节点")
	ErrHubImmutable     = errors.New("主机节点（node-1）不可删除或停用")
)

var nodeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// ClusterNode 表示集群中的一个计算/出站节点（一号机主机或任意扩展副机）。
type ClusterNode struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	IsHub          bool   `json:"is_hub"`
	InternalURL    string `json:"internal_url"`    // Tailscale 内网基址，如 http://100.64.0.2:9090
	PublicURL      string `json:"public_url"`      // 对外业务接入基址备注（可选）
	IngressEnabled bool   `json:"ingress_enabled"` // 是否开放对外 /v1/* / /v1beta/* 业务接入
	Enabled        bool   `json:"enabled"`
	TokenHash      string `json:"-"`
	Status         string `json:"status"` // "hub" | "online" | "offline"
	LastRTTMs      int64  `json:"last_rtt_ms"`
	LastSeenAt     int64  `json:"last_seen_at"`
	Version        string `json:"version"`
	ProviderCount  int64  `json:"provider_count"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
}

// CreateNodeInput 创建副机节点的输入参数。
type CreateNodeInput struct {
	ID             string
	Name           string
	Description    string
	InternalURL    string
	PublicURL      string
	IngressEnabled bool
}

// ClusterSnapshot 是主机定期同步给副机内存只读快照（副机无 SQLite，全程内存运行）。
type ClusterSnapshot struct {
	GeneratedAt          int64                       `json:"generated_at"`
	RelaySecret          string                      `json:"relay_secret"`
	SelfNode             ClusterNode                 `json:"self_node"`
	Nodes                []ClusterNode               `json:"nodes"`
	VKeys                []VKey                      `json:"vkeys"`
	VKeySpent            map[int64]VKeyBudgets       `json:"vkey_spent"`
	TeamSpent            map[int64]VKeyBudgets       `json:"team_spent"`
	Providers            []Provider                  `json:"providers"`
	Models               []Model                     `json:"models"`
	CatalogModels        []CatalogModel              `json:"catalog_models"`
	Routes               []Route                     `json:"routes"`
	RouteCandidates      map[int64][]ResolvedCandidate `json:"route_candidates"`
	EnabledDimensionKeys map[string]bool             `json:"enabled_dimension_keys"`
}

// GenerateNodeToken 生成 192 bit 随机节点接入令牌，格式 vn-<48 hex>。
func GenerateNodeToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成节点令牌失败: %w", err)
	}
	return "vn-" + hex.EncodeToString(b), nil
}

// HashNodeToken 对节点接入令牌做 SHA-256 摘要（复用于内存鉴权与数据库存储）。
func HashNodeToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func validateNodeID(id string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(id))
	if !nodeIDPattern.MatchString(clean) {
		return "", fmt.Errorf("节点 ID 需由小写字母、数字和短横线组成（1-32 位，如 node-2、jp-edge）")
	}
	return clean, nil
}

func normalizeNodeURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// EnsureRelaySecret 读取或初始化集群共享内网中继密钥（经 VEYRA_CRYPTO_KEY AES-GCM 静态加密存储）。
func (s *Store) EnsureRelaySecret(ctx context.Context) (string, error) {
	var stored string
	err := s.q.QueryRowContext(ctx, `SELECT value FROM cluster_meta WHERE key = 'relay_secret'`).Scan(&stored)
	if err == nil && strings.TrimSpace(stored) != "" {
		return s.decryptSecret(stored)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("读取 relay_secret: %w", err)
	}
	return s.RotateRelaySecret(ctx)
}

// RotateRelaySecret 轮换集群共享内网中继密钥（停用或删除副机时调用，阻断旧节点中继权限）。
func (s *Store) RotateRelaySecret(ctx context.Context) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成 relay_secret: %w", err)
	}
	plain := "vr-" + hex.EncodeToString(b)
	enc, err := s.encryptSecret(plain)
	if err != nil {
		return "", fmt.Errorf("加密 relay_secret: %w", err)
	}
	now := time.Now().UnixMilli()
	if _, err := s.q.ExecContext(ctx, `
		INSERT INTO cluster_meta (key, value, updated_at) VALUES ('relay_secret', ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		enc, now); err != nil {
		return "", fmt.Errorf("写入 relay_secret: %w", err)
	}
	return plain, nil
}

// CreateWorkerNode 新增副机节点，返回一次性明文令牌 vn-... 与节点详情。
func (s *Store) CreateWorkerNode(ctx context.Context, in CreateNodeInput) (string, ClusterNode, error) {
	id, err := validateNodeID(in.ID)
	if err != nil {
		return "", ClusterNode{}, err
	}
	if id == HubNodeID {
		return "", ClusterNode{}, fmt.Errorf("node-1 为保留主机 ID，请使用 node-2 等名称")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = id
	}
	rawTok, err := GenerateNodeToken()
	if err != nil {
		return "", ClusterNode{}, err
	}
	if _, err := s.EnsureRelaySecret(ctx); err != nil {
		return "", ClusterNode{}, err
	}
	now := time.Now().UnixMilli()
	node := ClusterNode{
		ID:             id,
		Name:           name,
		Description:    strings.TrimSpace(in.Description),
		IsHub:          false,
		InternalURL:    normalizeNodeURL(in.InternalURL),
		PublicURL:      normalizeNodeURL(in.PublicURL),
		IngressEnabled: in.IngressEnabled,
		Enabled:        true,
		TokenHash:      HashNodeToken(rawTok),
		Status:         "offline",
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	_, err = s.q.ExecContext(ctx, `
		INSERT INTO nodes (
			id, name, description, is_hub, internal_url, public_url,
			ingress_enabled, enabled, token_hash, status,
			last_rtt_ms, last_seen_at, version, created_at, updated_at
		) VALUES (?, ?, ?, 0, ?, ?, ?, 1, ?, 'offline', 0, 0, '', ?, ?)`,
		node.ID, node.Name, node.Description, node.InternalURL, node.PublicURL,
		boolInt(node.IngressEnabled), node.TokenHash, now, now,
	)
	if err != nil {
		return "", ClusterNode{}, fmt.Errorf("创建副机节点 %s: %w", node.ID, err)
	}
	return rawTok, node, nil
}

// UpdateNode 更新节点元数据、Tailscale 内网地址、对外接入开关及启停状态。
func (s *Store) UpdateNode(ctx context.Context, n ClusterNode) (ClusterNode, error) {
	id, err := validateNodeID(n.ID)
	if err != nil {
		return ClusterNode{}, err
	}
	cur, err := s.GetNode(ctx, id)
	if err != nil {
		return ClusterNode{}, err
	}
	if cur.IsHub && !n.Enabled {
		return ClusterNode{}, ErrHubImmutable
	}
	name := strings.TrimSpace(n.Name)
	if name == "" {
		name = cur.Name
	}
	now := time.Now().UnixMilli()
	status := cur.Status
	if cur.IsHub {
		status = "hub"
	} else if !n.Enabled {
		status = "offline"
	}
	_, err = s.q.ExecContext(ctx, `
		UPDATE nodes
		SET name = ?, description = ?, internal_url = ?, public_url = ?,
		    ingress_enabled = ?, enabled = ?, status = ?, updated_at = ?
		WHERE id = ?`,
		name, strings.TrimSpace(n.Description), normalizeNodeURL(n.InternalURL), normalizeNodeURL(n.PublicURL),
		boolInt(n.IngressEnabled), boolInt(n.Enabled), status, now, id,
	)
	if err != nil {
		return ClusterNode{}, fmt.Errorf("更新节点 %s: %w", id, err)
	}
	if cur.Enabled && !n.Enabled {
		if _, rerr := s.RotateRelaySecret(ctx); rerr != nil {
			return ClusterNode{}, rerr
		}
	}
	return s.GetNode(ctx, id)
}

// RotateNodeToken 轮换副机节点令牌，并同步轮换集群中继密钥（旧令牌立即失效）。
func (s *Store) RotateNodeToken(ctx context.Context, id string) (string, ClusterNode, error) {
	n, err := s.GetNode(ctx, id)
	if err != nil {
		return "", ClusterNode{}, err
	}
	if n.IsHub {
		return "", ClusterNode{}, fmt.Errorf("主机节点不使用副机令牌")
	}
	rawTok, err := GenerateNodeToken()
	if err != nil {
		return "", ClusterNode{}, err
	}
	now := time.Now().UnixMilli()
	if _, err := s.q.ExecContext(ctx, `
		UPDATE nodes SET token_hash = ?, updated_at = ? WHERE id = ?`,
		HashNodeToken(rawTok), now, n.ID); err != nil {
		return "", ClusterNode{}, fmt.Errorf("轮换节点令牌 %s: %w", n.ID, err)
	}
	if _, err := s.RotateRelaySecret(ctx); err != nil {
		return "", ClusterNode{}, err
	}
	updated, err := s.GetNode(ctx, n.ID)
	return rawTok, updated, err
}

// DeleteNode 删除指定副机节点（不可删除主机，也不允许删除仍绑定了 Provider 的节点）。
func (s *Store) DeleteNode(ctx context.Context, id string) error {
	clean := strings.ToLower(strings.TrimSpace(id))
	var deleted bool
	err := s.WithinTx(ctx, func(tx *Store) error {
		n, gerr := tx.GetNode(ctx, clean)
		if gerr != nil {
			return gerr
		}
		if n.IsHub {
			return ErrHubImmutable
		}
		var cnt int64
		if qerr := tx.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM providers WHERE node_id = ?`, n.ID).Scan(&cnt); qerr != nil {
			return fmt.Errorf("统计节点挂载上游: %w", qerr)
		}
		if cnt > 0 {
			return fmt.Errorf("%w（当前 %d 个）", ErrNodeHasProviders, cnt)
		}
		if _, derr := tx.q.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, n.ID); derr != nil {
			return fmt.Errorf("删除节点 %s: %w", n.ID, derr)
		}
		deleted = true
		return nil
	})
	if err != nil {
		return err
	}
	if deleted {
		if _, rerr := s.RotateRelaySecret(ctx); rerr != nil {
			return rerr
		}
	}
	return nil
}

func scanNode(scan func(dest ...any) error) (ClusterNode, error) {
	var n ClusterNode
	var isHub, ingress, enabled int
	err := scan(
		&n.ID, &n.Name, &n.Description, &isHub, &n.InternalURL, &n.PublicURL,
		&ingress, &enabled, &n.TokenHash, &n.Status,
		&n.LastRTTMs, &n.LastSeenAt, &n.Version, &n.ProviderCount, &n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		return ClusterNode{}, err
	}
	n.IsHub = isHub == 1
	n.IngressEnabled = ingress == 1
	n.Enabled = enabled == 1
	return n, nil
}

const nodeSelectCols = `
	SELECT n.id, n.name, n.description, n.is_hub, n.internal_url, n.public_url,
		n.ingress_enabled, n.enabled, n.token_hash, n.status,
		n.last_rtt_ms, n.last_seen_at, n.version,
		(SELECT COUNT(*) FROM providers p WHERE p.node_id = n.id) AS provider_count,
		n.created_at, n.updated_at
	FROM nodes n`

// GetNode 按 ID 查询节点详情。
func (s *Store) GetNode(ctx context.Context, id string) (ClusterNode, error) {
	n, err := scanNode(s.q.QueryRowContext(ctx, nodeSelectCols+` WHERE n.id = ?`, strings.TrimSpace(id)).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return ClusterNode{}, ErrNodeNotFound
	}
	if err != nil {
		return ClusterNode{}, fmt.Errorf("查节点 %s: %w", id, err)
	}
	return n, nil
}

// FindNodeByTokenHash 通过 vn-... 令牌哈希定位已启用的副机节点（副机同步与报账认证）。
func (s *Store) FindNodeByTokenHash(ctx context.Context, tokenHash string) (ClusterNode, error) {
	n, err := scanNode(s.q.QueryRowContext(ctx,
		nodeSelectCols+` WHERE n.token_hash = ? AND n.is_hub = 0 AND n.enabled = 1`,
		tokenHash).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return ClusterNode{}, ErrNodeNotFound
	}
	if err != nil {
		return ClusterNode{}, fmt.Errorf("校验节点令牌: %w", err)
	}
	return n, nil
}

// ListNodes 列出全部节点（主机排第一，其余按 ID 升序）。
func (s *Store) ListNodes(ctx context.Context) ([]ClusterNode, error) {
	rows, err := s.q.QueryContext(ctx, nodeSelectCols+` ORDER BY n.is_hub DESC, n.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("列 nodes: %w", err)
	}
	defer rows.Close()
	var out []ClusterNode
	for rows.Next() {
		n, err := scanNode(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// RecordNodeHeartbeat 更新副机节点心跳、状态、延迟与上报的 Tailscale 内网基址。
func (s *Store) RecordNodeHeartbeat(ctx context.Context, id, internalURL, version string, rttMs int64, online bool) error {
	now := time.Now().UnixMilli()
	status := "offline"
	if online {
		status = "online"
	}
	normURL := normalizeNodeURL(internalURL)
	if online {
		if normURL != "" {
			_, err := s.q.ExecContext(ctx, `
				UPDATE nodes
				SET status = ?, last_rtt_ms = ?, last_seen_at = ?,
				    internal_url = ?, version = CASE WHEN ? <> '' THEN ? ELSE version END,
				    updated_at = ?
				WHERE id = ? AND is_hub = 0`,
				status, rttMs, now, normURL, version, version, now, id)
			return err
		}
		_, err := s.q.ExecContext(ctx, `
			UPDATE nodes
			SET status = ?, last_rtt_ms = ?, last_seen_at = ?,
			    version = CASE WHEN ? <> '' THEN ? ELSE version END,
			    updated_at = ?
			WHERE id = ? AND is_hub = 0`,
			status, rttMs, now, version, version, now, id)
		return err
	}
	_, err := s.q.ExecContext(ctx, `
		UPDATE nodes SET status = 'offline', last_rtt_ms = ?, updated_at = ?
		WHERE id = ? AND is_hub = 0`, rttMs, now, id)
	return err
}

// SyncHubInternalURL 在主机启动时将配置好的 VEYRA_INTERNAL_URL 同步写回 node-1。
func (s *Store) SyncHubInternalURL(ctx context.Context, internalURL string) error {
	u := normalizeNodeURL(internalURL)
	if u == "" {
		return nil
	}
	_, err := s.q.ExecContext(ctx, `
		UPDATE nodes SET internal_url = ?, updated_at = ? WHERE id = ?`,
		u, time.Now().UnixMilli(), HubNodeID)
	return err
}

// BuildClusterSnapshot 打包全量只读内存快照供副机本地无库鉴权、限额、白名单与 Mesh 出站使用。
// 注意兼容 SQLite MaxOpenConns=1：每个查询完全结束后再发下一个查询。
func (s *Store) BuildClusterSnapshot(ctx context.Context, targetNodeID string) (ClusterSnapshot, error) {
	now := time.Now()
	relaySecret, err := s.EnsureRelaySecret(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	selfNode, err := s.GetNode(ctx, targetNodeID)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	nodes, err := s.ListNodes(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	vkeys, err := s.ListVKeys(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	vkeySpent, err := s.allVKeySpentSince(ctx, now)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	teams, err := s.ListTeams(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	teamSpent := make(map[int64]VKeyBudgets, len(teams))
	for _, t := range teams {
		teamSpent[t.ID] = t.Spent
	}
	// 将团队 allowed_models 与 4D budgets 补齐到每个 vkey，确保副机本地逻辑与 FindVKeyByHash 100% 一致。
	teamByID := make(map[int64]Team, len(teams))
	for _, t := range teams {
		teamByID[t.ID] = t
	}
	for i := range vkeys {
		if t, ok := teamByID[vkeys[i].TeamID]; ok {
			vkeys[i].TeamBudgets = t.Budgets
			vkeys[i].TeamAllowedModels = t.AllowedModels
		}
	}

	allProviders, err := s.ListProviders(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	enabledProviders := make([]Provider, 0, len(allProviders))
	for _, p := range allProviders {
		if p.Enabled {
			enabledProviders = append(enabledProviders, p)
		}
	}
	allModels, err := s.ListModels(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	enabledModels := make([]Model, 0, len(allModels))
	for _, m := range allModels {
		if m.Enabled {
			enabledModels = append(enabledModels, m)
		}
	}
	routes, err := s.ListEnabledRoutes(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	routeCands := make(map[int64][]ResolvedCandidate, len(routes))
	for _, rt := range routes {
		cands, cerr := s.ResolveRouteCandidates(ctx, rt.ID)
		if cerr != nil {
			return ClusterSnapshot{}, cerr
		}
		routeCands[rt.ID] = cands
	}
	dimKeys, err := s.ListEnabledDimensionKeys(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}
	if dimKeys == nil {
		dimKeys = map[string]bool{}
	}
	catalogModels, err := s.ListCatalogModels(ctx)
	if err != nil {
		return ClusterSnapshot{}, err
	}

	return ClusterSnapshot{
		GeneratedAt:          now.UnixMilli(),
		RelaySecret:          relaySecret,
		SelfNode:             selfNode,
		Nodes:                nodes,
		VKeys:                vkeys,
		VKeySpent:            vkeySpent,
		TeamSpent:            teamSpent,
		Providers:            enabledProviders,
		Models:               enabledModels,
		CatalogModels:        catalogModels,
		Routes:               routes,
		RouteCandidates:      routeCands,
		EnabledDimensionKeys: dimKeys,
	}, nil
}

func (s *Store) allVKeySpentSince(ctx context.Context, now time.Time) (map[int64]VKeyBudgets, error) {
	dayStart := BudgetPeriodStart("daily", now)
	weekStart := BudgetPeriodStart("weekly", now)
	monthStart := BudgetPeriodStart("monthly", now)
	rows, err := s.q.QueryContext(ctx, `
		SELECT vkey_id,
			COALESCE(SUM(CASE WHEN created_at >= ? THEN cost_nano ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created_at >= ? THEN cost_nano ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created_at >= ? THEN cost_nano ELSE 0 END), 0),
			COALESCE(SUM(cost_nano), 0)
		FROM usage_events
		WHERE vkey_id IS NOT NULL
		GROUP BY vkey_id`,
		dayStart, weekStart, monthStart)
	if err != nil {
		return nil, fmt.Errorf("聚合各 Key 四维已用成本: %w", err)
	}
	defer rows.Close()
	out := make(map[int64]VKeyBudgets)
	for rows.Next() {
		var id int64
		var b VKeyBudgets
		if err := rows.Scan(&id, &b.DailyNano, &b.WeeklyNano, &b.MonthlyNano, &b.TotalNano); err != nil {
			return nil, err
		}
		out[id] = b
	}
	return out, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
