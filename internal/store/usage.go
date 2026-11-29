package store

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// UsageEvent 是一次上游调用的记账行。无论成败都落一行：
// 失败行（status_code=0 / 4xx / 5xx）同样是"这个应用在干什么"的观测数据。
type UsageEvent struct {
	ID           int64
	VKeyID       int64
	ProviderID   int64 // 0 = 未路由到 provider（网络失败/配置缺失）
	Model        string
	Endpoint     string // "chat" | "systemone"
	InputTokens  int64
	OutputTokens int64
	StatusCode   int
	DurationMs   int64
	// CostNano 是记账时锁定的成本（nanoUSD，1e-9 USD）：价格取自当时的
	// models 表，之后改价不改历史——"当时花的钱"才是账实相符。
	CostNano  int64
	ErrorMsg  string
	CreatedAt int64

	// AppName 是运行时携带的展示字段（httpapi 业务日志用），不落库——
	// vkeys 表才是应用名的真相，记账行只存 vkey_id 外键。
	AppName string `json:"-"`

	// PriceInNano/PriceOutNano 是运行时携带的计费单价（路由时从 models
	// 表带出），不落库。recordUsage 据此把 CostNano 锁进记账行：
	// 之后改价不改历史。级联场景下价格配置在哪一跳，成本就记在哪一跳
	// （egress 中转不重复计费）。
	PriceInNano  int64 `json:"-"`
	PriceOutNano int64 `json:"-"`
}

