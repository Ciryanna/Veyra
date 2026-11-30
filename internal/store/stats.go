package store

import (
	"context"
	"fmt"
)

// Stats 是仪表盘概览的聚合块（M2 UI 首屏卡片）。
type Stats struct {
	Requests   int64 // 窗口内总请求数
	InputTok   int64
	OutputTok  int64
	Errors     int64 // status_code = 0（网络）或 >= 400
	ActiveApps int64 // 窗口内有调用的应用数
	CostNano   int64 // 窗口内累计成本（未定价模型贡献 0）
}

// StatsSince 聚合 since（Unix 毫秒）之后的用量。since=0 即全量。
func (s *Store) StatsSince(ctx context.Context, since int64) (Stats, error) {
	return s.StatsWithFilter(ctx, UsageFilter{Since: since})
}

// StatsSinceFiltered 聚合 since 之后的用量，可按 teamFilter 筛选。
func (s *Store) StatsSinceFiltered(ctx context.Context, since int64, teamFilter string) (Stats, error) {
	return s.StatsWithFilter(ctx, UsageFilter{Since: since, Team: teamFilter})
}

// StatsWithFilter 按统一 UsageFilter（时间窗口 + 团队 + 自定义维度）聚合概览统计。
func (s *Store) StatsWithFilter(ctx context.Context, f UsageFilter) (Stats, error) {
	where, args := appendUsageFilters(f)
	var st Stats
	err := s.q.QueryRowContext(ctx, `
		SELECT COUNT(*),
			COALESCE(SUM(e.input_tokens), 0),
			COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT COALESCE(NULLIF(v.app_name, ''), NULLIF(e.vkey_name, ''), CAST(e.vkey_id AS TEXT))),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		LEFT JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = COALESCE(v.team_id, e.team_id)`+where, args...,
	).Scan(&st.Requests, &st.InputTok, &st.OutputTok, &st.Errors, &st.ActiveApps, &st.CostNano)
	if err != nil {
		return Stats{}, fmt.Errorf("聚合 stats: %w", err)
	}
	return st, nil
}
