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

var ErrVKeyNotFound = errors.New("虚拟 key 不存在")

// VKeyBudgets 是单把虚拟 Key 的四维可组合预算上限（nanoUSD，0 = 该维度不限）。
// 每日、每周、每月、累计四个维度相互独立，可以只配置任意一项，也可以全部同时启用。
type VKeyBudgets struct {
	DailyNano   int64
	WeeklyNano  int64
	MonthlyNano int64
	TotalNano   int64
}

func (b VKeyBudgets) Validate() error {
	if b.DailyNano < 0 || b.WeeklyNano < 0 || b.MonthlyNano < 0 || b.TotalNano < 0 {
		return fmt.Errorf("预算上限不能为负数")
	}
	return nil
}

// VKey 是发给应用的访问凭证。明文 key 只在创建或轮换时返回一次，
// 库里只存 SHA-256 哈希与显示用前缀。
// 所有虚拟 Key 必须归属一个 Team（不允许孤立 Key）；生命周期只允许轮换或删除。
type VKey struct {
	ID                int64
	AppName           string      // 规范唯一标识："<team>/<label>"
	TeamID            int64       // 必填：所属团队 ID
	TeamName          string      // 必填：所属团队名
	TeamBudgets       VKeyBudgets // 所属团队四维共享预算上限（每日/每周/每月/累计，nanoUSD；0 = 不限）
	TeamAllowedModels []string    // 所属团队允许访问的路由/模型规则；空 = 不限
	Label             string      // 团队内短名（如 prod / test）
	Purpose           string      // 细分用途标签（如 生产 / 测试 / 开发）
	KeyHash           string
	KeyPrefix         string
	Enabled           bool
	Budgets           VKeyBudgets // 单 Key 四维预算（每日/每周/每月/累计，0 = 不限）
	CreatedAt         int64
	LastUsedAt        int64 // 0 = 从未使用
}

// CreateVKeyInput 是签发虚拟 Key 的完整参数，必须指定所属团队与 Key 名称。
type CreateVKeyInput struct {
	TeamName string      // 必填：所属团队名
	Label    string      // 必填：团队内 Key 名（如 prod / test）
	Purpose  string      // 可选用途标签（如 生产 / 测试 / 开发）
	Budgets  VKeyBudgets // 可选：每日/每周/每月/累计四维预算（均可选填）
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
	case "total", "daily", "weekly", "monthly":
		return p, nil
	default:
		return "", fmt.Errorf("budget_period 只接受 daily|weekly|monthly|total，当前 %q", period)
	}
}

// BudgetPeriodStart 计算给定周期在 now 所在窗口的起始 Unix 毫秒（UTC）。
// weekly 按 ISO 周定义：UTC 本周一 00:00:00 起算。
func BudgetPeriodStart(period string, now time.Time) int64 {
	u := now.UTC()
	switch period {
	case "total":
		return 0
	case "daily":
		return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).UnixMilli()
	case "weekly":
		offset := (int(u.Weekday()) + 6) % 7 // Monday=0 .. Sunday=6
		mon := u.AddDate(0, 0, -offset)
		return time.Date(mon.Year(), mon.Month(), mon.Day(), 0, 0, 0, 0, time.UTC).UnixMilli()
	default: // monthly
		return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	}
}

// GenerateVKey 生成 192 bit 随机 key，格式 vk-<48 hex>。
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

// CreateVKey 在指定团队下签发虚拟 Key 的快捷入口。
func (s *Store) CreateVKey(ctx context.Context, teamName, label string) (plaintext string, v VKey, err error) {
	return s.CreateVKeyWithOptions(ctx, CreateVKeyInput{
		TeamName: teamName,
		Label:    label,
	})
}

