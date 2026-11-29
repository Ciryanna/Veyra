package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DimensionHeaderPrefix 是客户端传递登记字段的统一 HTTP 请求头前缀（不区分大小写）。
	DimensionHeaderPrefix = "x-veyra-"
	// UntaggedDimensionLabel 是按自定义维度聚合时，未携带该请求头的调用归类展示名。
	UntaggedDimensionLabel = "(未标记)"
	maxTagValueRunes       = 128
)

var ErrDimensionNotFound = errors.New("统计维度不存在")

// UsageDimension 是一个预先登记的自定义统计维度（如 user、feature、course）。
// 客户端通过 HTTP Header `X-Veyra-<key>` 传值，网关采集后在转发上游前剥离。
type UsageDimension struct {
	ID          int64
	Key         string // 规范化小写标识：[a-z0-9-]，1~32 字符
	Label       string // 展示名，如「用户」「功能模块」
	Description string
	Enabled     bool
	CreatedAt   int64
	UpdatedAt   int64
}

// HeaderName 返回推荐给客户端展示的规范请求头名（如 user -> X-Veyra-User，end-user -> X-Veyra-End-User）。
func (d UsageDimension) HeaderName() string {
	return FormatDimensionHeader(d.Key)
}

func FormatDimensionHeader(key string) string {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(key)), "-")
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	return "X-Veyra-" + strings.Join(parts, "-")
}

// NormalizeDimensionKey 校验并规范化维度标识：仅允许小写字母、数字和短横线，
// 首字符为字母或数字，长度 1~32，且不能与内建维度名冲突。
func NormalizeDimensionKey(raw string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(raw))
	k = strings.TrimPrefix(k, DimensionHeaderPrefix)
	if k == "" {
		return "", fmt.Errorf("维度标识 key 不能为空")
	}
	if len(k) > 32 {
		return "", fmt.Errorf("维度标识 key 最长 32 个字符")
	}
	if k == "team" || k == "vkey" || k == "provider" {
		return "", fmt.Errorf("维度标识 %q 与内建维度冲突，请换一个名称", k)
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		isDash := c == '-'
		if i == 0 && !(isLower || isDigit) {
			return "", fmt.Errorf("维度标识 %q 必须以字母或数字开头", raw)
		}
		if !(isLower || isDigit || isDash) {
			return "", fmt.Errorf("维度标识 %q 仅允许小写字母、数字与短横线 '-'", raw)
		}
	}
	if k[len(k)-1] == '-' {
		return "", fmt.Errorf("维度标识 %q 不能以短横线结尾", raw)
	}
	return k, nil
}

// SanitizeTagValue 清理客户端传入的维度值：去首尾空白、剥除控制字符并限制最大 128 字符。
func SanitizeTagValue(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	s := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(s) <= maxTagValueRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxTagValueRunes]))
}

// UpsertDimension 登记或更新一个自定义统计维度。
func (s *Store) UpsertDimension(ctx context.Context, d UsageDimension) (UsageDimension, error) {
	key, err := NormalizeDimensionKey(d.Key)
	if err != nil {
		return UsageDimension{}, err
	}
	label := strings.TrimSpace(d.Label)
	if label == "" {
		label = key
	}
	desc := strings.TrimSpace(d.Description)
	now := time.Now().UnixMilli()
	if d.CreatedAt == 0 {
		d.CreatedAt = now
	}
	d.Key = key
	d.Label = label
	d.Description = desc
	d.UpdatedAt = now
	if !d.Enabled {
		// 新建时若未显式设值，调用方通常会传 Enabled=true；更新时保持原有 enabled 状态不覆盖。
	}
	err = s.q.QueryRowContext(ctx, `
		INSERT INTO usage_dimensions (key, label, description, enabled, created_at, updated_at)
		VALUES (?, ?, ?, 1, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			label = excluded.label,
			description = excluded.description,
			updated_at = excluded.updated_at
		RETURNING id, enabled, created_at, updated_at`,
		d.Key, d.Label, d.Description, d.CreatedAt, d.UpdatedAt,
	).Scan(&d.ID, &d.Enabled, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return UsageDimension{}, fmt.Errorf("upsert dimension %s: %w", d.Key, err)
	}
	return d, nil
}

// GetDimensionByKey 按 key 查询单个维度。
func (s *Store) GetDimensionByKey(ctx context.Context, key string) (UsageDimension, error) {
	var d UsageDimension
	err := s.q.QueryRowContext(ctx, `
		SELECT id, key, label, description, enabled, created_at, updated_at
		FROM usage_dimensions WHERE key = ?`, strings.ToLower(strings.TrimSpace(key)),
	).Scan(&d.ID, &d.Key, &d.Label, &d.Description, &d.Enabled, &d.CreatedAt, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UsageDimension{}, ErrDimensionNotFound
	}
	if err != nil {
		return UsageDimension{}, fmt.Errorf("查 dimension %s: %w", key, err)
	}
	return d, nil
}

// ListDimensions 列出全部登记维度（含已禁用），按 key 升序。
func (s *Store) ListDimensions(ctx context.Context) ([]UsageDimension, error) {
	rows, err := s.q.QueryContext(ctx, `
		SELECT id, key, label, description, enabled, created_at, updated_at
		FROM usage_dimensions ORDER BY key`)
	if err != nil {
		return nil, fmt.Errorf("列 usage_dimensions: %w", err)
	}
	defer rows.Close()
	var out []UsageDimension
	for rows.Next() {
		var d UsageDimension
		if err := rows.Scan(&d.ID, &d.Key, &d.Label, &d.Description, &d.Enabled, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ListEnabledDimensionKeys 返回当前启用中的登记维度 key 集合，供推理热路径缓存使用。
func (s *Store) ListEnabledDimensionKeys(ctx context.Context) (map[string]bool, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT key FROM usage_dimensions WHERE enabled = 1`)
	if err != nil {
		return nil, fmt.Errorf("列启用维度: %w", err)
	}
	defer rows.Close()
	out := make(map[string]bool)
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// SetDimensionEnabled 启停维度采集（不影响历史已落库标签）。
func (s *Store) SetDimensionEnabled(ctx context.Context, key string, enabled bool) error {
	now := time.Now().UnixMilli()
	res, err := s.q.ExecContext(ctx,
		`UPDATE usage_dimensions SET enabled = ?, updated_at = ? WHERE key = ?`,
		enabled, now, strings.ToLower(strings.TrimSpace(key)))
	if err != nil {
		return fmt.Errorf("改 dimension %s enabled: %w", key, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDimensionNotFound
	}
	return nil
}

// DeleteDimension 删除维度定义（不清理历史 usage_event_tags 审计数据）。
func (s *Store) DeleteDimension(ctx context.Context, key string) error {
	res, err := s.q.ExecContext(ctx,
		`DELETE FROM usage_dimensions WHERE key = ?`, strings.ToLower(strings.TrimSpace(key)))
	if err != nil {
		return fmt.Errorf("删 dimension %s: %w", key, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrDimensionNotFound
	}
	return nil
}
