package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestCatalogModelPricingAndUsageAggregation(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	// 供应商 + 两个渠道的同名模型（不同单价，验证计费与渠道无关）
	for _, p := range []store.Provider{
		{Name: "prov-a", Kind: "openai-compat", BaseURL: "https://a.example/v1", APIKey: "sk-a", Region: "domestic", NodeID: store.HubNodeID, Enabled: true},
		{Name: "prov-b", Kind: "openai-compat", BaseURL: "https://b.example/v1", APIKey: "sk-b", Region: "domestic", NodeID: store.HubNodeID, Enabled: true},
	} {
		if _, err := st.UpsertProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		// 渠道价故意与模型标准价不同
		if _, err := st.UpsertModel(ctx, store.ModelInput{
			Provider: p.Name, Name: "m1", UpstreamModel: "m1",
			PriceInNano: store.USDPerMtokToNano(9), PriceOutNano: store.USDPerMtokToNano(9),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 目录模型 + 模型级标准价
	_, err := st.UpsertCatalogModel(ctx, store.CatalogModel{
		Slug: "m1", Name: "Model One", Vendor: "Acme", Enabled: true,
		PriceInNano:  store.USDPerMtokToNano(1),
		PriceOutNano: store.USDPerMtokToNano(2),
		Entries: []store.CatalogEntry{
			{Kind: "direct", Ref: "prov-a/m1"},
			{Kind: "direct", Ref: "prov-b/m1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 价格 0 不覆盖已有值（非零即更新语义）
	_, err = st.UpsertCatalogModel(ctx, store.CatalogModel{
		Slug: "m1", Name: "Model One", Enabled: true, Entries: []store.CatalogEntry{{Kind: "direct", Ref: "prov-a/m1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetCatalogModel(ctx, "m1")
	if err != nil || got.PriceInNano != store.USDPerMtokToNano(1) || got.PriceOutNano != store.USDPerMtokToNano(2) {
		t.Fatalf("模型级价格应保留: %+v err=%v", got, err)
	}

	// CostFor
	want := 100*store.USDPerMtokToNano(1) + 50*store.USDPerMtokToNano(2)
	if c := got.CostFor(100, 50); c != want {
		t.Fatalf("CostFor 异常: %d want %d", c, want)
	}

	// 按模型聚合用量：catalog_slug 快照 + cost_nano
	if _, err := st.UpsertTeam(ctx, store.Team{Name: "t1"}); err != nil {
		t.Fatal(err)
	}
	_, vk, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{TeamName: "t1", Label: "k1"})
	if err != nil {
		t.Fatal(err)
	}
	pa, err := st.GetProviderByName(ctx, "prov-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.InsertUsageEvent(ctx, store.UsageEvent{
		VKeyID: vk.ID, ProviderID: pa.ID, Model: "m1", CatalogSlug: "m1", Endpoint: "chat",
		InputTokens: 100, OutputTokens: 50, StatusCode: 200, CostNano: want, CreatedAt: time.Now().UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.UsageByCatalogModel(ctx, store.UsageFilter{})
	if err != nil || len(rows) != 1 || rows[0].Label != "m1" || rows[0].CostNano != want {
		t.Fatalf("按模型聚合异常: %+v err=%v", rows, err)
	}
}
