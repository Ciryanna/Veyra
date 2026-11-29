package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestClusterNodesLifecycleAndSnapshot(t *testing.T) {
	st := openTestStore(t)
	if err := st.SetCryptoKey("0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatalf("SetCryptoKey 失败: %v", err)
	}
	ctx := context.Background()

	// 1. 默认存在一号机主机 node-1，且不可删除/停用
	hub, err := st.GetNode(ctx, store.HubNodeID)
	if err != nil {
		t.Fatalf("读取主机节点失败: %v", err)
	}
	if !hub.IsHub || !hub.Enabled || !hub.IngressEnabled || hub.Status != "hub" {
		t.Fatalf("主机初始属性异常: %+v", hub)
	}
	if err := st.DeleteNode(ctx, store.HubNodeID); !errors.Is(err, store.ErrHubImmutable) {
		t.Fatalf("删除主机应返回 ErrHubImmutable，实际 %v", err)
	}
	hubDisabled := hub
	hubDisabled.Enabled = false
	if _, err := st.UpdateNode(ctx, hubDisabled); !errors.Is(err, store.ErrHubImmutable) {
		t.Fatalf("停用主机应返回 ErrHubImmutable，实际 %v", err)
	}

	// 2. 创建副机 node-2，验证 vn-... 令牌检索与停用自动轮换 RelaySecret
	secBefore, err := st.EnsureRelaySecret(ctx)
	if err != nil || secBefore == "" {
		t.Fatalf("EnsureRelaySecret 失败: %v", err)
	}
	tok1, w2, err := st.CreateWorkerNode(ctx, store.CreateNodeInput{
		ID:             "node-2",
		Name:           "二号机 · 海外出口",
		Description:    "Tokyo Tailscale",
		InternalURL:    "http://100.64.0.2:9090/",
		PublicURL:      "https://edge2.example.com",
		IngressEnabled: true,
	})
	if err != nil {
		t.Fatalf("CreateWorkerNode 失败: %v", err)
	}
	if w2.InternalURL != "http://100.64.0.2:9090" || !w2.IngressEnabled || w2.IsHub {
		t.Fatalf("副机属性异常: %+v", w2)
	}
	if _, err := st.FindNodeByTokenHash(ctx, store.HashNodeToken(tok1)); err != nil {
		t.Fatalf("新创建的副机令牌应可通过哈希校验: %v", err)
	}

	// 停用后令牌不可再鉴权，且 RelaySecret 轮换
	w2.Enabled = false
	if _, err := st.UpdateNode(ctx, w2); err != nil {
		t.Fatalf("停用副机失败: %v", err)
	}
	if _, err := st.FindNodeByTokenHash(ctx, store.HashNodeToken(tok1)); !errors.Is(err, store.ErrNodeNotFound) {
		t.Fatalf("停用后的副机令牌不应通过校验，实际 %v", err)
	}
	secAfterDisable, err := st.EnsureRelaySecret(ctx)
	if err != nil || secAfterDisable == secBefore {
		t.Fatalf("停用节点未轮换 RelaySecret: before=%q after=%q err=%v", secBefore, secAfterDisable, err)
	}

	// 重新启用并轮换令牌：旧令牌失效，新令牌生效
	w2.Enabled = true
	if _, err := st.UpdateNode(ctx, w2); err != nil {
		t.Fatalf("启用副机失败: %v", err)
	}
	tok2, _, err := st.RotateNodeToken(ctx, "node-2")
	if err != nil {
		t.Fatalf("RotateNodeToken 失败: %v", err)
	}
	if tok2 == tok1 {
		t.Fatal("轮换后的节点令牌不应与旧令牌相同")
	}
	if _, err := st.FindNodeByTokenHash(ctx, store.HashNodeToken(tok1)); !errors.Is(err, store.ErrNodeNotFound) {
		t.Fatalf("旧令牌轮换后仍有效: %v", err)
	}
	if _, err := st.FindNodeByTokenHash(ctx, store.HashNodeToken(tok2)); err != nil {
		t.Fatalf("新令牌未生效: %v", err)
	}

	// 3. 绑定 Provider 到 node-2 时阻止删除节点；迁移走后允许删除
	p2, err := st.UpsertProvider(ctx, store.Provider{
		Name: "openai-jp", Kind: "openai-compat", BaseURL: "https://api.openai.com/v1",
		APIKey: "sk-secret-jp", Region: "overseas", NodeID: "node-2", Enabled: true,
	})
	if err != nil {
		t.Fatalf("挂载 Provider 到 node-2 失败: %v", err)
	}
	if err := st.DeleteNode(ctx, "node-2"); !errors.Is(err, store.ErrNodeHasProviders) {
		t.Fatalf("仍有 Provider 挂载时删除节点应返回 ErrNodeHasProviders，实际 %v", err)
	}

	// 4. 构建 ClusterSnapshot，核对解密后的上游密钥、团队预算与路由候选 NodeID
	if _, err := st.UpsertModel(ctx, store.ModelInput{
		Provider: p2.Name, Name: "gpt-4o", UpstreamModel: "gpt-4o",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertRoute(ctx, store.Route{
		Name: "global-gpt", Kind: "openai-compat", Strategy: "priority", Enabled: true,
		Targets: []store.RouteTarget{{ProviderName: p2.Name, ModelName: "gpt-4o", Priority: 1, Weight: 1, Enabled: true}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{
		Name: "team-a", AllowedModels: []string{"global-gpt"},
		Budgets: store.VKeyBudgets{DailyNano: store.USDToNano(3)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "team-a", Label: "edge",
	}); err != nil {
		t.Fatal(err)
	}

	snap, err := st.BuildClusterSnapshot(ctx, "node-2")
	if err != nil {
		t.Fatalf("BuildClusterSnapshot 失败: %v", err)
	}
	if snap.SelfNode.ID != "node-2" || snap.RelaySecret == "" {
		t.Fatalf("快照 SelfNode/RelaySecret 异常: %+v", snap.SelfNode)
	}
	if len(snap.Providers) != 1 || snap.Providers[0].APIKey != "sk-secret-jp" || snap.Providers[0].NodeID != "node-2" {
		t.Fatalf("快照应下发明文解密后的 Provider 密钥与 NodeID: %+v", snap.Providers)
	}
	if len(snap.VKeys) != 1 || snap.VKeys[0].TeamBudgets.DailyNano != store.USDToNano(3) || len(snap.VKeys[0].TeamAllowedModels) != 1 {
		t.Fatalf("快照 VKey 应带完整团队预算与白名单: %+v", snap.VKeys)
	}
	if len(snap.Routes) != 1 || len(snap.RouteCandidates[snap.Routes[0].ID]) != 1 || snap.RouteCandidates[snap.Routes[0].ID][0].Provider.NodeID != "node-2" {
		t.Fatalf("快照 RouteCandidates 缺失 NodeID: %+v", snap.RouteCandidates)
	}

	// 将 Provider 迁回主机后再删除 node-2
	p2.NodeID = store.HubNodeID
	if _, err := st.UpsertProvider(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteNode(ctx, "node-2"); err != nil {
		t.Fatalf("迁移 Provider 后删除 node-2 失败: %v", err)
	}
}
