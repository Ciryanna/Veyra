package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrVKeyNotFound = errors.New("虚拟 key 不存在或已禁用")

// VKey 是发给应用的访问凭证。明文 key 只在创建时返回一次，
// 库里只存 SHA-256 哈希与显示用前缀。
// BudgetNano/RPMLimit 为 0 表示不限制；可归属到某个 Team 共享团队总预算。
type VKey struct {
	ID                int64
	AppName           string   // 规范唯一标识：有团队时为 "<team>/<label>"，无团队时为原名
	TeamID            int64    // 0 = 未分组
	TeamName          string   // "" = 未分组
	TeamBudgetNano    int64    // 所属团队共享预算上限（nanoUSD）；0 = 不限
	TeamBudgetPeriod  string   // 所属团队预算周期
	TeamAllowedModels []string // 所属团队允许访问的路由/模型规则；空 = 不限
	Label             string   // 团队内短名（如 prod / test）；未分组时等于 AppName
	Purpose           string   // 细分用途标签（如 生产 / 测试 / 开发）
	KeyHash           string
	KeyPrefix         string
	Enabled           bool
	BudgetNano        int64  // 单 Key 周期预算上限（nanoUSD，1e-9 USD）；0 = 不限
	BudgetPeriod      string // "total" | "daily" | "monthly"
	RPMLimit          int    // 每分钟最大请求数；0 = 不限
	CreatedAt         int64
	LastUsedAt        int64 // 0 = 从未使用
}

// CreateVKeyInput 是签发虚拟 Key 的完整参数，支持指定团队归属、用途标签与限额。
type CreateVKeyInput struct {
	TeamName     string // 可空 = 未分组
	Label        string // 必填：团队内名（如 prod/test）或未分组应用名
	Purpose      string // 可选用途标签（如 生产/测试/开发）
	BudgetNano   int64
	BudgetPeriod string
	RPMLimit     int
}

// USDToNano 把美元金额换算为 nanoUSD（1e-9 USD）。负数与 NaN 截断为 0。
func USDToNano(usd float64) int64 {
	if usd <= 0 || usd != usd {
		return 0
	}
	return int64(usd*1e9 + 0.5)
}

// NormalizeBudgetPeriod 校验并归一化预算周期，空值默认 monthly。
func NormalizeBudgetPeriod(period string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(period))
	if p == "" {
		return "monthly", nil
	}
	switch p {
	case "total", "daily", "monthly":
		return p, nil
	default:
		return "", fmt.Errorf("budget_period 只接受 total|daily|monthly，当前 %q", period)
	}
}

// BudgetPeriodStart 计算给定周期在 now 所在窗口的起始 Unix 毫秒（UTC）。
func BudgetPeriodStart(period string, now time.Time) int64 {
	u := now.UTC()
	switch period {
	case "total":
		return 0
	case "daily":
		return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).UnixMilli()
	default: // monthly
		return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	}
}

// GenerateVKey 生成 192 bit 随机 key，格式 vk-<48 hex>。
// 熵足够大，哈希无需带密钥（对比 ciryanna-account 的 6 位验证码必须 HMAC）。
func GenerateVKey() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("生成随机数: %w", err)
	}
	return "vk-" + hex.EncodeToString(b), nil
}

func HashVKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// CreateVKey 为应用签发新 key（未分组快捷入口，保持向后兼容）。
// 同名应用重复签发会直接替换旧 key（旧 key 立即失效），并保留已配置的预算与限流策略。
func (s *Store) CreateVKey(ctx context.Context, appName string) (plaintext string, v VKey, err error) {
	return s.CreateVKeyWithOptions(ctx, CreateVKeyInput{Label: appName})
}

