package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrRouteNotFound = errors.New("路由不存在")

// Route 是虚拟聚合路由：将自由命名的对外模型名（如 cn-deepseek、in-deepseek、free）
// 映射到同协议下的一组候选 (provider, model) 目标，支持优先级降级与权重分流。
type Route struct {
	ID          int64
	Name        string
	Kind        string // "openai-compat" | "anthropic" | "gemini" | "systemone"
	Strategy    string // "priority" | "weighted"
	Description string
	Enabled     bool
	Targets     []RouteTarget
	CreatedAt   int64
	UpdatedAt   int64
}

// RouteTarget 是路由下的一条候选目标（必须指向已登记在对应 provider 白名单中的模型）。
type RouteTarget struct {
	ID           int64
	RouteID      int64
	ProviderID   int64
	ProviderName string
	ModelName    string
	Priority     int // 越小越优先（1 优先于 2）
	Weight       int // weighted 策略下的相对权重（>= 1）
	Enabled      bool
}

// ResolvedCandidate 是路由解析后的可执行上游目标（含已解密 APIKey 与计费单价）。
type ResolvedCandidate struct {
	Provider Provider
	Model    Model
	Priority int
	Weight   int
}

func normalizeRouteStrategy(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "priority", nil
	}
	switch s {
	case "priority", "weighted":
		return s, nil
	default:
		return "", fmt.Errorf("路由策略只接受 priority|weighted，当前 %q", s)
	}
}

func validateRouteKind(k string) error {
	switch k {
	case "openai-compat", "anthropic", "gemini", "systemone":
		return nil
	default:
		return fmt.Errorf("路由协议类型只接受 openai-compat|anthropic|gemini|systemone，当前 %q", k)
	}
}

