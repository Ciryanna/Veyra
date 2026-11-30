package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	ErrCatalogModelNotFound = errors.New("目录模型不存在")
	catalogSlugPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

const (
	CatalogKindRoute  = "route"
	CatalogKindDirect = "direct"
)

// CatalogEntry 指向一条虚拟路由（Ref = 路由名）或一个供应商直连模型（Ref = provider/model）。
type CatalogEntry struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// CatalogModel 是模型目录中的一个「模型」：它下面挂着可以调用它的路由与直连。
// PriceIn/PriceOut 是模型级标准计费单价（nanoUSD/token）：所有入口统一按此计价，不区分供应商与渠道。
type CatalogModel struct {
	ID          int64
	Slug        string
	Name        string
	Vendor      string
	Description string
	Enabled     bool
	SortOrder   int
	PriceInNano  int64
	PriceOutNano int64
	Entries     []CatalogEntry
	CreatedAt   int64
	UpdatedAt   int64
}

// CostFor 计算一次调用的模型级成本（nanoUSD）。
func (m CatalogModel) CostFor(inputTokens, outputTokens int64) int64 {
	return inputTokens*m.PriceInNano + outputTokens*m.PriceOutNano
}

// NormalizeCatalogSlug 校验并规范化目录模型标识。
func NormalizeCatalogSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if !catalogSlugPattern.MatchString(slug) {
		return "", fmt.Errorf("目录标识需由小写字母、数字、点、下划线和短横线组成（1-64 位，如 deepseek-v4.1-flash）")
	}
	return slug, nil
}

func normalizeCatalogEntries(in []CatalogEntry) ([]CatalogEntry, error) {
	seen := make(map[string]struct{}, len(in))
	out := make([]CatalogEntry, 0, len(in))
	for _, e := range in {
		kind := strings.ToLower(strings.TrimSpace(e.Kind))
		ref := strings.TrimSpace(e.Ref)
		if ref == "" {
			return nil, fmt.Errorf("目录条目的引用不能为空")
		}
		switch kind {
		case CatalogKindRoute:
		case CatalogKindDirect:
			p, m, ok := strings.Cut(ref, "/")
			if !ok || strings.TrimSpace(p) == "" || strings.TrimSpace(m) == "" {
				return nil, fmt.Errorf("直连条目 %q 格式应为 provider/model", ref)
			}
		default:
			return nil, fmt.Errorf("目录条目类型只接受 route|direct，当前 %q", e.Kind)
		}
		key := kind + "\x00" + ref
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, CatalogEntry{Kind: kind, Ref: ref})
	}
	return out, nil
}

// UpsertCatalogModel 按 slug 创建或更新目录模型，并整体替换其条目。
// 条目已被其他目录模型占用时视为「移动」：从原模型摘下并挂到当前模型。
func (s *Store) UpsertCatalogModel(ctx context.Context, m CatalogModel) (CatalogModel, error) {
	slug, err := NormalizeCatalogSlug(m.Slug)
	if err != nil {
		return CatalogModel{}, err
	}
	name := strings.TrimSpace(m.Name)
	if name == "" {
		name = slug
	}
	entries, err := normalizeCatalogEntries(m.Entries)
	if err != nil {
		return CatalogModel{}, err
	}
	now := time.Now().UnixMilli()

	var id int64
	err = s.WithinTx(ctx, func(tx *Store) error {
		if _, err := tx.q.ExecContext(ctx, `
			INSERT INTO catalog_models (slug, name, vendor, description, enabled, sort_order, price_in_nano, price_out_nano, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(slug) DO UPDATE SET
				name = excluded.name, vendor = excluded.vendor, description = excluded.description,
				enabled = excluded.enabled, sort_order = excluded.sort_order,
				price_in_nano = CASE WHEN excluded.price_in_nano > 0 THEN excluded.price_in_nano ELSE catalog_models.price_in_nano END,
				price_out_nano = CASE WHEN excluded.price_out_nano > 0 THEN excluded.price_out_nano ELSE catalog_models.price_out_nano END,
				updated_at = excluded.updated_at`,
			slug, name, strings.TrimSpace(m.Vendor), strings.TrimSpace(m.Description),
			boolInt(m.Enabled), m.SortOrder, m.PriceInNano, m.PriceOutNano, now, now); err != nil {
			return fmt.Errorf("写入目录模型 %s: %w", slug, err)
		}
		if err := tx.q.QueryRowContext(ctx, `SELECT id FROM catalog_models WHERE slug = ?`, slug).Scan(&id); err != nil {
			return fmt.Errorf("读取目录模型 %s: %w", slug, err)
		}
		if _, err := tx.q.ExecContext(ctx, `DELETE FROM catalog_entries WHERE model_id = ?`, id); err != nil {
			return fmt.Errorf("清理目录条目: %w", err)
		}
		for _, e := range entries {
			// 先摘掉其他模型对同一目标的占用，再挂到当前模型。
			if _, err := tx.q.ExecContext(ctx, `DELETE FROM catalog_entries WHERE kind = ? AND ref = ?`, e.Kind, e.Ref); err != nil {
				return fmt.Errorf("移动目录条目 %s: %w", e.Ref, err)
			}
			if _, err := tx.q.ExecContext(ctx,
				`INSERT INTO catalog_entries (model_id, kind, ref) VALUES (?, ?, ?)`, id, e.Kind, e.Ref); err != nil {
				return fmt.Errorf("写入目录条目 %s: %w", e.Ref, err)
			}
		}
		return nil
	})
	if err != nil {
		return CatalogModel{}, err
	}
	return s.GetCatalogModel(ctx, slug)
}