// CreateVKeyWithOptions 支持在指定团队下签发带用途标签与限额的虚拟 Key。
// 不同团队允许同名 label（如各自有 prod/test），规范 app_name 为 "<team>/<label>"。
func (s *Store) CreateVKeyWithOptions(ctx context.Context, in CreateVKeyInput) (plaintext string, v VKey, err error) {
	label := strings.TrimSpace(in.Label)
	teamName := strings.TrimSpace(in.TeamName)
	purpose := strings.TrimSpace(in.Purpose)
	if label == "" {
		return "", VKey{}, fmt.Errorf("应用/Key 名称不能为空")
	}
	if in.BudgetNano < 0 {
		return "", VKey{}, fmt.Errorf("预算上限不能为负数")
	}
	if in.RPMLimit < 0 {
		return "", VKey{}, fmt.Errorf("RPM 限流不能为负数")
	}
	period, err := NormalizeBudgetPeriod(in.BudgetPeriod)
	if err != nil {
		return "", VKey{}, err
	}

	var team Team
	var teamIDArg any
	appName := label
	storedLabel := ""
	if teamName != "" {
		team, err = s.GetTeamByName(ctx, teamName)
		if err != nil {
			return "", VKey{}, err
		}
		// 若调用方已带上 "team/" 前缀，剥掉避免拼成 "team/team/label"。
		if strings.HasPrefix(label, team.Name+"/") {
			label = strings.TrimSpace(strings.TrimPrefix(label, team.Name+"/"))
		}
		if label == "" {
			return "", VKey{}, fmt.Errorf("团队内 Key 名称不能为空")
		}
		teamIDArg = team.ID
		storedLabel = label
		appName = team.Name + "/" + label
	}

	plaintext, err = GenerateVKey()
	if err != nil {
		return "", VKey{}, err
	}
	now := time.Now().UnixMilli()
	v = VKey{
		AppName:          appName,
		TeamID:           team.ID,
		TeamName:         team.Name,
		TeamBudgetNano:   team.BudgetNano,
		TeamBudgetPeriod: team.BudgetPeriod,
		Label:            label,
		Purpose:          purpose,
		KeyHash:          HashVKey(plaintext),
		KeyPrefix:        plaintext[:12],
		Enabled:          true,
		BudgetPeriod:     "monthly",
		CreatedAt:        now,
	}
	err = s.q.QueryRowContext(ctx, `
		INSERT INTO vkeys (app_name, team_id, label, purpose, key_hash, key_prefix, enabled, created_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?)
		ON CONFLICT(app_name) DO UPDATE SET
			team_id = COALESCE(excluded.team_id, vkeys.team_id),
			label = CASE WHEN excluded.label <> '' THEN excluded.label ELSE vkeys.label END,
			purpose = CASE WHEN excluded.purpose <> '' THEN excluded.purpose ELSE vkeys.purpose END,
			key_hash = excluded.key_hash,
			key_prefix = excluded.key_prefix,
			enabled = 1,
			created_at = excluded.created_at,
			last_used_at = NULL
		RETURNING id, budget_nano, budget_period, rpm_limit, purpose`,
		appName, teamIDArg, storedLabel, purpose, v.KeyHash, v.KeyPrefix, now,
	).Scan(&v.ID, &v.BudgetNano, &v.BudgetPeriod, &v.RPMLimit, &v.Purpose)
	if err != nil {
		return "", VKey{}, fmt.Errorf("签发 vkey %s: %w", appName, err)
	}
	if in.BudgetNano > 0 || in.RPMLimit > 0 || strings.TrimSpace(in.BudgetPeriod) != "" {
		if err := s.UpdateVKeyLimits(ctx, appName, in.BudgetNano, period, in.RPMLimit); err != nil {
			return "", VKey{}, err
		}
		v.BudgetNano, v.BudgetPeriod, v.RPMLimit = in.BudgetNano, period, in.RPMLimit
	}
	return plaintext, v, nil
}