// UpsertRoute 创建或更新一条虚拟路由及其全部候选目标（在单事务内原子替换 targets）。
func (s *Store) UpsertRoute(ctx context.Context, r Route) (Route, error) {
	r.Name = strings.TrimSpace(r.Name)
	r.Kind = strings.TrimSpace(r.Kind)
	r.Description = strings.TrimSpace(r.Description)
	if r.Name == "" {
		return Route{}, fmt.Errorf("路由名不能为空")
	}
	if err := validateRouteKind(r.Kind); err != nil {
		return Route{}, err
	}
	strategy, err := normalizeRouteStrategy(r.Strategy)
	if err != nil {
		return Route{}, err
	}
	r.Strategy = strategy
	if len(r.Targets) == 0 {
		return Route{}, fmt.Errorf("路由 %s 至少需要 1 个候选目标", r.Name)
	}

	var out Route
	err = s.WithinTx(ctx, func(tx *Store) error {
		// 先校验所有目标的 provider 存在、协议一致且模型已在该 provider 白名单中。
		type validatedTarget struct {
			providerID   int64
			providerName string
			modelName    string
			priority     int
			weight       int
			enabled      bool
		}
		seen := make(map[string]bool, len(r.Targets))
		vTargets := make([]validatedTarget, 0, len(r.Targets))
		for i, t := range r.Targets {
			pName := strings.TrimSpace(t.ProviderName)
			mName := strings.TrimSpace(t.ModelName)
			if pName == "" || mName == "" {
				return fmt.Errorf("第 %d 条目标缺少 provider 或 model_name", i+1)
			}
			key := pName + "/" + mName
			if seen[key] {
				return fmt.Errorf("路由目标重复: %s", key)
			}
			seen[key] = true

			p, perr := tx.GetProviderByNameAny(ctx, pName)
			if perr != nil {
				return fmt.Errorf("路由目标 provider %s 不存在: %w", pName, perr)
			}
			if p.Kind != r.Kind {
				return fmt.Errorf("路由 %s 为 %s 协议，目标 provider %s 为 %s 协议（同路由需同协议透传）",
					r.Name, r.Kind, p.Name, p.Kind)
			}
			var modelID int64
			if merr := tx.q.QueryRowContext(ctx,
				`SELECT id FROM models WHERE provider_id = ? AND name = ?`, p.ID, mName,
			).Scan(&modelID); errors.Is(merr, sql.ErrNoRows) {
				return fmt.Errorf("模型 %s/%s 未在该 provider 白名单中登记", p.Name, mName)
			} else if merr != nil {
				return fmt.Errorf("校验白名单模型 %s/%s: %w", p.Name, mName, merr)
			}

			prio := t.Priority
			if prio <= 0 {
				prio = i + 1
			}
			weight := t.Weight
			if weight <= 0 {
				weight = 1
			}
			vTargets = append(vTargets, validatedTarget{
				providerID:   p.ID,
				providerName: p.Name,
				modelName:    mName,
				priority:     prio,
				weight:       weight,
				enabled:      t.Enabled,
			})
		}

		now := time.Now().UnixMilli()
		if r.CreatedAt == 0 {
			r.CreatedAt = now
		}
		r.UpdatedAt = now
		if err := tx.q.QueryRowContext(ctx, `
			INSERT INTO routes (name, kind, strategy, description, enabled, created_at, updated_at)
			VALUES (?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(name) DO UPDATE SET
				kind = excluded.kind,
				strategy = excluded.strategy,
				description = excluded.description,
				updated_at = excluded.updated_at
			RETURNING id, enabled, created_at, updated_at`,
			r.Name, r.Kind, r.Strategy, r.Description, r.CreatedAt, r.UpdatedAt,
		).Scan(&r.ID, &r.Enabled, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return fmt.Errorf("upsert route %s: %w", r.Name, err)
		}

		if _, err := tx.q.ExecContext(ctx, `DELETE FROM route_targets WHERE route_id = ?`, r.ID); err != nil {
			return fmt.Errorf("清空路由旧目标: %w", err)
		}
		outTargets := make([]RouteTarget, 0, len(vTargets))
		for _, vt := range vTargets {
			var tid int64
			if err := tx.q.QueryRowContext(ctx, `
				INSERT INTO route_targets (route_id, provider_id, model_name, priority, weight, enabled)
				VALUES (?, ?, ?, ?, ?, ?)
				RETURNING id`,
				r.ID, vt.providerID, vt.modelName, vt.priority, vt.weight, vt.enabled,
			).Scan(&tid); err != nil {
				return fmt.Errorf("写路由目标 %s/%s: %w", vt.providerName, vt.modelName, err)
			}
			outTargets = append(outTargets, RouteTarget{
				ID:           tid,
				RouteID:      r.ID,
				ProviderID:   vt.providerID,
				ProviderName: vt.providerName,
				ModelName:    vt.modelName,
				Priority:     vt.priority,
				Weight:       vt.weight,
				Enabled:      vt.enabled,
			})
		}
		r.Targets = outTargets
		out = r
		return nil
	})
	return out, err
}

// GetRouteByName 查询已启用的路由及其目标（热路径用）。
func (s *Store) GetRouteByName(ctx context.Context, name string) (Route, error) {
	var r Route
	err := s.q.QueryRowContext(ctx, `
		SELECT id, name, kind, strategy, description, enabled, created_at, updated_at
		FROM routes WHERE name = ? AND enabled = 1`, strings.TrimSpace(name),
	).Scan(&r.ID, &r.Name, &r.Kind, &r.Strategy, &r.Description, &r.Enabled, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Route{}, ErrRouteNotFound
	}
	if err != nil {
		return Route{}, fmt.Errorf("查 route %s: %w", name, err)
	}
	targets, err := s.listRouteTargets(ctx, r.ID)
	if err != nil {
		return Route{}, err
	}
	r.Targets = targets
	return r, nil
}

