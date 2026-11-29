package store_test

import (
	"context"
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

	// 创建两个团队：alpha 与 beta
	alpha, err := st.UpsertTeam(ctx, store.Team{
		Name: "alpha", Description: "核心产品", BudgetNano: store.USDToNano(20), BudgetPeriod: "monthly",
	})
	if err != nil {
		t.Fatalf("创建 alpha 团队失败: %v", err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{
		Name: "beta", Description: "实验研究", BudgetNano: store.USDToNano(5), BudgetPeriod: "daily",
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
	_, kLegacy, err := st.CreateVKey(ctx, "legacy-script")
	if err != nil {
		t.Fatalf("签发未分组 legacy-script 失败: %v", err)
	}

	// 写入用量事件
	events := []store.UsageEvent{
		{VKeyID: kAlphaProd.ID, ProviderID: p.ID, Model: "deepseek/chat", Endpoint: "chat",
			InputTokens: 1000, OutputTokens: 500, StatusCode: 200, DurationMs: 300, CostNano: store.USDToNano(1.5)},
		{VKeyID: kAlphaTest.ID, ProviderID: p.ID, Model: "deepseek/chat", Endpoint: "chat",
			InputTokens: 200, OutputTokens: 100, StatusCode: 200, DurationMs: 200, CostNano: store.USDToNano(0.5)},
		{VKeyID: kBetaProd.ID, ProviderID: p.ID, Model: "deepseek/chat", Endpoint: "chat",
			InputTokens: 500, OutputTokens: 200, StatusCode: 200, DurationMs: 250, CostNano: store.USDToNano(0.8)},
		{VKeyID: kLegacy.ID, ProviderID: p.ID, Model: "deepseek/chat", Endpoint: "chat",
			InputTokens: 100, OutputTokens: 50, StatusCode: 200, DurationMs: 100, CostNano: store.USDToNano(0.2)},
	}
	for _, ev := range events {
		if err := st.InsertUsageEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}

	// 1. 按团队聚合应出现 alpha (2 req, $2.0)、beta (1 req, $0.8)、未分组 (1 req, $0.2)
	teamRows, err := st.UsageByTeam(ctx, 0, 0, "")
	if err != nil {
		t.Fatalf("UsageByTeam 失败: %v", err)
	}
	if len(teamRows) != 3 {
		t.Fatalf("期望 3 个团队分组，实际 %+v", teamRows)
	}
	if teamRows[0].Label != "alpha" || teamRows[0].Requests != 2 || teamRows[0].CostNano != store.USDToNano(2.0) {
		t.Fatalf("alpha 团队汇总不符: %+v", teamRows[0])
	}

	// 2. 下钻筛选：只看 alpha 与只看未分组
	alphaStats, err := st.StatsSinceFiltered(ctx, 0, "alpha")
	if err != nil || alphaStats.Requests != 2 || alphaStats.CostNano != store.USDToNano(2.0) {
		t.Fatalf("alpha stats 筛选异常: %+v, err=%v", alphaStats, err)
	}
	ungroupedStats, err := st.StatsSinceFiltered(ctx, 0, store.UngroupedTeamFilter)
	if err != nil || ungroupedStats.Requests != 1 || ungroupedStats.CostNano != store.USDToNano(0.2) {
		t.Fatalf("未分组 stats 筛选异常: %+v, err=%v", ungroupedStats, err)
	}
	alphaKeys, err := st.UsageByVKeyFiltered(ctx, 0, 0, "alpha")
	if err != nil || len(alphaKeys) != 2 {
		t.Fatalf("alpha 下钻 Key 统计异常: %+v, err=%v", alphaKeys, err)
	}

	// 3. ListTeams 返回 Key 计数与当前周期已用成本
	teams, err := st.ListTeams(ctx)
	if err != nil || len(teams) != 2 {
		t.Fatalf("ListTeams 异常: %+v, err=%v", teams, err)
	}
	if teams[0].Name != "alpha" || teams[0].KeyCount != 2 || teams[0].SpentNano != store.USDToNano(2.0) {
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

	// 5. UpdateVKeyMeta 调整归属与用途
	moved, err := st.UpdateVKeyMeta(ctx, "legacy-script", "beta", "staging", "预发")
	if err != nil || moved.AppName != "beta/staging" || moved.TeamName != "beta" || moved.Purpose != "预发" {
		t.Fatalf("UpdateVKeyMeta 异常: %+v, err=%v", moved, err)
	}

	// 6. 删除团队不吊销 Key，自动转入未分组
	if err := st.DeleteTeam(ctx, "beta"); err != nil {
		t.Fatalf("DeleteTeam 失败: %v", err)
	}
	ungroupedKeys, err := st.ListVKeysByTeam(ctx, store.UngroupedTeamFilter)
	if err != nil || len(ungroupedKeys) != 2 {
		t.Fatalf("删除 beta 后其 2 把 Key 应转为未分组，实际: %+v, err=%v", ungroupedKeys, err)
	}
}
