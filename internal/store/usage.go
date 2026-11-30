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

// UsageFilter 统一封装用量统计、聚合与明细导出的查询过滤条件。
type UsageFilter struct {
	Since    int64  // Unix 毫秒，0 = 不限
	Until    int64  // Unix 毫秒，0 = 不限
	Team     string // 空 = 全部团队
	DimKey   string // 可选：按自定义维度下钻过滤（如 user）
	DimValue string // 可选：维度值（UntaggedDimensionLabel 表示未标记）
}

// UsageEvent 是一次上游调用的记账行。无论成败都落一行：
// 失败行（status_code=0 / 4xx / 5xx）同样是"这个应用在干什么"的观测数据。
type UsageEvent struct {
	ID           int64
	VKeyID       int64
	ProviderID   int64 // 0 = 未路由到 provider（网络失败/配置缺失）
	Model        string
	Endpoint     string // "chat" | "systemone" | ...
	InputTokens  int64
	OutputTokens int64
	StatusCode   int
	DurationMs   int64
	// CostNano 是记账时锁定的成本（nanoUSD，1e-9 USD）：价格取自当时的
	// models 表，之后改价不改历史——"当时花的钱"才是账实相符。
	CostNano  int64
	ErrorMsg  string
	CreatedAt int64

	// Tags 是从客户端 X-Veyra-<key> 请求头采集到的已登记维度标签（仅非空值落 usage_event_tags）。
	Tags map[string]string `json:"-"`

	// AppName 是运行时携带的展示字段（httpapi 业务日志用），不落库。
	AppName string `json:"-"`

	// CatalogSlug 是本次调用归属的目录模型标识（模型级计费维度），落库供按模型聚合。
	CatalogSlug string `json:"-"`

	// PriceInNano/PriceOutNano 是运行时携带的计费单价，不落库。
	PriceInNano  int64 `json:"-"`
	PriceOutNano int64 `json:"-"`
}

func (s *Store) InsertUsageEvent(ctx context.Context, e UsageEvent) error {
	if e.CreatedAt <= 0 {
		e.CreatedAt = time.Now().UnixMilli()
	}
	var providerID any
	if e.ProviderID > 0 {
		providerID = e.ProviderID
	}

	// 过滤有效标签；无标签时走单条 INSERT，零额外事务与写盘开销。
	var cleanTags map[string]string
	for k, v := range e.Tags {
		val := SanitizeTagValue(v)
		if k != "" && val != "" {
			if cleanTags == nil {
				cleanTags = make(map[string]string, len(e.Tags))
			}
			cleanTags[k] = val
		}
	}

	insertCore := func(q querier) (int64, error) {
		res, err := q.ExecContext(ctx, `
			INSERT INTO usage_events (
				vkey_id, vkey_name, team_id, team_name,
				provider_id, provider_name,
				model, catalog_slug, endpoint, input_tokens, output_tokens,
				status_code, duration_ms, cost_nano, error_msg, created_at
			)
			VALUES (
				(SELECT id FROM vkeys WHERE id = ?),
				COALESCE((SELECT app_name FROM vkeys WHERE id = ?), ''),
				(SELECT team_id FROM vkeys WHERE id = ?),
				COALESCE((SELECT t.name FROM vkeys v JOIN teams t ON t.id = v.team_id WHERE v.id = ?), ''),
				(SELECT id FROM providers WHERE id = ?),
				COALESCE((SELECT name FROM providers WHERE id = ?), ''),
				?, ?, ?, ?, ?, ?, ?, ?, ?, ?
			)`,
			e.VKeyID, e.VKeyID, e.VKeyID, e.VKeyID,
			providerID, providerID,
			e.Model, e.CatalogSlug, e.Endpoint,
			e.InputTokens, e.OutputTokens, e.StatusCode, e.DurationMs, e.CostNano, e.ErrorMsg, e.CreatedAt)
		if err != nil {
			return 0, fmt.Errorf("落 usage_events: %w", err)
		}
		id, _ := res.LastInsertId()
		return id, nil
	}

	if len(cleanTags) == 0 {
		id, err := insertCore(s.q)
		if err != nil {
			return err
		}
		e.ID = id
		return nil
	}

	return s.WithinTx(ctx, func(tx *Store) error {
		id, err := insertCore(tx.q)
		if err != nil {
			return err
		}
		e.ID = id
		for k, v := range cleanTags {
			if _, err := tx.q.ExecContext(ctx,
				`INSERT OR REPLACE INTO usage_event_tags (event_id, dim_key, dim_value) VALUES (?, ?, ?)`,
				id, k, v); err != nil {
				return fmt.Errorf("落 usage_event_tags (%s): %w", k, err)
			}
		}
		return nil
	})
}

