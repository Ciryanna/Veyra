package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestTeamsLifecycleAndUsageAggregation(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	p, err := st.UpsertProvider(ctx, store.Provider{
		Name: "deepseek", Kind: "openai-compat",
		BaseURL: "https://x/v1", APIKey: "sk-x", Region: "domestic", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 不允许孤立 Key（空 team 必须失败）
	if _, _, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{Label: "orphan"}); err == nil {
		t.Fatal("未指定团队签发 Key 应当报错")
	}

	// 创建两个团队：alpha 与 beta（测试四维可组合预算）
	alpha, err := st.UpsertTeam(ctx, store.Team{
		Name: "alpha", Description: "核心产品",
		Budgets: store.VKeyBudgets{
			DailyNano:   store.USDToNano(5),
			WeeklyNano:  store.USDToNano(15),
			MonthlyNano: store.USDToNano(20),
			TotalNano:   store.USDToNano(100),
		},
	})
	if err != nil {
		t.Fatalf("创建 alpha 团队失败: %v", err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{
		Name: "beta", Description: "实验研究",
		Budgets: store.VKeyBudgets{WeeklyNano: store.USDToNano(5)},
	}); err != nil {
		t.Fatalf("创建 beta 团队失败: %v", err)
	}

	// 不同团队下允许各自拥有同名 label（prod / test）
	_, kAlphaProd, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "alpha", Label: "prod", Purpose: "生产",
	})
	if err != nil {
		t.Fatalf("签发 alpha/prod 失败: %v", err)
	}
	if kAlphaProd.AppName != "alpha/prod" || kAlphaProd.TeamID != alpha.ID || kAlphaProd.Purpose != "生产" {
		t.Fatalf("alpha/prod 字段异常: %+v", kAlphaProd)
	}
	_, kAlphaTest, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "alpha", Label: "test", Purpose: "测试",
	})
	if err != nil {
		t.Fatalf("签发 alpha/test 失败: %v", err)
	}
	_, kBetaProd, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "beta", Label: "prod", Purpose: "生产",
	})
	if err != nil {
		t.Fatalf("不同团队允许同名 prod，签发 beta/prod 失败: %v", err)
	}

	// 写入用量事件
	events := []store.UsageEvent{
		{VKeyID: kAlphaProd.ID, ProviderID: p.ID, Model: "deepseek/chat", Endpoint: "chat",
			InputTokens: 1000, OutputTokens: 500, StatusCode: 200, DurationMs: 300, CostNano: store.USDToNano(1.5)},
		{VKeyID: kAlphaTest.ID, ProviderID: p.ID, Model: "deepseek/chat", Endpoint: "chat",
			InputTokens: 200, OutputTokens: 100, StatusCode: 200, DurationMs: 200, CostNano: store.USDToNano(0.5)},
		{VKeyID: kBetaProd.ID, ProviderID: p.ID, Model: "deepseek/chat", Endpoint: "chat",
			InputTokens: 500, OutputTokens: 200, StatusCode: 200, DurationMs: 250, CostNano: store.USDToNano(0.8)},
	}
	for _, ev := range events {
		if err := st.InsertUsageEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 按团队聚合应出现 alpha (2 req, $2.0)、beta (1 req, $0.8)
	teamRows, err := st.UsageByTeam(ctx, 0, 0, "")
	if err != nil {
		t.Fatalf("UsageByTeam 失败: %v", err)
	}
	if len(teamRows) != 2 {
		t.Fatalf("期望 2 个团队分组，实际 %+v", teamRows)
	}
	if teamRows[0].Label != "alpha" || teamRows[0].Requests != 2 || teamRows[0].CostNano != store.USDToNano(2.0) {
		t.Fatalf("alpha 团队汇总不符: %+v", teamRows[0])
	}

	// 2. 下钻筛选：只看 alpha
	alphaStats, err := st.StatsSinceFiltered(ctx, 0, "alpha")
	if err != nil || alphaStats.Requests != 2 || alphaStats.CostNano != store.USDToNano(2.0) {
		t.Fatalf("alpha stats 筛选异常: %+v, err=%v", alphaStats, err)
	}
	alphaKeys, err := st.UsageByVKeyFiltered(ctx, 0, 0, "alpha")
	if err != nil || len(alphaKeys) != 2 {
		t.Fatalf("alpha 下钻 Key 统计异常: %+v, err=%v", alphaKeys, err)
	}

	// 3. ListTeams 返回 Key 计数与当前四维周期已用成本
	teams, err := st.ListTeams(ctx)
	if err != nil || len(teams) != 2 {
		t.Fatalf("ListTeams 异常: %+v, err=%v", teams, err)
	}
	if teams[0].Name != "alpha" || teams[0].KeyCount != 2 ||
		teams[0].Spent.DailyNano != store.USDToNano(2.0) ||
		teams[0].Spent.MonthlyNano != store.USDToNano(2.0) ||
		teams[0].Spent.TotalNano != store.USDToNano(2.0) {
		t.Fatalf("alpha 团队统计不符: %+v", teams[0])
	}

	// 4. 重命名团队同步更新 Key 规范名
	if _, err := st.RenameTeam(ctx, "alpha", "core"); err != nil {
		t.Fatalf("RenameTeam 失败: %v", err)
	}
	coreKeys, err := st.ListVKeysByTeam(ctx, "core")
	if err != nil || len(coreKeys) != 2 || coreKeys[0].AppName != "core/prod" {
		t.Fatalf("重命名后 core 下 Key 异常: %+v, err=%v", coreKeys, err)
	}

	// 5. UpdateVKeyMeta 不能移入未分组，但可以跨团队迁移
	if _, err := st.UpdateVKeyMeta(ctx, "beta/prod", "", "prod", "生产"); err == nil {
		t.Fatal("UpdateVKeyMeta 空 team 应当报错")
	}
	moved, err := st.UpdateVKeyMeta(ctx, "beta/prod", "core", "staging", "预发")
	if err != nil || moved.AppName != "core/staging" || moved.TeamName != "core" || moved.Purpose != "预发" {
		t.Fatalf("UpdateVKeyMeta 迁移异常: %+v, err=%v", moved, err)
	}

	// 6. 团队下仍有 Key 时拒绝删除（ErrTeamHasKeys）；无 Key 的团队可正常删除
	if err := st.DeleteTeam(ctx, "core"); !errors.Is(err, store.ErrTeamHasKeys) {
		t.Fatalf("删除含 Key 的 core 团队应返回 ErrTeamHasKeys，实际 %v", err)
	}
	if err := st.DeleteTeam(ctx, "beta"); err != nil {
		t.Fatalf("删除已无 Key 的 beta 团队应成功，实际 %v", err)
	}
}