// UpdateVKeyMeta 调整已有虚拟 Key 的团队归属（teamName="" 表示移至未分组）、团队内名称与用途标签。
func (s *Store) UpdateVKeyMeta(ctx context.Context, appName, teamName, label, purpose string) (VKey, error) {
	appName = strings.TrimSpace(appName)
	teamName = strings.TrimSpace(teamName)
	label = strings.TrimSpace(label)
	purpose = strings.TrimSpace(purpose)
	if appName == "" {
		return VKey{}, fmt.Errorf("应用/Key 名不能为空")
	}

	var updated VKey
	err := s.WithinTx(ctx, func(tx *Store) error {
		var id int64
		var curLabel string
		err := tx.q.QueryRowContext(ctx,
			`SELECT id, label FROM vkeys WHERE app_name = ?`, appName,
		).Scan(&id, &curLabel)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVKeyNotFound
		}
		if err != nil {
			return fmt.Errorf("查 vkey %s: %w", appName, err)
		}

		var teamIDArg any
		var newAppName, storedLabel string
		if teamName != "" {
			team, terr := tx.GetTeamByName(ctx, teamName)
			if terr != nil {
				return terr
			}
			lbl := label
			if lbl == "" {
				lbl = curLabel
			}
			if lbl == "" {
				if _, after, ok := strings.Cut(appName, "/"); ok && after != "" {
					lbl = after
				} else {
					lbl = appName
				}
			}
			lbl = strings.TrimSpace(strings.TrimPrefix(lbl, team.Name+"/"))
			if lbl == "" {
				return fmt.Errorf("团队内 Key 名称不能为空")
			}
			teamIDArg = team.ID
			storedLabel = lbl
			newAppName = team.Name + "/" + lbl
		} else {
			if label != "" {
				newAppName = label
			} else {
				newAppName = appName
			}
			storedLabel = ""
		}

		if _, err := tx.q.ExecContext(ctx, `
			UPDATE vkeys SET app_name = ?, team_id = ?, label = ?, purpose = ?
			WHERE id = ?`,
			newAppName, teamIDArg, storedLabel, purpose, id,
		); err != nil {
			return fmt.Errorf("更新 vkey %s 归属与用途: %w", appName, err)
		}

		rows, err := tx.ListVKeysByTeam(ctx, "")
		if err != nil {
			return err
		}
		for _, v := range rows {
			if v.ID == id {
				updated = v
				return nil
			}
		}
		return ErrVKeyNotFound
	})
	return updated, err
}

// UpdateVKeyLimits 更新指定应用的预算上限、预算周期与 RPM 限流（0 表示不限）。
func (s *Store) UpdateVKeyLimits(ctx context.Context, appName string, budgetNano int64, budgetPeriod string, rpmLimit int) error {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return fmt.Errorf("应用名不能为空")
	}
	if budgetNano < 0 {
		return fmt.Errorf("预算上限不能为负数")
	}
	if rpmLimit < 0 {
		return fmt.Errorf("RPM 限流不能为负数")
	}
	period, err := NormalizeBudgetPeriod(budgetPeriod)
	if err != nil {
		return err
	}
	res, err := s.q.ExecContext(ctx, `
		UPDATE vkeys SET budget_nano = ?, budget_period = ?, rpm_limit = ?
		WHERE app_name = ?`,
		budgetNano, period, rpmLimit, appName)
	if err != nil {
		return fmt.Errorf("更新 vkey %s 限额: %w", appName, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrVKeyNotFound
	}
	return nil
}

// AllowsTarget 判断当前虚拟 Key 所属团队是否被允许访问给定目标：
// requestedModel 可以是路由名（如 "free"、"cn-deepseek"）或 "provider/model"；
// 若已解析出直连 providerName + modelName，同时支持匹配 "provider/*" 通配。
// 团队未配置白名单（空列表）或无团队归属时默认全部放行。
func (v VKey) AllowsTarget(requestedModel, providerName, modelName string) bool {
	if len(v.TeamAllowedModels) == 0 {
		return true
	}
	req := strings.TrimSpace(requestedModel)
	full := ""
	if providerName != "" && modelName != "" {
		full = providerName + "/" + modelName
	}
	for _, rule := range v.TeamAllowedModels {
		if rule == "*" {
			return true
		}
		if req != "" && rule == req {
			return true
		}
		if full != "" && rule == full {
			return true
		}
		if providerName != "" && rule == providerName+"/*" {
			return true
		}
	}
	return false
}