func (s *Store) InsertUsageEvent(ctx context.Context, e UsageEvent) error {
	e.CreatedAt = time.Now().UnixMilli()
	// ProviderID=0 表示未路由到任何 provider（网络失败/配置缺失），落 NULL：
	// 外键约束下 0 会炸，且 NULL 才是"没有"的正确表达。
	var providerID any
	if e.ProviderID > 0 {
		providerID = e.ProviderID
	}
	res, err := s.q.ExecContext(ctx, `
		INSERT INTO usage_events (vkey_id, provider_id, model, endpoint,
			input_tokens, output_tokens, status_code, duration_ms, cost_nano, error_msg, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.VKeyID, providerID, e.Model, e.Endpoint,
		e.InputTokens, e.OutputTokens, e.StatusCode, e.DurationMs, e.CostNano, e.ErrorMsg, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("落 usage_events: %w", err)
	}
	e.ID, _ = res.LastInsertId()
	return nil
}

// UsageRow 是聚合结果。请求数与 token 之和按维度分组。
type UsageRow struct {
	Label         string // 应用名或 provider 名
	Requests      int64
	InputTokens   int64
	OutputTokens  int64
	TotalTokens   int64
	ErrorCount    int64 // status_code 为 0 或 >=400
	AvgDurationMs int64
	CostNano      int64
}

// UsageByVKey 按应用聚合，since/until 为 Unix 毫秒（0 = 不限）。
func (s *Store) UsageByVKey(ctx context.Context, since, until int64) ([]UsageRow, error) {
	return s.UsageByVKeyFiltered(ctx, since, until, "")
}

// UsageByVKeyFiltered 按应用 Key 聚合，支持按团队下钻筛选。
func (s *Store) UsageByVKeyFiltered(ctx context.Context, since, until int64, teamFilter string) ([]UsageRow, error) {
	return usageAggregate(ctx, s.q, `
		SELECT v.app_name AS label, COUNT(*) AS requests,
			COALESCE(SUM(e.input_tokens), 0), COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			CAST(COALESCE(AVG(e.duration_ms), 0) AS INTEGER),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = v.team_id`, since, until, teamFilter,
		"GROUP BY v.app_name ORDER BY requests DESC")
}

// UsageByTeam 按团队聚合（无团队归属的 Key 归入“未分组”）。
func (s *Store) UsageByTeam(ctx context.Context, since, until int64, teamFilter string) ([]UsageRow, error) {
	return usageAggregate(ctx, s.q, `
		SELECT COALESCE(t.name, '`+UngroupedTeamLabel+`') AS agg_label, COUNT(*) AS requests,
			COALESCE(SUM(e.input_tokens), 0), COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			CAST(COALESCE(AVG(e.duration_ms), 0) AS INTEGER),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = v.team_id`, since, until, teamFilter,
		"GROUP BY COALESCE(t.name, '"+UngroupedTeamLabel+"') ORDER BY requests DESC")
}

// UsageByProvider 按上游聚合，since/until 为 Unix 毫秒（0 = 不限）。
func (s *Store) UsageByProvider(ctx context.Context, since, until int64) ([]UsageRow, error) {
	return s.UsageByProviderFiltered(ctx, since, until, "")
}

// UsageByProviderFiltered 按上游聚合，支持按团队下钻筛选。
func (s *Store) UsageByProviderFiltered(ctx context.Context, since, until int64, teamFilter string) ([]UsageRow, error) {
	return usageAggregate(ctx, s.q, `
		SELECT COALESCE(p.name, '(未路由)') AS agg_label, COUNT(*) AS requests,
			COALESCE(SUM(e.input_tokens), 0), COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			CAST(COALESCE(AVG(e.duration_ms), 0) AS INTEGER),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = v.team_id
		LEFT JOIN providers p ON p.id = e.provider_id`, since, until, teamFilter,
		"GROUP BY COALESCE(p.name, '(未路由)') ORDER BY requests DESC")
}

func appendUsageFilters(since, until int64, teamFilter string) (string, []any) {
	var conds []string
	var args []any
	if since > 0 {
		conds = append(conds, "e.created_at >= ?")
		args = append(args, since)
	}
	if until > 0 {
		conds = append(conds, "e.created_at < ?")
		args = append(args, until)
	}
	switch strings.TrimSpace(teamFilter) {
	case "":
	case UngroupedTeamFilter:
		conds = append(conds, "v.team_id IS NULL")
	default:
		conds = append(conds, "t.name = ?")
		args = append(args, strings.TrimSpace(teamFilter))
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func usageAggregate(ctx context.Context, q querier, selectHead string, since, until int64, teamFilter, tail string) ([]UsageRow, error) {
	where, args := appendUsageFilters(since, until, teamFilter)
	rows, err := q.QueryContext(ctx, selectHead+where+" "+tail, args...)
	if err != nil {
		return nil, fmt.Errorf("聚合 usage: %w", err)
	}
	defer rows.Close()
	var out []UsageRow
	for rows.Next() {
		var r UsageRow
		if err := rows.Scan(&r.Label, &r.Requests, &r.InputTokens, &r.OutputTokens, &r.ErrorCount, &r.AvgDurationMs, &r.CostNano); err != nil {
			return nil, err
		}
		r.TotalTokens = r.InputTokens + r.OutputTokens
		out = append(out, r)
	}
	return out, rows.Err()
}

// VKeyCostSince 查询指定 vkey 自 since（Unix 毫秒，0 = 全量）以来的累计成本（nanoUSD）。
// 命中 idx_usage_vkey_time 索引，供预算拦截热路径使用。
func (s *Store) VKeyCostSince(ctx context.Context, vkeyID, since int64) (int64, error) {
	var total int64
	var err error
	if since > 0 {
		err = s.q.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(cost_nano), 0) FROM usage_events WHERE vkey_id = ? AND created_at >= ?`,
			vkeyID, since,
		).Scan(&total)
	} else {
		err = s.q.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(cost_nano), 0) FROM usage_events WHERE vkey_id = ?`,
			vkeyID,
		).Scan(&total)
	}
	if err != nil {
		return 0, fmt.Errorf("查 vkey 累计成本: %w", err)
	}
	return total, nil
}

// UsageDetail 是单条用量与审计明细（JOIN vkeys 与 providers），供 CSV 导出使用。
type UsageDetail struct {
	ID           int64
	CreatedAt    int64 // Unix 毫秒
	AppName      string
	ProviderName string
	Model        string
	Endpoint     string
	InputTokens  int64
	OutputTokens int64
	StatusCode   int
	DurationMs   int64
	CostNano     int64
	ErrorMsg     string
}

// ListUsageEvents 查询时间窗口内的用量明细（since/until 为 Unix 毫秒，0 = 不限），
// JOIN vkeys 与 providers，按 created_at DESC 返回。
func (s *Store) ListUsageEvents(ctx context.Context, since, until int64) ([]UsageDetail, error) {
	return s.ListUsageEventsFiltered(ctx, since, until, "")
}

// ListUsageEventsFiltered 支持按团队筛选用量明细（空 = 全部，UngroupedTeamFilter = 未分组）。
func (s *Store) ListUsageEventsFiltered(ctx context.Context, since, until int64, teamFilter string) ([]UsageDetail, error) {
	where, args := appendUsageFilters(since, until, teamFilter)
	rows, err := s.q.QueryContext(ctx, `
		SELECT e.id, e.created_at, v.app_name, COALESCE(p.name, ''),
			e.model, e.endpoint, e.input_tokens, e.output_tokens,
			e.status_code, e.duration_ms, e.cost_nano, COALESCE(e.error_msg, '')
		FROM usage_events e
		JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = v.team_id
		LEFT JOIN providers p ON p.id = e.provider_id`+where+`
		ORDER BY e.created_at DESC, e.id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("列 usage_events 明细: %w", err)
	}
	defer rows.Close()

	var out []UsageDetail
	for rows.Next() {
		var d UsageDetail
		if err := rows.Scan(
			&d.ID, &d.CreatedAt, &d.AppName, &d.ProviderName,
			&d.Model, &d.Endpoint, &d.InputTokens, &d.OutputTokens,
			&d.StatusCode, &d.DurationMs, &d.CostNano, &d.ErrorMsg,
		); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// FormatNanoUSD 将整数 nanoUSD 精确格式化为 9 位小数美元字符串，避免浮点精度丢失。
func FormatNanoUSD(nano int64) string {
	sign := ""
	if nano < 0 {
		sign = "-"
		nano = -nano
	}
	return fmt.Sprintf("%s%d.%09d", sign, nano/1e9, nano%1e9)
}

// WriteUsageCSV 使用标准库 encoding/csv 输出审计明细 CSV。
func WriteUsageCSV(w io.Writer, rows []UsageDetail) error {
	cw := csv.NewWriter(w)
	header := []string{
		"timestamp_utc", "app_name", "provider", "model", "endpoint",
		"input_tokens", "output_tokens", "status_code", "duration_ms", "cost_usd", "error_msg",
	}
	if err := cw.Write(header); err != nil {
		return fmt.Errorf("写 CSV 表头: %w", err)
	}
	for _, r := range rows {
		rec := []string{
			time.UnixMilli(r.CreatedAt).UTC().Format("2006-01-02T15:04:05.000Z"),
			r.AppName,
			r.ProviderName,
			r.Model,
			r.Endpoint,
			strconv.FormatInt(r.InputTokens, 10),
			strconv.FormatInt(r.OutputTokens, 10),
			strconv.Itoa(r.StatusCode),
			strconv.FormatInt(r.DurationMs, 10),
			FormatNanoUSD(r.CostNano),
			r.ErrorMsg,
		}
		if err := cw.Write(rec); err != nil {
			return fmt.Errorf("写 CSV 行: %w", err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("刷新 CSV: %w", err)
	}
	return nil
}