// ResolveRouteCandidates 解析路由下当前所有可用候选（目标启用 + provider 启用 + 模型白名单启用），
// 自动解密上游 APIKey，按 priority ASC, id ASC 排好序。
func (s *Store) ResolveRouteCandidates(ctx context.Context, routeID int64) ([]ResolvedCandidate, error) {
	rows, err := s.q.QueryContext(ctx, `
		SELECT p.id, p.name, p.kind, p.base_url, p.api_key, p.region, p.node_id, p.enabled, p.created_at, p.updated_at,
			m.id, m.provider_id, p.name, m.name, m.upstream_model, m.price_in_nano, m.price_out_nano, m.enabled,
			rt.priority, rt.weight
		FROM route_targets rt
		JOIN providers p ON p.id = rt.provider_id
		JOIN models m ON m.provider_id = rt.provider_id AND m.name = rt.model_name
		WHERE rt.route_id = ? AND rt.enabled = 1 AND p.enabled = 1 AND m.enabled = 1
		ORDER BY rt.priority ASC, rt.id ASC`, routeID)
	if err != nil {
		return nil, fmt.Errorf("解析路由候选: %w", err)
	}
	defer rows.Close()

	var out []ResolvedCandidate
	for rows.Next() {
		var c ResolvedCandidate
		if err := rows.Scan(
			&c.Provider.ID, &c.Provider.Name, &c.Provider.Kind, &c.Provider.BaseURL, &c.Provider.APIKey,
			&c.Provider.Region, &c.Provider.NodeID, &c.Provider.Enabled, &c.Provider.CreatedAt, &c.Provider.UpdatedAt,
			&c.Model.ID, &c.Model.ProviderID, &c.Model.ProviderName, &c.Model.Name, &c.Model.UpstreamModel,
			&c.Model.PriceInNano, &c.Model.PriceOutNano, &c.Model.Enabled,
			&c.Priority, &c.Weight,
		); err != nil {
			return nil, err
		}
		if c.Provider.APIKey, err = s.decryptSecret(c.Provider.APIKey); err != nil {
			return nil, fmt.Errorf("解密路由目标 provider %s api_key: %w", c.Provider.Name, err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListRoutes 返回全部路由（含禁用）及其目标列表，供管理端与 CLI 展示。
func (s *Store) ListRoutes(ctx context.Context) ([]Route, error) {
	return s.listRoutesFiltered(ctx, false)
}

// ListEnabledRoutes 返回所有启用中的路由，供 /v1/models 与 /v1beta/models 列出。
func (s *Store) ListEnabledRoutes(ctx context.Context) ([]Route, error) {
	return s.listRoutesFiltered(ctx, true)
}

func (s *Store) listRoutesFiltered(ctx context.Context, enabledOnly bool) ([]Route, error) {
	q := `SELECT id, name, kind, strategy, description, enabled, created_at, updated_at FROM routes`
	if enabledOnly {
		q += ` WHERE enabled = 1`
	}
	q += ` ORDER BY name`
	rows, err := s.q.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("列 routes: %w", err)
	}
	var out []Route
	for rows.Next() {
		var r Route
		if err := rows.Scan(&r.ID, &r.Name, &r.Kind, &r.Strategy, &r.Description, &r.Enabled, &r.CreatedAt, &r.UpdatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// rows 关闭后再逐条加载 targets，兼容 MaxOpenConns(1)。
	for i := range out {
		ts, err := s.listRouteTargets(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Targets = ts
	}
	return out, nil
}

func (s *Store) listRouteTargets(ctx context.Context, routeID int64) ([]RouteTarget, error) {
	rows, err := s.q.QueryContext(ctx, `
		SELECT rt.id, rt.route_id, rt.provider_id, p.name, rt.model_name, rt.priority, rt.weight, rt.enabled
		FROM route_targets rt
		JOIN providers p ON p.id = rt.provider_id
		WHERE rt.route_id = ?
		ORDER BY rt.priority ASC, rt.id ASC`, routeID)
	if err != nil {
		return nil, fmt.Errorf("列 route_targets: %w", err)
	}
	defer rows.Close()
	var out []RouteTarget
	for rows.Next() {
		var t RouteTarget
		if err := rows.Scan(&t.ID, &t.RouteID, &t.ProviderID, &t.ProviderName, &t.ModelName, &t.Priority, &t.Weight, &t.Enabled); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SetRouteEnabled(ctx context.Context, name string, enabled bool) error {
	res, err := s.q.ExecContext(ctx,
		`UPDATE routes SET enabled = ?, updated_at = ? WHERE name = ?`,
		enabled, time.Now().UnixMilli(), strings.TrimSpace(name))
	if err != nil {
		return fmt.Errorf("改 route %s enabled: %w", name, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRouteNotFound
	}
	return nil
}

func (s *Store) DeleteRoute(ctx context.Context, name string) error {
	res, err := s.q.ExecContext(ctx, `DELETE FROM routes WHERE name = ?`, strings.TrimSpace(name))
	if err != nil {
		return fmt.Errorf("删 route %s: %w", name, err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrRouteNotFound
	}
	return nil
}
