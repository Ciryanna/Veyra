package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// UngroupedTeamFilter 用于查询参数筛选“未分组”（team_id IS NULL）的 Key 与用量。
	UngroupedTeamFilter = "__ungrouped__"
	// UngroupedTeamLabel 是无团队 Key 在按团队聚合时的展示名。
	UngroupedTeamLabel = "未分组"
)

var (
	ErrTeamNotFound = errors.New("团队不存在")
	ErrTeamHasKeys  = errors.New("团队下仍有虚拟 Key，请先迁移或删除后再删除团队")
)

// Team 表示一个业务团队或应用组，旗下可签发多把不同用途（如 prod/test/dev）的虚拟 Key，
// 并支持与单 Key 一致的四维可组合共享预算（每日/每周/每月/累计同时生效）与允许访问的路由/模型范围。
type Team struct {
	ID             int64
	Name           string
	Description    string
	Budgets        VKeyBudgets // 团队共享四维预算上限（每日/每周/每月/累计，nanoUSD；0 = 该维度不限）
	Spent          VKeyBudgets // 当前各周期已用成本（ListTeams / TeamSpentBudgets 填充）
	AllowedModels  []string    // 允许访问的路由名、provider/model 或 provider/*；空 = 不限
	KeyCount       int64       // 旗下虚拟 Key 总数（ListTeams 填充）
	ActiveKeyCount int64       // 旗下启用中的虚拟 Key 数量
	CreatedAt      int64
	UpdatedAt      int64
}

// NormalizeAllowedModels 去重、清理团队允许访问的路由/模型规则。
func NormalizeAllowedModels(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(list))
	out := make([]string, 0, len(list))
	for _, item := range list {
		s := strings.TrimSpace(item)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func marshalAllowedModels(list []string) string {
	norm := NormalizeAllowedModels(list)
	if len(norm) == 0 {
		return ""
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return ""
	}
	return string(b)
}

func parseAllowedModels(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var list []string
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil
	}
	return NormalizeAllowedModels(list)
}

func validateTeamName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("团队名不能为空")
	}
	if strings.Contains(name, "/") {
		return "", fmt.Errorf("团队名不能包含斜杠 '/'")
	}
	if name == UngroupedTeamFilter || name == UngroupedTeamLabel {
		return "", fmt.Errorf("团队名 %q 为系统保留名", name)
	}
	return name, nil
}

// UpsertTeam 创建或更新团队（按 name 幂等更新备注、四维共享预算与模型访问范围）。
func (s *Store) UpsertTeam(ctx context.Context, t Team) (Team, error) {
	name, err := validateTeamName(t.Name)
	if err != nil {
		return Team{}, err
	}
	if err := t.Budgets.Validate(); err != nil {
		return Team{}, fmt.Errorf("团队%w", err)
	}
	now := time.Now().UnixMilli()
	t.Name = name
	t.Description = strings.TrimSpace(t.Description)
	t.AllowedModels = NormalizeAllowedModels(t.AllowedModels)
	allowedJSON := marshalAllowedModels(t.AllowedModels)
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now

	err = s.q.QueryRowContext(ctx, `
		INSERT INTO teams (
			name, description,
			budget_daily_nano, budget_weekly_nano, budget_monthly_nano, budget_total_nano,
			allowed_models, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			description = excluded.description,
			budget_daily_nano = excluded.budget_daily_nano,
			budget_weekly_nano = excluded.budget_weekly_nano,
			budget_monthly_nano = excluded.budget_monthly_nano,
			budget_total_nano = excluded.budget_total_nano,
			allowed_models = excluded.allowed_models,
			updated_at = excluded.updated_at
		RETURNING id, created_at, updated_at`,
		t.Name, t.Description,
		t.Budgets.DailyNano, t.Budgets.WeeklyNano, t.Budgets.MonthlyNano, t.Budgets.TotalNano,
		allowedJSON, t.CreatedAt, t.UpdatedAt,
	).Scan(&t.ID, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return Team{}, fmt.Errorf("upsert team %s: %w", t.Name, err)
	}
	return t, nil
}

