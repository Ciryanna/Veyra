package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestModelCatalogAdminAndTeamViews(t *testing.T) {
	ctx := context.Background()
	st := openClusterTestStore(t)

	if _, _, err := st.CreateWorkerNode(ctx, store.CreateNodeInput{ID: "node-2", Name: "二号机 · 66yun"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []store.Provider{
		{Name: "tokenplus", Kind: "openai-compat", BaseURL: "https://tp.example/v1", APIKey: "sk-tp", Region: "domestic", NodeID: store.HubNodeID, Enabled: true},
		{Name: "tokenharbor", Kind: "openai-compat", BaseURL: "https://th.example/v1", APIKey: "sk-th", Region: "overseas", NodeID: "node-2", Enabled: true},
	} {
		if _, err := st.UpsertProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"m1", "m2"} {
			if _, err := st.UpsertModel(ctx, store.ModelInput{
				Provider: p.Name, Name: name, UpstreamModel: "up/" + name,
				PriceInNano: store.USDPerMtokToNano(1), PriceOutNano: store.USDPerMtokToNano(2),
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.UpsertRoute(ctx, store.Route{
		Name: "m1-route", Kind: "openai-compat", Strategy: "priority", Description: "主备", Enabled: true,
		Targets: []store.RouteTarget{
			{ProviderName: "tokenplus", ModelName: "m1", Priority: 1, Weight: 1, Enabled: true},
			{ProviderName: "tokenharbor", ModelName: "m1", Priority: 2, Weight: 1, Enabled: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	srv := New(Options{Store: st, Log: discardLog(), AdminToken: "adm", CBThreshold: 3, CBCooldown: time.Second})
	h := srv.AdminHandler()
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("Authorization", "Bearer adm")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 条目指向不存在的路由 / 模型：400
	if rec := call("PUT", "/admin/api/catalog", map[string]any{
		"slug": "bad", "entries": []map[string]string{{"kind": "route", "ref": "nope"}},
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("未知路由应返回 400，实际 %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("PUT", "/admin/api/catalog", map[string]any{
		"slug": "bad", "entries": []map[string]string{{"kind": "direct", "ref": "tokenplus/ghost"}},
	}); rec.Code != http.StatusBadRequest {
		t.Fatalf("未登记直连模型应返回 400，实际 %d", rec.Code)
	}

	// 把路由与两个直连挂到目录模型 m1 下
	if rec := call("PUT", "/admin/api/catalog", map[string]any{
		"slug": "m1", "name": "Model One", "vendor": "Acme", "description": "测试模型",
		"entries": []map[string]string{
			{"kind": "route", "ref": "m1-route"},
			{"kind": "direct", "ref": "tokenplus/m1"},
			{"kind": "direct", "ref": "tokenharbor/m1"},
		},
	}); rec.Code != http.StatusOK {
		t.Fatalf("创建目录模型失败: %d %s", rec.Code, rec.Body.String())
	}

	// —— 超管视图：全部条目 + 内部信息 + 未归类 ——
	var admin catalogResp
	rec := call("GET", "/admin/api/catalog", nil)
	if rec.Code != 200 {
		t.Fatalf("GET catalog: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &admin); err != nil {
		t.Fatal(err)
	}
	if len(admin.Models) != 1 || admin.Models[0].Slug != "m1" || len(admin.Models[0].Entries) != 3 {
		t.Fatalf("超管视图应有 1 个模型 3 条目: %+v", admin.Models)
	}
	entries := admin.Models[0].Entries
	if entries[0].Kind != "route" || entries[0].ID != "m1-route" || len(entries[0].Targets) != 2 || !entries[0].Targets[0].Available {
		t.Fatalf("路由条目应排首位并带候选链: %+v", entries[0])
	}
	var th catalogEntryView
	for _, e := range entries {
		if e.ID == "tokenharbor/m1" {
			th = e
		}
	}
	if th.NodeID != "node-2" || th.NodeName != "二号机 · 66yun" || th.UpstreamModel != "up/m1" || th.PriceIn <= 0 {
		t.Fatalf("超管直连条目应带节点与上游模型信息: %+v", th)
	}
	if len(admin.Unassigned) != 2 || admin.Unassigned[0].ID != "tokenharbor/m2" {
		t.Fatalf("未归类应为 m2 的两个直连: %+v", admin.Unassigned)
	}

	// —— 团队视图：白名单 [m1-route] ——
	team, err := srv.buildCatalog(ctx, false, store.VKey{TeamAllowedModels: []string{"m1-route"}})
	if err != nil {
		t.Fatal(err)
	}
	if !team.Restricted || len(team.Models) != 1 || len(team.Models[0].Entries) != 1 || team.Models[0].Entries[0].ID != "m1-route" {
		t.Fatalf("团队只应看到被放行的路由条目: %+v", team.Models)
	}
	if len(team.Unassigned) != 0 {
		t.Fatalf("团队未归类里不应出现未放行条目: %+v", team.Unassigned)
	}
	if e := team.Models[0].Entries[0]; len(e.Targets) != 0 || e.NodeID != "" || e.UpstreamModel != "" {
		t.Fatalf("团队视图不得泄露路由候选链/节点/上游模型名: %+v", e)
	}

	// 白名单 tokenharbor/*：只看到该 provider 的直连（含未归类的 m2）
	team2, err := srv.buildCatalog(ctx, false, store.VKey{TeamAllowedModels: []string{"tokenharbor/*"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(team2.Models) != 1 || len(team2.Models[0].Entries) != 1 || team2.Models[0].Entries[0].ID != "tokenharbor/m1" {
		t.Fatalf("provider 通配白名单视图异常: %+v", team2.Models)
	}
	if len(team2.Unassigned) != 1 || team2.Unassigned[0].ID != "tokenharbor/m2" {
		t.Fatalf("provider 通配下未归类应含 tokenharbor/m2: %+v", team2.Unassigned)
	}

	// 无白名单（不限）：团队看到全部可用条目
	teamAll, err := srv.buildCatalog(ctx, false, store.VKey{})
	if err != nil || teamAll.Restricted || len(teamAll.Models[0].Entries) != 3 {
		t.Fatalf("不限白名单应看到全部条目: %+v err=%v", teamAll, err)
	}

	// 禁用 provider：超管标 disabled，团队隐藏
	if err := st.SetProviderEnabled(ctx, "tokenharbor", false); err != nil {
		t.Fatal(err)
	}
	admin2, _ := srv.buildCatalog(ctx, true, store.VKey{})
	for _, e := range admin2.Models[0].Entries {
		if e.ID == "tokenharbor/m1" && e.Status != catalogStatusDisabled {
			t.Fatalf("禁用 provider 后超管应标 disabled: %+v", e)
		}
	}
	team3, _ := srv.buildCatalog(ctx, false, store.VKey{})
	if len(team3.Models[0].Entries) != 2 {
		t.Fatalf("禁用 provider 后团队应隐藏其条目: %+v", team3.Models[0].Entries)
	}

	// 禁用目录模型：团队整体隐藏，超管仍可见
	if rec := call("PUT", "/admin/api/catalog", map[string]any{
		"slug": "m1", "name": "Model One", "enabled": false,
		"entries": []map[string]string{{"kind": "route", "ref": "m1-route"}},
	}); rec.Code != 200 {
		t.Fatalf("更新目录模型失败: %d", rec.Code)
	}
	team4, _ := srv.buildCatalog(ctx, false, store.VKey{})
	if len(team4.Models) != 0 {
		t.Fatalf("禁用的目录模型团队不可见: %+v", team4.Models)
	}
	admin3, _ := srv.buildCatalog(ctx, true, store.VKey{})
	if len(admin3.Models) != 1 || admin3.Models[0].Enabled {
		t.Fatalf("禁用的目录模型超管仍应可见: %+v", admin3.Models)
	}

	// 删除：未知 404，已知 200 且条目回到未归类
	if rec := call("DELETE", "/admin/api/catalog?slug=ghost", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("删除不存在的目录模型应返回 404，实际 %d", rec.Code)
	}
	if rec := call("DELETE", "/admin/api/catalog?slug=m1", nil); rec.Code != 200 {
		t.Fatalf("删除目录模型失败: %d", rec.Code)
	}
	admin4, _ := srv.buildCatalog(ctx, true, store.VKey{})
	if len(admin4.Models) != 0 || len(admin4.Unassigned) != 5 {
		t.Fatalf("删除后 1 路由 + 4 直连应全部回到未归类: models=%d unassigned=%d", len(admin4.Models), len(admin4.Unassigned))
	}
}