// UsageRow 是聚合结果。请求数与 token 之和按维度分组。
type UsageRow struct {
	Label         string // 团队名、应用名、上游名或自定义维度值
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
	return s.UsageByVKeyWithFilter(ctx, UsageFilter{Since: since, Until: until})
}

// UsageByVKeyFiltered 按应用 Key 聚合，支持按团队下钻筛选。
func (s *Store) UsageByVKeyFiltered(ctx context.Context, since, until int64, teamFilter string) ([]UsageRow, error) {
	return s.UsageByVKeyWithFilter(ctx, UsageFilter{Since: since, Until: until, Team: teamFilter})
}

func (s *Store) UsageByVKeyWithFilter(ctx context.Context, f UsageFilter) ([]UsageRow, error) {
	const labelExpr = `COALESCE(NULLIF(v.app_name, ''), NULLIF(e.vkey_name, ''), '(已删Key)')`
	return usageAggregate(ctx, s.q, `
		SELECT `+labelExpr+` AS agg_label, COUNT(*) AS requests,
			COALESCE(SUM(e.input_tokens), 0), COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			CAST(COALESCE(AVG(e.duration_ms), 0) AS INTEGER),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		LEFT JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = COALESCE(v.team_id, e.team_id)`, nil, f,
		"GROUP BY "+labelExpr+" ORDER BY requests DESC")
}

// UsageByTeam 按团队聚合。
func (s *Store) UsageByTeam(ctx context.Context, since, until int64, teamFilter string) ([]UsageRow, error) {
	return s.UsageByTeamWithFilter(ctx, UsageFilter{Since: since, Until: until, Team: teamFilter})
}

func (s *Store) UsageByTeamWithFilter(ctx context.Context, f UsageFilter) ([]UsageRow, error) {
	const labelExpr = `COALESCE(NULLIF(t.name, ''), NULLIF(e.team_name, ''), '` + UngroupedTeamLabel + `')`
	return usageAggregate(ctx, s.q, `
		SELECT `+labelExpr+` AS agg_label, COUNT(*) AS requests,
			COALESCE(SUM(e.input_tokens), 0), COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			CAST(COALESCE(AVG(e.duration_ms), 0) AS INTEGER),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		LEFT JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = COALESCE(v.team_id, e.team_id)`, nil, f,
		"GROUP BY "+labelExpr+" ORDER BY requests DESC")
}

// UsageByProvider 按上游聚合，since/until 为 Unix 毫秒（0 = 不限）。
func (s *Store) UsageByProvider(ctx context.Context, since, until int64) ([]UsageRow, error) {
	return s.UsageByProviderWithFilter(ctx, UsageFilter{Since: since, Until: until})
}

// UsageByProviderFiltered 按上游聚合，支持按团队下钻筛选。
func (s *Store) UsageByProviderFiltered(ctx context.Context, since, until int64, teamFilter string) ([]UsageRow, error) {
	return s.UsageByProviderWithFilter(ctx, UsageFilter{Since: since, Until: until, Team: teamFilter})
}

func (s *Store) UsageByProviderWithFilter(ctx context.Context, f UsageFilter) ([]UsageRow, error) {
	const labelExpr = `COALESCE(NULLIF(p.name, ''), NULLIF(e.provider_name, ''), '(未路由)')`
	return usageAggregate(ctx, s.q, `
		SELECT `+labelExpr+` AS agg_label, COUNT(*) AS requests,
			COALESCE(SUM(e.input_tokens), 0), COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			CAST(COALESCE(AVG(e.duration_ms), 0) AS INTEGER),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		LEFT JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = COALESCE(v.team_id, e.team_id)
		LEFT JOIN providers p ON p.id = e.provider_id`, nil, f,
		"GROUP BY "+labelExpr+" ORDER BY requests DESC")
}