// RenameTeam 重命名团队，并同步更新旗下虚拟 Key 的规范 app_name（newName/label）。
func (s *Store) RenameTeam(ctx context.Context, oldName, newName string) (Team, error) {
	oldName = strings.TrimSpace(oldName)
	validNew, err := validateTeamName(newName)
	if err != nil {
		return Team{}, err
	}
	var out Team
	err = s.WithinTx(ctx, func(tx *Store) error {
		t, gerr := tx.GetTeamByName(ctx, oldName)
		if gerr != nil {
			return gerr
		}
		if t.Name == validNew {
			out = t
			return nil
		}
		now := time.Now().UnixMilli()
		if _, uerr := tx.q.ExecContext(ctx,
			`UPDATE teams SET name = ?, updated_at = ? WHERE id = ?`,
			validNew, now, t.ID); uerr != nil {
			return fmt.Errorf("重命名团队 %s -> %s: %w", oldName, validNew, uerr)
		}
		type kv struct {
			id      int64
			appName string
			label   string
		}
		rows, qerr := tx.q.QueryContext(ctx,
			`SELECT id, app_name, label FROM vkeys WHERE team_id = ?`, t.ID)
		if qerr != nil {
			return fmt.Errorf("查团队下 vkeys: %w", qerr)
		}
		var items []kv
		for rows.Next() {
			var it kv
			if serr := rows.Scan(&it.id, &it.appName, &it.label); serr != nil {
				rows.Close()
				return serr
			}
			items = append(items, it)
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return rerr
		}
		rows.Close()

		for _, it := range items {
			lbl := strings.TrimSpace(it.label)
			if lbl == "" {
				lbl = strings.TrimPrefix(it.appName, oldName+"/")
			}
			newApp := validNew + "/" + lbl
			if _, eerr := tx.q.ExecContext(ctx,
				`UPDATE vkeys SET app_name = ?, label = ? WHERE id = ?`,
				newApp, lbl, it.id); eerr != nil {
				return fmt.Errorf("同步 vkey %s 团队前缀: %w", it.appName, eerr)
			}
		}
		t.Name = validNew
		t.UpdatedAt = now
		out = t
		return nil
	})
	return out, err
}

// GetTeamByName 按名称查询团队。
func (s *Store) GetTeamByName(ctx context.Context, name string) (Team, error) {
	var t Team
	var allowedRaw string
	err := s.q.QueryRowContext(ctx, `
		SELECT id, name, description,
			budget_daily_nano, budget_weekly_nano, budget_monthly_nano, budget_total_nano,
			allowed_models, created_at, updated_at
		FROM teams WHERE name = ?`, strings.TrimSpace(name),
	).Scan(&t.ID, &t.Name, &t.Description,
		&t.Budgets.DailyNano, &t.Budgets.WeeklyNano, &t.Budgets.MonthlyNano, &t.Budgets.TotalNano,
		&allowedRaw, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Team{}, ErrTeamNotFound
	}
	if err != nil {
		return Team{}, fmt.Errorf("查 team %s: %w", name, err)
	}
	t.AllowedModels = parseAllowedModels(allowedRaw)
	return t, nil
}

// GetTeamByID 按主键 ID 查询团队。
func (s *Store) GetTeamByID(ctx context.Context, id int64) (Team, error) {
	var t Team
	var allowedRaw string
	err := s.q.QueryRowContext(ctx, `
		SELECT id, name, description,
			budget_daily_nano, budget_weekly_nano, budget_monthly_nano, budget_total_nano,
			allowed_models, created_at, updated_at
		FROM teams WHERE id = ?`, id,
	).Scan(&t.ID, &t.Name, &t.Description,
		&t.Budgets.DailyNano, &t.Budgets.WeeklyNano, &t.Budgets.MonthlyNano, &t.Budgets.TotalNano,
		&allowedRaw, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Team{}, ErrTeamNotFound
	}
	if err != nil {
		return Team{}, fmt.Errorf("查 team #%d: %w", id, err)
	}
	t.AllowedModels = parseAllowedModels(allowedRaw)
	return t, nil
}