// GetCatalogModel 按 slug 读取单个目录模型（含条目）。
func (s *Store) GetCatalogModel(ctx context.Context, slug string) (CatalogModel, error) {
	all, err := s.ListCatalogModels(ctx)
	if err != nil {
		return CatalogModel{}, err
	}
	want := strings.ToLower(strings.TrimSpace(slug))
	for _, m := range all {
		if m.Slug == want {
			return m, nil
		}
	}
	return CatalogModel{}, ErrCatalogModelNotFound
}

// ListCatalogModels 返回全部目录模型（含禁用）及其条目，按 sort_order、名称排序。
func (s *Store) ListCatalogModels(ctx context.Context) ([]CatalogModel, error) {
	rows, err := s.q.QueryContext(ctx, `
		SELECT id, slug, name, vendor, description, enabled, sort_order, price_in_nano, price_out_nano, created_at, updated_at
		FROM catalog_models ORDER BY sort_order ASC, name ASC, slug ASC`)
	if err != nil {
		return nil, fmt.Errorf("列目录模型: %w", err)
	}
	var out []CatalogModel
	for rows.Next() {
		var m CatalogModel
		var enabled int
		if err := rows.Scan(&m.ID, &m.Slug, &m.Name, &m.Vendor, &m.Description, &enabled, &m.SortOrder, &m.PriceInNano, &m.PriceOutNano, &m.CreatedAt, &m.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		m.Enabled = enabled == 1
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	// MaxOpenConns(1)：必须先关闭主查询再查条目。
	rows.Close()

	if len(out) == 0 {
		return out, nil
	}
	idx := make(map[int64]int, len(out))
	for i := range out {
		idx[out[i].ID] = i
		out[i].Entries = []CatalogEntry{}
	}
	erows, err := s.q.QueryContext(ctx, `SELECT model_id, kind, ref FROM catalog_entries ORDER BY kind ASC, ref ASC`)
	if err != nil {
		return nil, fmt.Errorf("列目录条目: %w", err)
	}
	defer erows.Close()
	for erows.Next() {
		var mid int64
		var e CatalogEntry
		if err := erows.Scan(&mid, &e.Kind, &e.Ref); err != nil {
			return nil, err
		}
		if i, ok := idx[mid]; ok {
			out[i].Entries = append(out[i].Entries, e)
		}
	}
	return out, erows.Err()
}

// DeleteCatalogModel 删除目录模型（其条目随外键级联删除，路由与直连本身不受影响，会回到「未归类」）。
func (s *Store) DeleteCatalogModel(ctx context.Context, slug string) error {
	res, err := s.q.ExecContext(ctx, `DELETE FROM catalog_models WHERE slug = ?`, strings.ToLower(strings.TrimSpace(slug)))
	if err != nil {
		return fmt.Errorf("删目录模型 %s: %w", slug, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrCatalogModelNotFound
	}
	return nil
}