// CreateVKeyWithOptions 在指定团队下签发虚拟 Key（必须归属已有团队，不允许孤立 Key）。
// 不同团队允许同名 label（如各自有 prod/test），规范 app_name 为 "<team>/<label>"。
func (s *Store) CreateVKeyWithOptions(ctx context.Context, in CreateVKeyInput) (plaintext string, v VKey, err error) {
	teamName := strings.TrimSpace(in.TeamName)
	label := strings.TrimSpace(in.Label)
	purpose := strings.TrimSpace(in.Purpose)
	if teamName == "" {
		return "", VKey{}, fmt.Errorf("必须指定所属团队（虚拟 Key 不能孤立存在）")
	}
	if label == "" {
		return "", VKey{}, fmt.Errorf("Key 名称不能为空")
	}
	if err := in.Budgets.Validate(); err != nil {
		return "", VKey{}, err
	}

	team, err := s.GetTeamByName(ctx, teamName)
	if err != nil {
		return "", VKey{}, err
	}
	// 若调用方已带上 "team/" 前缀，剥掉避免拼成 "team/team/label"。
	if strings.HasPrefix(label, team.Name+"/") {
		label = strings.TrimSpace(strings.TrimPrefix(label, team.Name+"/"))
	}
	if label == "" || strings.Contains(label, "/") {
		return "", VKey{}, fmt.Errorf("团队内 Key 名称不能为空且不能包含斜杠 '/'")
	}
	appName := team.Name + "/" + label

	plaintext, err = GenerateVKey()
	if err != nil {
		return "", VKey{}, err
	}
	now := time.Now().UnixMilli()
	v = VKey{
		AppName:           appName,
		TeamID:            team.ID,
		TeamName:          team.Name,
		TeamBudgets:       team.Budgets,
		TeamAllowedModels: team.AllowedModels,
		Label:             label,
		Purpose:           purpose,
		KeyHash:           HashVKey(plaintext),
		KeyPrefix:         plaintext[:12],
		Enabled:           true,
		Budgets:           in.Budgets,
		CreatedAt:         now,
	}
	err = s.q.QueryRowContext(ctx, `
		INSERT INTO vkeys (
			app_name, team_id, label, purpose, key_hash, key_prefix, enabled,
			budget_daily_nano, budget_weekly_nano, budget_monthly_nano, budget_total_nano,
			created_at
		)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?)
		ON CONFLICT(app_name) DO UPDATE SET
			team_id = excluded.team_id,
			label = excluded.label,
			purpose = CASE WHEN excluded.purpose <> '' THEN excluded.purpose ELSE vkeys.purpose END,
			key_hash = excluded.key_hash,
			key_prefix = excluded.key_prefix,
			enabled = 1,
			budget_daily_nano = excluded.budget_daily_nano,
			budget_weekly_nano = excluded.budget_weekly_nano,
			budget_monthly_nano = excluded.budget_monthly_nano,
			budget_total_nano = excluded.budget_total_nano,
			created_at = excluded.created_at,
			last_used_at = NULL
		RETURNING id, purpose,
			budget_daily_nano, budget_weekly_nano, budget_monthly_nano, budget_total_nano`,
		appName, team.ID, label, purpose, v.KeyHash, v.KeyPrefix,
		in.Budgets.DailyNano, in.Budgets.WeeklyNano, in.Budgets.MonthlyNano, in.Budgets.TotalNano,
		now,
	).Scan(&v.ID, &v.Purpose,
		&v.Budgets.DailyNano, &v.Budgets.WeeklyNano, &v.Budgets.MonthlyNano, &v.Budgets.TotalNano)
	if err != nil {
		return "", VKey{}, fmt.Errorf("签发 vkey %s: %w", appName, err)
	}
	return plaintext, v, nil
}

// RotateVKey 原地轮换虚拟 Key：立即吊销旧密钥并生成新明文凭证，
// 保留原记录 ID、所属团队、用途标签、四维预算配置及历史用量记账关联。
func (s *Store) RotateVKey(ctx context.Context, appName string) (plaintext string, v VKey, err error) {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return "", VKey{}, fmt.Errorf("应用/Key 名不能为空")
	}
	plaintext, err = GenerateVKey()
	if err != nil {
		return "", VKey{}, err
	}
	now := time.Now().UnixMilli()
	newHash := HashVKey(plaintext)
	newPrefix := plaintext[:12]

	err = s.WithinTx(ctx, func(tx *Store) error {
		res, eerr := tx.q.ExecContext(ctx, `
			UPDATE vkeys
			SET key_hash = ?, key_prefix = ?, enabled = 1, created_at = ?, last_used_at = NULL
			WHERE app_name = ?`,
			newHash, newPrefix, now, appName,
		)
		if eerr != nil {
			return fmt.Errorf("轮换 vkey %s: %w", appName, eerr)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrVKeyNotFound
		}
		found, ferr := tx.FindVKeyByHash(ctx, newHash)
		if ferr != nil {
			return ferr
		}
		v = found
		return nil
	})
	if err != nil {
		return "", VKey{}, err
	}
	return plaintext, v, nil
}