// UsageByDimension 按指定的自定义登记维度聚合用量（未带该请求头的调用归为 "(未标记)"，
// 保证汇总总计始终与顶部 KPI 卡片严丝合缝）。
func (s *Store) UsageByDimension(ctx context.Context, dimKey string, f UsageFilter) ([]UsageRow, error) {
	key := strings.ToLower(strings.TrimSpace(dimKey))
	return usageAggregate(ctx, s.q, `
		SELECT COALESCE(tg.dim_value, '`+UntaggedDimensionLabel+`') AS agg_label, COUNT(*) AS requests,
			COALESCE(SUM(e.input_tokens), 0), COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			CAST(COALESCE(AVG(e.duration_ms), 0) AS INTEGER),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		LEFT JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = COALESCE(v.team_id, e.team_id)
		LEFT JOIN usage_event_tags tg ON tg.event_id = e.id AND tg.dim_key = ?`, []any{key}, f,
		"GROUP BY COALESCE(tg.dim_value, '"+UntaggedDimensionLabel+"') ORDER BY requests DESC")
}

// UsageByCatalogModel 按目录模型聚合用量（模型级计费维度；未归类的调用归为 "(未归类)"）。
func (s *Store) UsageByCatalogModel(ctx context.Context, f UsageFilter) ([]UsageRow, error) {
	const labelExpr = `COALESCE(NULLIF(e.catalog_slug, ''), '(未归类)')`
	return usageAggregate(ctx, s.q, `
		SELECT `+labelExpr+` AS agg_label, COUNT(*) AS requests,
			COALESCE(SUM(e.input_tokens), 0), COALESCE(SUM(e.output_tokens), 0),
			COALESCE(SUM(CASE WHEN e.status_code = 0 OR e.status_code >= 400 THEN 1 ELSE 0 END), 0),
			CAST(COALESCE(AVG(e.duration_ms), 0) AS INTEGER),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		LEFT JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = COALESCE(v.team_id, e.team_id)`, nil, f,
		"GROUP BY "+labelExpr+" ORDER BY requests DESC")
}