// FindVKeyByHash 是认证热路径。不存在与禁用同错，避免泄露应用清单。
// 一并带出所属团队及团队共享预算/允许模型范围，供治理中间件零额外查询做判定。
func (s *Store) FindVKeyByHash(ctx context.Context, keyHash string) (VKey, error) {
	var v VKey
	var allowedRaw string
	err := s.q.QueryRowContext(ctx, `
		SELECT v.id, v.app_name,
			COALESCE(v.team_id, 0), COALESCE(t.name, ''),
			COALESCE(t.budget_nano, 0), COALESCE(t.budget_period, 'monthly'),
			COALESCE(t.allowed_models, ''),
			v.label, v.purpose,
			v.key_hash, v.key_prefix, v.enabled,
			v.budget_nano, v.budget_period, v.rpm_limit, v.created_at, COALESCE(v.last_used_at, 0)
		FROM vkeys v
		LEFT JOIN teams t ON t.id = v.team_id
		WHERE v.key_hash = ? AND v.enabled = 1`, keyHash,
	).Scan(&v.ID, &v.AppName,
		&v.TeamID, &v.TeamName, &v.TeamBudgetNano, &v.TeamBudgetPeriod,
		&allowedRaw,
		&v.Label, &v.Purpose,
		&v.KeyHash, &v.KeyPrefix, &v.Enabled,
		&v.BudgetNano, &v.BudgetPeriod, &v.RPMLimit, &v.CreatedAt, &v.LastUsedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return VKey{}, ErrVKeyNotFound
	}
	if err != nil {
		return VKey{}, fmt.Errorf("查 vkey: %w", err)
	}
	v.TeamAllowedModels = parseAllowedModels(allowedRaw)
	if v.Label == "" {
		v.Label = v.AppName
	}
	return v, nil
}

// TouchLastUsed 记录最后使用时间。失败只打日志不阻断请求——
// 认证已经通过，统计字段缺失不该影响转发。
func (s *Store) TouchLastUsed(ctx context.Context, id int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE vkeys SET last_used_at = ? WHERE id = ?`,
		time.Now().UnixMilli(), id)
	return err
}

// ListVKeys 含 disabled，供 CLI/UI。永不返回明文（本来就没了）。
func (s *Store) ListVKeys(ctx context.Context) ([]VKey, error) {
	return s.ListVKeysByTeam(ctx, "")
}

// ListVKeysByTeam 按团队筛选虚拟 Key：空字符串返回全部，UngroupedTeamFilter 返回未分组。
func (s *Store) ListVKeysByTeam(ctx context.Context, teamFilter string) ([]VKey, error) {
	where, args := "", []any{}
	switch strings.TrimSpace(teamFilter) {
	case "":
	case UngroupedTeamFilter:
		where = " WHERE v.team_id IS NULL"
	default:
		where = " WHERE t.name = ?"
		args = append(args, strings.TrimSpace(teamFilter))
	}
	rows, err := s.q.QueryContext(ctx, `
		SELECT v.id, v.app_name,
			COALESCE(v.team_id, 0), COALESCE(t.name, ''),
			COALESCE(t.budget_nano, 0), COALESCE(t.budget_period, 'monthly'),
			v.label, v.purpose,
			v.key_hash, v.key_prefix, v.enabled,
			v.budget_nano, v.budget_period, v.rpm_limit, v.created_at, COALESCE(v.last_used_at, 0)
		FROM vkeys v
		LEFT JOIN teams t ON t.id = v.team_id`+where+`
		ORDER BY COALESCE(t.name, 'zzzz'), v.app_name`, args...)
	if err != nil {
		return nil, fmt.Errorf("列 vkeys: %w", err)
	}
	defer rows.Close()
	var out []VKey
	for rows.Next() {
		var v VKey
		if err := rows.Scan(&v.ID, &v.AppName,
			&v.TeamID, &v.TeamName, &v.TeamBudgetNano, &v.TeamBudgetPeriod,
			&v.Label, &v.Purpose,
			&v.KeyHash, &v.KeyPrefix, &v.Enabled,
			&v.BudgetNano, &v.BudgetPeriod, &v.RPMLimit, &v.CreatedAt, &v.LastUsedAt); err != nil {
			return nil, err
		}
		if v.Label == "" {
			v.Label = v.AppName
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) SetVKeyEnabled(ctx context.Context, appName string, enabled bool) error {
	res, err := s.q.ExecContext(ctx, `UPDATE vkeys SET enabled = ? WHERE app_name = ?`, enabled, appName)
	if err != nil {
		return fmt.Errorf("改 vkey %s enabled: %w", appName, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrVKeyNotFound
	}
	return nil
}

func (s *Store) DeleteVKey(ctx context.Context, appName string) error {
	res, err := s.q.ExecContext(ctx, `DELETE FROM vkeys WHERE app_name = ?`, appName)
	if err != nil {
		return fmt.Errorf("删 vkey %s: %w", appName, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrVKeyNotFound
	}
	return nil
}