// UpdateVKeyMeta 调整已有虚拟 Key 的团队归属（必须指定已有团队）、团队内名称与用途标签。
func (s *Store) UpdateVKeyMeta(ctx context.Context, appName, teamName, label, purpose string) (VKey, error) {
	appName = strings.TrimSpace(appName)
	teamName = strings.TrimSpace(teamName)
	label = strings.TrimSpace(label)
	purpose = strings.TrimSpace(purpose)
	if appName == "" {
		return VKey{}, fmt.Errorf("应用/Key 名不能为空")
	}
	if teamName == "" {
		return VKey{}, fmt.Errorf("必须指定所属团队，虚拟 Key 不能移至未分组")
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
		if lbl == "" || strings.Contains(lbl, "/") {
			return fmt.Errorf("团队内 Key 名称不能为空且不能包含斜杠 '/'")
		}
		newAppName := team.Name + "/" + lbl

		if _, err := tx.q.ExecContext(ctx, `
			UPDATE vkeys SET app_name = ?, team_id = ?, label = ?, purpose = ?
			WHERE id = ?`,
			newAppName, team.ID, lbl, purpose, id,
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

// UpdateVKeyBudgets 更新指定 Key 的四维预算上限（每日/每周/每月/累计，0 表示该维度不限）。
func (s *Store) UpdateVKeyBudgets(ctx context.Context, appName string, b VKeyBudgets) error {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return fmt.Errorf("应用/Key 名不能为空")
	}
	if err := b.Validate(); err != nil {
		return err
	}
	res, err := s.q.ExecContext(ctx, `
		UPDATE vkeys
		SET budget_daily_nano = ?, budget_weekly_nano = ?, budget_monthly_nano = ?, budget_total_nano = ?
		WHERE app_name = ?`,
		b.DailyNano, b.WeeklyNano, b.MonthlyNano, b.TotalNano, appName)
	if err != nil {
		return fmt.Errorf("更新 vkey %s 预算: %w", appName, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrVKeyNotFound
	}
	return nil
}

// AllowsTarget 判断当前虚拟 Key 所属团队是否被允许访问给定目标：
// requestedModel 可以是路由名（如 "free"、"cn-deepseek"）或 "provider/model"；
// 若已解析出直连 providerName + modelName，同时支持匹配 "provider/*" 通配。
// 团队未配置白名单（空列表）时默认全部放行。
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

// FindVKeyByHash 是认证热路径。
// 一并带出所属团队及团队共享预算/允许模型范围，供治理中间件零额外查询做判定。
func (s *Store) FindVKeyByHash(ctx context.Context, keyHash string) (VKey, error) {
	var v VKey
	var allowedRaw string
	err := s.q.QueryRowContext(ctx, `
		SELECT v.id, v.app_name,
			COALESCE(v.team_id, 0), COALESCE(t.name, ''),
			COALESCE(t.budget_daily_nano, 0), COALESCE(t.budget_weekly_nano, 0),
			COALESCE(t.budget_monthly_nano, 0), COALESCE(t.budget_total_nano, 0),
			COALESCE(t.allowed_models, ''),
			v.label, v.purpose,
			v.key_hash, v.key_prefix, v.enabled,
			v.budget_daily_nano, v.budget_weekly_nano, v.budget_monthly_nano, v.budget_total_nano,
			v.created_at, COALESCE(v.last_used_at, 0)
		FROM vkeys v
		LEFT JOIN teams t ON t.id = v.team_id
		WHERE v.key_hash = ? AND v.enabled = 1`, keyHash,
	).Scan(&v.ID, &v.AppName,
		&v.TeamID, &v.TeamName,
		&v.TeamBudgets.DailyNano, &v.TeamBudgets.WeeklyNano,
		&v.TeamBudgets.MonthlyNano, &v.TeamBudgets.TotalNano,
		&allowedRaw,
		&v.Label, &v.Purpose,
		&v.KeyHash, &v.KeyPrefix, &v.Enabled,
		&v.Budgets.DailyNano, &v.Budgets.WeeklyNano, &v.Budgets.MonthlyNano, &v.Budgets.TotalNano,
		&v.CreatedAt, &v.LastUsedAt)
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

// TouchLastUsed 记录最后使用时间。失败只打日志不阻断请求。
func (s *Store) TouchLastUsed(ctx context.Context, id int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE vkeys SET last_used_at = ? WHERE id = ?`,
		time.Now().UnixMilli(), id)
	return err
}

// ListVKeys 列出全部虚拟 Key（供 CLI/UI），永不返回明文。
func (s *Store) ListVKeys(ctx context.Context) ([]VKey, error) {
	return s.ListVKeysByTeam(ctx, "")
}

// ListVKeysByTeam 按团队筛选虚拟 Key：空字符串返回全部。
func (s *Store) ListVKeysByTeam(ctx context.Context, teamFilter string) ([]VKey, error) {
	where, args := "", []any{}
	if tf := strings.TrimSpace(teamFilter); tf != "" {
		where = " WHERE t.name = ?"
		args = append(args, tf)
	}
	rows, err := s.q.QueryContext(ctx, `
		SELECT v.id, v.app_name,
			COALESCE(v.team_id, 0), COALESCE(t.name, ''),
			COALESCE(t.budget_daily_nano, 0), COALESCE(t.budget_weekly_nano, 0),
			COALESCE(t.budget_monthly_nano, 0), COALESCE(t.budget_total_nano, 0),
			v.label, v.purpose,
			v.key_hash, v.key_prefix, v.enabled,
			v.budget_daily_nano, v.budget_weekly_nano, v.budget_monthly_nano, v.budget_total_nano,
			v.created_at, COALESCE(v.last_used_at, 0)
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
			&v.TeamID, &v.TeamName,
			&v.TeamBudgets.DailyNano, &v.TeamBudgets.WeeklyNano,
			&v.TeamBudgets.MonthlyNano, &v.TeamBudgets.TotalNano,
			&v.Label, &v.Purpose,
			&v.KeyHash, &v.KeyPrefix, &v.Enabled,
			&v.Budgets.DailyNano, &v.Budgets.WeeklyNano, &v.Budgets.MonthlyNano, &v.Budgets.TotalNano,
			&v.CreatedAt, &v.LastUsedAt); err != nil {
			return nil, err
		}
		if v.Label == "" {
			v.Label = v.AppName
		}
		out = append(out, v)
	}
	return out, rows.Err()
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
