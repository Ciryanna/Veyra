package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestDeleteVKeyAndProviderPreservesUsageAndTeamBudgets(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	p, err := st.UpsertProvider(ctx, store.Provider{
		Name: "temp-prov", Kind: "openai-compat",
		BaseURL: "https://api.example.com/v1", APIKey: "sk-temp",
		Region: "domestic", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertModel(ctx, store.ModelInput{
		Provider: p.Name, Name: "m1", UpstreamModel: "m1",
	}); err != nil {
		t.Fatal(err)
	}

	team, err := st.UpsertTeam(ctx, store.Team{
		Name:        "billing-team",
		Description: "keep team spend after key deletion",
		Budgets:     store.VKeyBudgets{MonthlyNano: store.USDToNano(10)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertDimension(ctx, store.UsageDimension{Key: "env", Label: "环境", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	_, vk, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "billing-team", Label: "ephemeral",
	})
	if err != nil {
		t.Fatal(err)
	}

	evCost := store.USDToNano(1.25)
	if err := st.InsertUsageEvent(ctx, store.UsageEvent{
		VKeyID:       vk.ID,
		ProviderID:   p.ID,
		Model:        "temp-prov/m1",
		Endpoint:     "chat",
		InputTokens:  100,
		OutputTokens: 50,
		StatusCode:   200,
		DurationMs:   250,
		CostNano:     evCost,
		Tags:         map[string]string{"env": "prod"},
	}); err != nil {
		t.Fatalf("InsertUsageEvent: %v", err)
	}

	// 删除已有用量和 tag 的 vkey 及 provider，不能再被外键阻止
	if err := st.DeleteVKey(ctx, vk.AppName); err != nil {
		t.Fatalf("删除已有用量的 vkey 失败: %v", err)
	}
	if err := st.DeleteProvider(ctx, p.Name); err != nil {
		t.Fatalf("删除已有用量的 provider 失败: %v", err)
	}

	// 验证总览、团队/Key/Provider 聚合、维度聚合、明细导出、团队四维预算及集群快照均保留账单且正常查询
	stats, err := st.StatsWithFilter(ctx, store.UsageFilter{Team: "billing-team"})
	if err != nil || stats.Requests != 1 || stats.CostNano != evCost {
		t.Fatalf("删 Key 后 StatsWithFilter 异常: %+v err=%v", stats, err)
	}
	byKey, err := st.UsageByVKeyWithFilter(ctx, store.UsageFilter{Team: "billing-team"})
	if err != nil || len(byKey) != 1 || byKey[0].Label != "billing-team/ephemeral" || byKey[0].CostNano != evCost {
		t.Fatalf("删 Key 后 UsageByVKey 应保留历史标识与成本: %+v err=%v", byKey, err)
	}
	byTeam, err := st.UsageByTeamWithFilter(ctx, store.UsageFilter{})
	if err != nil || len(byTeam) != 1 || byTeam[0].Label != "billing-team" {
		t.Fatalf("删 Key 后 UsageByTeam 异常: %+v err=%v", byTeam, err)
	}
	byProv, err := st.UsageByProviderWithFilter(ctx, store.UsageFilter{Team: "billing-team"})
	if err != nil || len(byProv) != 1 || byProv[0].Label != "temp-prov" {
		t.Fatalf("删 Provider 后 UsageByProvider 应保留历史标识: %+v err=%v", byProv, err)
	}
	byDim, err := st.UsageByDimension(ctx, "env", store.UsageFilter{Team: "billing-team"})
	if err != nil || len(byDim) != 1 || byDim[0].Label != "prod" {
		t.Fatalf("删 Key 后 UsageByDimension 异常: %+v err=%v", byDim, err)
	}
	details, err := st.ListUsageEventsWithFilter(ctx, store.UsageFilter{Team: "billing-team"})
	if err != nil || len(details) != 1 || details[0].AppName != "billing-team/ephemeral" || details[0].ProviderName != "temp-prov" {
		t.Fatalf("删 Key/Provider 后 ListUsageEvents 异常: %+v err=%v", details, err)
	}
	teamSpent, err := st.TeamCostSince(ctx, team.ID, 0)
	if err != nil || teamSpent != evCost {
		t.Fatalf("删 Key 后 TeamCostSince 应保留团队已用预算: got=%d want=%d err=%v", teamSpent, evCost, err)
	}
	budgets, err := st.TeamSpentBudgets(ctx, team.ID, time.Now())
	if err != nil || budgets.MonthlyNano != evCost || budgets.TotalNano != evCost {
		t.Fatalf("删 Key 后 TeamSpentBudgets 异常: %+v err=%v", budgets, err)
	}
	snap, err := st.BuildClusterSnapshot(ctx, store.HubNodeID)
	if err != nil || snap.TeamSpent[team.ID].MonthlyNano != evCost {
		t.Fatalf("BuildClusterSnapshot 含已删 Key 用量时失败: err=%v spent=%+v", err, snap.TeamSpent)
	}

	// 删除测试团队同样应成功并保持历史账单可读
	if err := st.DeleteTeam(ctx, "billing-team"); err != nil {
		t.Fatalf("删 Key 后删除空团队失败: %v", err)
	}
	afterDelStats, err := st.StatsWithFilter(ctx, store.UsageFilter{Team: "billing-team"})
	if err != nil || afterDelStats.Requests != 1 || afterDelStats.CostNano != evCost {
		t.Fatalf("删团队后账单快照应仍可读: %+v err=%v", afterDelStats, err)
	}
}