func appendUsageFilters(f UsageFilter) (string, []any) {
	var conds []string
	var args []any
	if f.Since > 0 {
		conds = append(conds, "e.created_at >= ?")
		args = append(args, f.Since)
	}
	if f.Until > 0 {
		conds = append(conds, "e.created_at < ?")
		args = append(args, f.Until)
	}
	switch strings.TrimSpace(f.Team) {
	case "":
	case UngroupedTeamFilter:
		conds = append(conds, "COALESCE(v.team_id, e.team_id) IS NULL AND e.team_name = ''")
	default:
		conds = append(conds, "COALESCE(NULLIF(t.name, ''), e.team_name) = ?")
		args = append(args, strings.TrimSpace(f.Team))
	}
	if dk := strings.ToLower(strings.TrimSpace(f.DimKey)); dk != "" {
		dv := strings.TrimSpace(f.DimValue)
		if dv == UntaggedDimensionLabel {
			conds = append(conds, "NOT EXISTS (SELECT 1 FROM usage_event_tags f WHERE f.event_id = e.id AND f.dim_key = ?)")
			args = append(args, dk)
		} else if dv != "" {
			conds = append(conds, "EXISTS (SELECT 1 FROM usage_event_tags f WHERE f.event_id = e.id AND f.dim_key = ? AND f.dim_value = ?)")
			args = append(args, dk, dv)
		}
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

func usageAggregate(ctx context.Context, q querier, selectHead string, headArgs []any, f UsageFilter, tail string) ([]UsageRow, error) {
	where, whereArgs := appendUsageFilters(f)
	args := make([]any, 0, len(headArgs)+len(whereArgs))
	args = append(args, headArgs...)
	args = append(args, whereArgs...)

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
	Tags         map[string]string
}

// ListUsageEvents 查询时间窗口内的用量明细（since/until 为 Unix 毫秒，0 = 不限）。
func (s *Store) ListUsageEvents(ctx context.Context, since, until int64) ([]UsageDetail, error) {
	return s.ListUsageEventsWithFilter(ctx, UsageFilter{Since: since, Until: until})
}

// ListUsageEventsFiltered 支持按团队筛选用量明细。
func (s *Store) ListUsageEventsFiltered(ctx context.Context, since, until int64, teamFilter string) ([]UsageDetail, error) {
	return s.ListUsageEventsWithFilter(ctx, UsageFilter{Since: since, Until: until, Team: teamFilter})
}

// ListUsageEventsWithFilter 支持按时间窗口、团队与自定义维度筛选用量明细，并批量回填标签。
func (s *Store) ListUsageEventsWithFilter(ctx context.Context, f UsageFilter) ([]UsageDetail, error) {
	where, args := appendUsageFilters(f)
	rows, err := s.q.QueryContext(ctx, `
		SELECT e.id, e.created_at,
			COALESCE(NULLIF(v.app_name, ''), e.vkey_name, ''),
			COALESCE(NULLIF(p.name, ''), e.provider_name, ''),
			e.model, e.endpoint, e.input_tokens, e.output_tokens,
			e.status_code, e.duration_ms, e.cost_nano, COALESCE(e.error_msg, '')
		FROM usage_events e
		LEFT JOIN vkeys v ON v.id = e.vkey_id
		LEFT JOIN teams t ON t.id = COALESCE(v.team_id, e.team_id)
		LEFT JOIN providers p ON p.id = e.provider_id`+where+`
		ORDER BY e.created_at DESC, e.id DESC`, args...)
	if err != nil {
		return nil, fmt.Errorf("列 usage_events 明细: %w", err)
	}
	var out []UsageDetail
	for rows.Next() {
		var d UsageDetail
		if err := rows.Scan(
			&d.ID, &d.CreatedAt, &d.AppName, &d.ProviderName,
			&d.Model, &d.Endpoint, &d.InputTokens, &d.OutputTokens,
			&d.StatusCode, &d.DurationMs, &d.CostNano, &d.ErrorMsg,
		); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	// MaxOpenConns(1)：必须先关闭主查询 rows 再批量回填标签。
	rows.Close()

	if len(out) == 0 {
		return out, nil
	}

	idxByID := make(map[int64]int, len(out))
	for i := range out {
		idxByID[out[i].ID] = i
	}
	const chunkSize = 400
	for start := 0; start < len(out); start += chunkSize {
		end := start + chunkSize
		if end > len(out) {
			end = len(out)
		}
		placeholders := make([]string, end-start)
		idArgs := make([]any, end-start)
		for i := start; i < end; i++ {
			placeholders[i-start] = "?"
			idArgs[i-start] = out[i].ID
		}
		tRows, err := s.q.QueryContext(ctx,
			`SELECT event_id, dim_key, dim_value FROM usage_event_tags WHERE event_id IN (`+strings.Join(placeholders, ",")+`)`,
			idArgs...)
		if err != nil {
			return nil, fmt.Errorf("批量查 usage_event_tags: %w", err)
		}
		for tRows.Next() {
			var eid int64
			var k, v string
			if err := tRows.Scan(&eid, &k, &v); err != nil {
				tRows.Close()
				return nil, err
			}
			if idx, ok := idxByID[eid]; ok {
				if out[idx].Tags == nil {
					out[idx].Tags = make(map[string]string)
				}
				out[idx].Tags[k] = v
			}
		}
		if err := tRows.Err(); err != nil {
			tRows.Close()
			return nil, err
		}
		tRows.Close()
	}

	return out, nil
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

// WriteUsageCSV 输出标准 11 列审计明细 CSV（无自定义维度列）。
func WriteUsageCSV(w io.Writer, rows []UsageDetail) error {
	return WriteUsageCSVWithDimensions(w, rows, nil)
}

// WriteUsageCSVWithDimensions 输出审计明细 CSV；若 dimKeys 非空，则在末尾追加 `dim_<key>` 列。
func WriteUsageCSVWithDimensions(w io.Writer, rows []UsageDetail, dimKeys []string) error {
	cw := csv.NewWriter(w)
	header := make([]string, 0, 11+len(dimKeys))
	header = append(header,
		"timestamp_utc", "app_name", "provider", "model", "endpoint",
		"input_tokens", "output_tokens", "status_code", "duration_ms", "cost_usd", "error_msg",
	)
	for _, k := range dimKeys {
		header = append(header, "dim_"+k)
	}
	if err := cw.Write(header); err != nil {
		return fmt.Errorf("写 CSV 表头: %w", err)
	}
	for _, r := range rows {
		rec := make([]string, 0, 11+len(dimKeys))
		rec = append(rec,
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
		)
		for _, k := range dimKeys {
			rec = append(rec, r.Tags[k])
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