// ListTeams 列出所有团队，附带旗下 Key 计数与当前四维周期已用成本。
func (s *Store) ListTeams(ctx context.Context) ([]Team, error) {
	rows, err := s.q.QueryContext(ctx, `
		SELECT t.id, t.name, t.description,
			t.budget_daily_nano, t.budget_weekly_nano, t.budget_monthly_nano, t.budget_total_nano,
			t.allowed_models,
			t.created_at, t.updated_at,
			COUNT(v.id) AS key_count,
			COALESCE(SUM(CASE WHEN v.enabled = 1 THEN 1 ELSE 0 END), 0) AS active_key_count
		FROM teams t
		LEFT JOIN vkeys v ON v.team_id = t.id
		GROUP BY t.id
		ORDER BY t.name`)
	if err != nil {
		return nil, fmt.Errorf("列 teams: %w", err)
	}
	var out []Team
	for rows.Next() {
		var t Team
		var allowedRaw string
		if err := rows.Scan(
			&t.ID, &t.Name, &t.Description,
			&t.Budgets.DailyNano, &t.Budgets.WeeklyNano, &t.Budgets.MonthlyNano, &t.Budgets.TotalNano,
			&allowedRaw,
			&t.CreatedAt, &t.UpdatedAt, &t.KeyCount, &t.ActiveKeyCount,
		); err != nil {
			rows.Close()
			return nil, err
		}
		t.AllowedModels = parseAllowedModels(allowedRaw)
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	// 在 rows 关闭后一次聚合每团队的四维周期已用成本（MaxOpenConns=1 下避免连接嵌套占用）。
	now := time.Now()
	for i := range out {
		spent, err := s.TeamSpentBudgets(ctx, out[i].ID, now)
		if err != nil {
			return nil, err
		}
		out[i].Spent = spent
	}
	return out, nil
}

// DeleteTeam 删除团队。为杜绝孤立 Key，若团队下仍有虚拟 Key 则拒绝删除（ErrTeamHasKeys）。
func (s *Store) DeleteTeam(ctx context.Context, name string) error {
	return s.WithinTx(ctx, func(tx *Store) error {
		t, err := tx.GetTeamByName(ctx, name)
		if err != nil {
			return err
		}
		var keyCount int64
		if err := tx.q.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM vkeys WHERE team_id = ?`, t.ID,
		).Scan(&keyCount); err != nil {
			return fmt.Errorf("统计 team %s 下 vkeys: %w", name, err)
		}
		if keyCount > 0 {
			return fmt.Errorf("%w（当前 %d 把）", ErrTeamHasKeys, keyCount)
		}
		res, err := tx.q.ExecContext(ctx, `DELETE FROM teams WHERE id = ?`, t.ID)
		if err != nil {
			return fmt.Errorf("删 team %s: %w", name, err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrTeamNotFound
		}
		return nil
	})
}

// TeamCostSince 查询指定团队下全部虚拟 Key 自 since（Unix 毫秒，0=全量）以来的累计成本（nanoUSD）。
func (s *Store) TeamCostSince(ctx context.Context, teamID, since int64) (int64, error) {
	var total int64
	var err error
	if since > 0 {
		err = s.q.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(e.cost_nano), 0)
			FROM usage_events e
			LEFT JOIN vkeys v ON v.id = e.vkey_id
			WHERE COALESCE(v.team_id, e.team_id) = ? AND e.created_at >= ?`,
			teamID, since,
		).Scan(&total)
	} else {
		err = s.q.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(e.cost_nano), 0)
			FROM usage_events e
			LEFT JOIN vkeys v ON v.id = e.vkey_id
			WHERE COALESCE(v.team_id, e.team_id) = ?`,
			teamID,
		).Scan(&total)
	}
	if err != nil {
		return 0, fmt.Errorf("查 team 累计成本: %w", err)
	}
	return total, nil
}

// TeamSpentBudgets 单次 SQL 聚合查询指定团队在每日/每周/每月/累计四个窗口内的已用成本（nanoUSD）。
func (s *Store) TeamSpentBudgets(ctx context.Context, teamID int64, now time.Time) (VKeyBudgets, error) {
	dayStart := BudgetPeriodStart("daily", now)
	weekStart := BudgetPeriodStart("weekly", now)
	monthStart := BudgetPeriodStart("monthly", now)
	var b VKeyBudgets
	err := s.q.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN e.created_at >= ? THEN e.cost_nano ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN e.created_at >= ? THEN e.cost_nano ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN e.created_at >= ? THEN e.cost_nano ELSE 0 END), 0),
			COALESCE(SUM(e.cost_nano), 0)
		FROM usage_events e
		LEFT JOIN vkeys v ON v.id = e.vkey_id
		WHERE COALESCE(v.team_id, e.team_id) = ?`,
		dayStart, weekStart, monthStart, teamID,
	).Scan(&b.DailyNano, &b.WeeklyNano, &b.MonthlyNano, &b.TotalNano)
	if err != nil {
		return VKeyBudgets{}, fmt.Errorf("查 team 四维成本: %w", err)
	}
	return b, nil
}
