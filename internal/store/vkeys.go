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
// BudgetNano/RPMLimit 为 0 表示不限制。
type VKey struct {
	ID           int64
	AppName      string
	KeyHash      string
	KeyPrefix    string
	Enabled      bool
	BudgetNano   int64  // 周期预算上限（nanoUSD，1e-9 USD）；0 = 不限
	BudgetPeriod string // "total" | "daily" | "monthly"
	RPMLimit     int    // 每分钟最大请求数；0 = 不限
	CreatedAt    int64
	LastUsedAt   int64 // 0 = 从未使用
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

// CreateVKey 为应用签发新 key。同名应用重复签发会直接替换旧 key
// （旧 key 立即失效）——CLI 语义是"重置凭证"，不是"多 key 并存"。
// 重置凭证时保留已配置的预算与限流策略。
func (s *Store) CreateVKey(ctx context.Context, appName string) (plaintext string, v VKey, err error) {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return "", VKey{}, fmt.Errorf("应用名不能为空")
	}
	plaintext, err = GenerateVKey()
	if err != nil {
		return "", VKey{}, err
	}
	now := time.Now().UnixMilli()
	v = VKey{
		AppName:      appName,
		KeyHash:      HashVKey(plaintext),
		KeyPrefix:    plaintext[:12],
		Enabled:      true,
		BudgetPeriod: "monthly",
		CreatedAt:    now,
	}
	err = s.q.QueryRowContext(ctx, `
		INSERT INTO vkeys (app_name, key_hash, key_prefix, enabled, created_at)
		VALUES (?, ?, ?, 1, ?)
		ON CONFLICT(app_name) DO UPDATE SET
			key_hash = excluded.key_hash,
			key_prefix = excluded.key_prefix,
			enabled = 1,
			created_at = excluded.created_at,
			last_used_at = NULL
		RETURNING id, budget_nano, budget_period, rpm_limit`,
		appName, v.KeyHash, v.KeyPrefix, now,
	).Scan(&v.ID, &v.BudgetNano, &v.BudgetPeriod, &v.RPMLimit)
	if err != nil {
		return "", VKey{}, fmt.Errorf("签发 vkey %s: %w", appName, err)
	}
	return plaintext, v, nil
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

// FindVKeyByHash 是认证热路径。不存在与禁用同错，避免泄露应用清单。
func (s *Store) FindVKeyByHash(ctx context.Context, keyHash string) (VKey, error) {
	var v VKey
	err := s.q.QueryRowContext(ctx, `
		SELECT id, app_name, key_hash, key_prefix, enabled,
			budget_nano, budget_period, rpm_limit, created_at, COALESCE(last_used_at, 0)
		FROM vkeys WHERE key_hash = ? AND enabled = 1`, keyHash,
	).Scan(&v.ID, &v.AppName, &v.KeyHash, &v.KeyPrefix, &v.Enabled,
		&v.BudgetNano, &v.BudgetPeriod, &v.RPMLimit, &v.CreatedAt, &v.LastUsedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return VKey{}, ErrVKeyNotFound
	}
	if err != nil {
		return VKey{}, fmt.Errorf("查 vkey: %w", err)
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
	rows, err := s.q.QueryContext(ctx, `
		SELECT id, app_name, key_hash, key_prefix, enabled,
			budget_nano, budget_period, rpm_limit, created_at, COALESCE(last_used_at, 0)
		FROM vkeys ORDER BY app_name`)
	if err != nil {
		return nil, fmt.Errorf("列 vkeys: %w", err)
	}
	defer rows.Close()
	var out []VKey
	for rows.Next() {
		var v VKey
		if err := rows.Scan(&v.ID, &v.AppName, &v.KeyHash, &v.KeyPrefix, &v.Enabled,
			&v.BudgetNano, &v.BudgetPeriod, &v.RPMLimit, &v.CreatedAt, &v.LastUsedAt); err != nil {
			return nil, err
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
