package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

func openClusterTestStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.SetCryptoKey("cluster-test-crypto-key-32bytes!!"); err != nil {
		t.Fatalf("set crypto key: %v", err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return st
}

func discardLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestClusterMeshRelayStreamingAndAsyncUsage(t *testing.T) {
	ctx := context.Background()
	st := openClusterTestStore(t)

	// 模拟上游 OpenAI 兼容服务：支持普通 JSON 与 SSE 流式响应，并按路径区分来自 node-3 还是 hub
	var upstreamHits atomic.Int64
	var upstreamMode atomic.Value
	upstreamMode.Store("ok")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		if upstreamMode.Load().(string) == "503" {
			http.Error(w, "upstream down", http.StatusServiceUnavailable)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if stream, _ := req["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)
			chunks := []string{
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"delta":{"content":"Hello "}}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"delta":{"content":"Mesh"}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}` + "\n\n",
				"data: [DONE]\n\n",
			}
			for _, ch := range chunks {
				_, _ = io.WriteString(w, ch)
				if fl != nil {
					fl.Flush()
				}
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, fmt.Sprintf(`{"id":"ok","model":"%s","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`, req["model"]))
	}))
	defer up.Close()

	// 创建两个副机节点 node-2 与 node-3
	tok2, node2, err := st.CreateWorkerNode(ctx, store.CreateNodeInput{
		ID: "node-2", Name: "二号机 · 美西", IngressEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	tok3, node3, err := st.CreateWorkerNode(ctx, store.CreateNodeInput{
		ID: "node-3", Name: "三号机 · 日本", IngressEnabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 启动 Hub Server，并对 Hub 的 /internal/relay 计数以验证二号机->三号机绝不绕回主机
	hubServer := New(Options{
		Store:       st,
		NodeID:      store.HubNodeID,
		Log:         discardLog(),
		AdminToken:  "admin-secret",
		CBThreshold: 2,
		CBCooldown:  30 * time.Second,
		RetryMax:    0,
	})
	var hubRelayHits atomic.Int64
	hubAdminHandler := hubServer.AdminHandler()
	hubInternalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/relay" {
			hubRelayHits.Add(1)
		}
		hubAdminHandler.ServeHTTP(w, r)
	}))
	defer hubInternalSrv.Close()
	hubPublicSrv := httptest.NewServer(hubServer.PublicHandler())
	defer hubPublicSrv.Close()

	if err := st.SyncHubInternalURL(ctx, hubInternalSrv.URL); err != nil {
		t.Fatal(err)
	}

	// 启动 Worker2 与 Worker3（零 SQLite 内存态）
	wr2 := NewWorkerRuntime("node-2", hubInternalSrv.URL, tok2, "", 10*time.Second, discardLog())
	w2 := New(Options{Worker: wr2, NodeID: "node-2", Log: discardLog(), CBThreshold: 2, CBCooldown: 30 * time.Second, RetryMax: 0})
	var w2RelayHits atomic.Int64
	w2InternalH := w2.WorkerInternalHandler()
	w2InternalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/relay" {
			w2RelayHits.Add(1)
		}
		w2InternalH.ServeHTTP(w, r)
	}))
	defer w2InternalSrv.Close()
	w2PublicSrv := httptest.NewServer(w2.WorkerPublicHandler())
	defer w2PublicSrv.Close()

	wr3 := NewWorkerRuntime("node-3", hubInternalSrv.URL, tok3, "", 10*time.Second, discardLog())
	w3 := New(Options{Worker: wr3, NodeID: "node-3", Log: discardLog(), CBThreshold: 2, CBCooldown: 30 * time.Second, RetryMax: 0})
	var w3RelayHits atomic.Int64
	w3InternalH := w3.WorkerInternalHandler()
	w3InternalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/relay" {
			w3RelayHits.Add(1)
		}
		w3InternalH.ServeHTTP(w, r)
	}))
	defer w3InternalSrv.Close()

	// 把 Worker2/Worker3 内网监听地址写入 Hub
	node2.InternalURL = w2InternalSrv.URL
	if _, err := st.UpdateNode(ctx, node2); err != nil {
		t.Fatal(err)
	}
	node3.InternalURL = w3InternalSrv.URL
	if _, err := st.UpdateNode(ctx, node3); err != nil {
		t.Fatal(err)
	}

	// 初始化供应商、模型、路由与 VKey：
	//   - prov-node3 绑定到 node-3
	//   - prov-hub   绑定到 node-1（主机）
	//   - prov-node2 绑定到 node-2
	//   - route edge-mesh: primary=prov-node3/m1, backup=prov-hub/m1
	//   - route hub-only:  primary=prov-hub/m1
	//   - route n2-only:   primary=prov-node2/m1
	for _, p := range []store.Provider{
		{Name: "prov-node3", Kind: "openai-compat", BaseURL: up.URL + "/v1", APIKey: "sk-up", Region: "overseas", NodeID: "node-3", Enabled: true},
		{Name: "prov-hub", Kind: "openai-compat", BaseURL: up.URL + "/v1", APIKey: "sk-up", Region: "domestic", NodeID: store.HubNodeID, Enabled: true},
		{Name: "prov-node2", Kind: "openai-compat", BaseURL: up.URL + "/v1", APIKey: "sk-up", Region: "overseas", NodeID: "node-2", Enabled: true},
	} {
		if _, err := st.UpsertProvider(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UpsertModel(ctx, store.ModelInput{
			Provider: p.Name, Name: "m1", UpstreamModel: "gpt-test",
			PriceInNano: store.USDPerMtokToNano(1), PriceOutNano: store.USDPerMtokToNano(2),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.UpsertRoute(ctx, store.Route{
		Name: "edge-mesh", Kind: "openai-compat", Strategy: "priority", Enabled: true,
		Targets: []store.RouteTarget{
			{ProviderName: "prov-node3", ModelName: "m1", Priority: 1, Weight: 1, Enabled: true},
			{ProviderName: "prov-hub", ModelName: "m1", Priority: 2, Weight: 1, Enabled: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertRoute(ctx, store.Route{
		Name: "hub-only", Kind: "openai-compat", Strategy: "priority", Enabled: true,
		Targets: []store.RouteTarget{
			{ProviderName: "prov-hub", ModelName: "m1", Priority: 1, Weight: 1, Enabled: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertRoute(ctx, store.Route{
		Name: "n2-only", Kind: "openai-compat", Strategy: "priority", Enabled: true,
		Targets: []store.RouteTarget{
			{ProviderName: "prov-node2", ModelName: "m1", Priority: 1, Weight: 1, Enabled: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{Name: "alpha"}); err != nil {
		t.Fatal(err)
	}
	rawVKey, _, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "alpha", Label: "mesh-client",
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := wr2.SyncOnce(ctx); err != nil {
		t.Fatalf("wr2.SyncOnce: %v", err)
	}
	if err := wr3.SyncOnce(ctx); err != nil {
		t.Fatalf("wr3.SyncOnce: %v", err)
	}

	callChat := func(baseURL, model string, stream bool) (*http.Response, []byte) {
		payload, _ := json.Marshal(map[string]any{
			"model":    model,
			"stream":   stream,
			"messages": []map[string]string{{"role": "user", "content": "hi"}},
		})
		req, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/chat/completions", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+rawVKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatalf("POST chat %s: %v", baseURL, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, body
	}

	// A. 二号机接入 -> 路由到三号机上的 prov-node3：应直连 node-3 /internal/relay，主机 /internal/relay 命中应为 0
	resp, body := callChat(w2PublicSrv.URL, "edge-mesh", false)
	if resp.StatusCode != 200 {
		t.Fatalf("W2->W3 非流式期望 200，实际 %d: %s", resp.StatusCode, body)
	}
	if w3RelayHits.Load() != 1 || hubRelayHits.Load() != 0 {
		t.Fatalf("直连 Mesh 异常: w3RelayHits=%d (want 1), hubRelayHits=%d (want 0)", w3RelayHits.Load(), hubRelayHits.Load())
	}

	// B. SSE 流式穿透验证（W2 -> W3 -> Upstream）
	resp, body = callChat(w2PublicSrv.URL, "edge-mesh", true)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Mesh") || !strings.Contains(string(body), "[DONE]") {
		t.Fatalf("W2->W3 SSE 异常 status=%d body=%s", resp.StatusCode, body)
	}
	if w3RelayHits.Load() != 2 || hubRelayHits.Load() != 0 {
		t.Fatalf("SSE 直连 Mesh 计数异常: w3=%d hub=%d", w3RelayHits.Load(), hubRelayHits.Load())
	}

	// C. 副机异步批量回传用量到主机入库
	if err := wr2.FlushUsage(ctx); err != nil {
		t.Fatalf("wr2.FlushUsage: %v", err)
	}
	stAgg, err := st.StatsWithFilter(ctx, store.UsageFilter{Team: "alpha"})
	if err != nil || stAgg.Requests != 2 {
		t.Fatalf("副机用量回传主机入库失败: %+v err=%v", stAgg, err)
	}

	// D. 二号机接入 -> 路由到一号机主机上的 prov-hub：直接由 node-2 中继到 node-1
	resp, body = callChat(w2PublicSrv.URL, "hub-only", false)
	if resp.StatusCode != 200 || hubRelayHits.Load() != 1 {
		t.Fatalf("W2->Hub 中继失败: status=%d hubRelayHits=%d body=%s", resp.StatusCode, hubRelayHits.Load(), body)
	}

	// E. 关闭 node-2 对外接入开关（ingress_enabled=false），副机业务口应返回 503，但它的内网 /internal/relay 仍可服务主机转过来的出站请求
	node2.IngressEnabled = false
	if _, err := st.UpdateNode(ctx, node2); err != nil {
		t.Fatal(err)
	}
	if err := wr2.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	resp, body = callChat(w2PublicSrv.URL, "hub-only", false)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("node-2 关停对外接入后应返回 503，实际 %d: %s", resp.StatusCode, body)
	}
	resp, body = callChat(hubPublicSrv.URL, "n2-only", false)
	if resp.StatusCode != 200 || w2RelayHits.Load() != 1 {
		t.Fatalf("node-2 关停对外接入但主机仍应能经 node-2 出站中继，status=%d w2Relay=%d body=%s", resp.StatusCode, w2RelayHits.Load(), body)
	}

	// F. 主机对外接入开关与 /internal/* 公网物理隔离检查
	for _, p := range []string{"/internal/ping", "/internal/relay", "/internal/cluster/snapshot", "/internal/cluster/usage"} {
		r, err := http.Get(hubPublicSrv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusNotFound {
			t.Fatalf("主机公网端口访问 %s 应返回 404，实际 %d", p, r.StatusCode)
		}
	}
	// 非法节点令牌/中继令牌访问内网集群端点应返回 401
	for _, tc := range []struct {
		url    string
		method string
		header string
		val    string
	}{
		{hubInternalSrv.URL + "/internal/cluster/snapshot", http.MethodGet, "Authorization", "Bearer vn-bad"},
		{hubInternalSrv.URL + "/internal/cluster/usage", http.MethodPost, "Authorization", "Bearer vn-bad"},
		{w3InternalSrv.URL + "/internal/relay", http.MethodPost, relayTokenHeader, "wrong-relay-secret"},
	} {
		req, _ := http.NewRequest(tc.method, tc.url, nil)
		req.Header.Set(tc.header, tc.val)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("非法凭证访问 %s 期望 401，实际 %d", tc.url, r.StatusCode)
		}
	}
	hubNode, _ := st.GetNode(ctx, store.HubNodeID)
	hubNode.IngressEnabled = false
	if _, err := st.UpdateNode(ctx, hubNode); err != nil {
		t.Fatal(err)
	}
	resp, _ = callChat(hubPublicSrv.URL, "hub-only", false)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("主机关停 ingress_enabled 后公网 /v1 应返回 503，实际 %d", resp.StatusCode)
	}
	// 管理端 /admin/api/nodes 不受 ingress_enabled 影响
	admReq, _ := http.NewRequest(http.MethodGet, hubInternalSrv.URL+"/admin/api/nodes", nil)
	admReq.Header.Set("Authorization", "Bearer admin-secret")
	admResp, err := http.DefaultClient.Do(admReq)
	if err != nil || admResp.StatusCode != 200 {
		t.Fatalf("主机管理口应始终可用: err=%v resp=%+v", err, admResp)
	}
	admResp.Body.Close()

	// 重新开启 node-2 对外接入用于熔断测试
	node2.IngressEnabled = true
	if _, err := st.UpdateNode(ctx, node2); err != nil {
		t.Fatal(err)
	}
	if err := wr2.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// G. 上游 503 vs 节点失联熔断隔离验证：
	//    上游返回两次 503 后，prov-node3 熔断器打开，而 node:node-3 保持 Closed（不误杀同节点其他上游）
	upstreamMode.Store("503")
	_, _ = callChat(w2PublicSrv.URL, "edge-mesh", false)
	_, _ = callChat(w2PublicSrv.URL, "edge-mesh", false)
	if w2.cb.State("prov-node3") != provider.CircuitOpen {
		t.Fatalf("连续两次上游 503 应打开 prov-node3 熔断，实际 %s", w2.cb.State("prov-node3"))
	}
	if w2.cb.State(nodeBreakerKey("node-3")) != provider.CircuitClosed {
		t.Fatalf("上游 503 不应触发 node:node-3 节点级熔断，实际 %s", w2.cb.State(nodeBreakerKey("node-3")))
	}

	// 验证节点内网失联会触发 node:node-3 熔断并在备用候选 prov-hub 上容灾成功
	upstreamMode.Store("ok")
	w2CBFresh := New(Options{Worker: wr2, NodeID: "node-2", Log: discardLog(), CBThreshold: 1, CBCooldown: 30 * time.Second, RetryMax: 0})
	w2FreshSrv := httptest.NewServer(w2CBFresh.WorkerPublicHandler())
	defer w2FreshSrv.Close()
	w3InternalSrv.Close() // 模拟三号机节点失联
	resp, body = callChat(w2FreshSrv.URL, "edge-mesh", false)
	if resp.StatusCode != 200 {
		t.Fatalf("三号机失联时同一次请求应自动故障转移到主机备用候选 prov-hub 返回 200，实际 %d: %s", resp.StatusCode, body)
	}
	if w2CBFresh.cb.State(nodeBreakerKey("node-3")) != provider.CircuitOpen {
		t.Fatalf("节点失联后 node:node-3 熔断器应为 Open，实际 %s", w2CBFresh.cb.State(nodeBreakerKey("node-3")))
	}
}
