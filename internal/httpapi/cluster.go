package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

const (
	relayTokenHeader         = "X-Veyra-Relay-Token"
	relayMethodHeader        = "X-Veyra-Relay-Method"
	relayURLHeader           = "X-Veyra-Relay-URL"
	relayHeadersHeader       = "X-Veyra-Relay-Headers"
	relayUpstreamErrorHeader = "X-Veyra-Relay-Upstream-Error"
	relayNodeHeader          = "X-Veyra-Relay-Target-Node"
)

// nodeBreakerKey 为节点级熔断器键名，避免 Tailscale 节点失联时同节点上所有 Provider 依次撞墙。
func nodeBreakerKey(nodeID string) string {
	return "node:" + nodeID
}

// clusterRoutes 在主机（内网面及单口兼容面）注册集群内部端点：
//   - GET  /internal/ping              — 节点探活（支持 X-Veyra-Relay-Token 或副机 Bearer vn-...）
//   - POST /internal/relay             — 跨节点 Mesh 流式出站中继
//   - GET  /internal/cluster/snapshot  — 副机心跳并拉取最新只读内存快照
//   - POST /internal/cluster/usage     — 副机异步批量回传用量事件与 last_used_at
func (s *Server) clusterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /internal/ping", s.handleInternalPing)
	mux.HandleFunc("POST /internal/relay", s.handleInternalRelay)
	if s.st != nil {
		mux.HandleFunc("GET /internal/cluster/snapshot", s.handleClusterSnapshot)
		mux.HandleFunc("POST /internal/cluster/usage", s.handleClusterUsage)
	}
}

func (s *Server) workerAuth(r *http.Request) (store.ClusterNode, bool) {
	if s.st == nil {
		return store.ClusterNode{}, false
	}
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, prefix) {
		return store.ClusterNode{}, false
	}
	tok := strings.TrimSpace(strings.TrimPrefix(h, prefix))
	if tok == "" {
		return store.ClusterNode{}, false
	}
	n, err := s.st.FindNodeByTokenHash(r.Context(), store.HashNodeToken(tok))
	if err != nil {
		return store.ClusterNode{}, false
	}
	return n, true
}

func (s *Server) validRelayToken(ctx context.Context, r *http.Request) bool {
	got := strings.TrimSpace(r.Header.Get(relayTokenHeader))
	want := strings.TrimSpace(s.data.RelaySecret(ctx))
	if want != "" && got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
		return true
	}
	// 也允许已启用的副机用自己的 vn-... 令牌调 /internal/ping
	if _, ok := s.workerAuth(r); ok && r.URL.Path == "/internal/ping" {
		return true
	}
	return false
}

func (s *Server) handleInternalPing(w http.ResponseWriter, r *http.Request) {
	if !s.validRelayToken(r.Context(), r) {
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_relay_token", "节点内部认证失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"node_id": s.selfNodeID,
		"time_ms": s.now().UnixMilli(),
	})
}

func (s *Server) handleClusterSnapshot(w http.ResponseWriter, r *http.Request) {
	node, ok := s.workerAuth(r)
	if !ok {
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_node_token", "副机令牌无效或已停用")
		return
	}
	internalURL := strings.TrimSpace(r.Header.Get("X-Veyra-Node-Internal-URL"))
	version := strings.TrimSpace(r.Header.Get("X-Veyra-Node-Version"))
	if err := s.st.RecordNodeHeartbeat(r.Context(), node.ID, internalURL, version, node.LastRTTMs, true); err != nil {
		s.log.Warn("记录副机心跳失败", "node", node.ID, "err", err)
	}
	snap, err := s.st.BuildClusterSnapshot(r.Context(), node.ID)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "snapshot_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleClusterUsage(w http.ResponseWriter, r *http.Request) {
	node, ok := s.workerAuth(r)
	if !ok {
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_node_token", "副机令牌无效或已停用")
		return
	}
	var req clusterUsageBatchReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	for _, ev := range req.Events {
		if err := s.st.InsertUsageEvent(r.Context(), ev); err != nil {
			s.log.Warn("副机用量入库失败", "node", node.ID, "vkey_id", ev.VKeyID, "err", err)
		}
	}
	for vkeyID := range req.Touches {
		_ = s.st.TouchLastUsed(r.Context(), vkeyID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accepted": len(req.Events)})
}

// handleInternalRelay 是节点间 Mesh 出站执行器：
// 本节点不解析/不重写请求体，仅按加密通道授权的目标方法、URL 与协议头向公网上游直连出站，
// 并支持将 SSE 流逐块写回调用节点（http.Flusher），避免二跳延迟与缓冲卡顿。
func (s *Server) handleInternalRelay(w http.ResponseWriter, r *http.Request) {
	if !s.validRelayToken(r.Context(), r) {
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_relay_token", "节点中继凭证无效")
		return
	}
	targetMethod := strings.TrimSpace(r.Header.Get(relayMethodHeader))
	if targetMethod == "" {
		targetMethod = http.MethodPost
	}
	targetURL := strings.TrimSpace(r.Header.Get(relayURLHeader))
	if targetURL == "" || (!strings.HasPrefix(targetURL, "http://") && !strings.HasPrefix(targetURL, "https://")) {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_relay_url", "缺少合法的 X-Veyra-Relay-URL")
		return
	}
	var headers map[string]string
	if rawH := strings.TrimSpace(r.Header.Get(relayHeadersHeader)); rawH != "" {
		if err := json.Unmarshal([]byte(rawH), &headers); err != nil {
			s.writeAPIError(w, http.StatusBadRequest, "invalid_relay_headers", err.Error())
			return
		}
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxReqBody))
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "read_body", err.Error())
		return
	}

	// 使用零重试客户端直连上游：重试控制权统一由入口节点掌握，避免多节点重试叠加放大。
	resp, err := s.relayPC.DoWithHeaders(r.Context(), targetMethod, targetURL, headers, body)
	if err != nil {
		// 显式标记为“已到达目标出口节点但真实上游不可达”，避免调用节点误将本节点拉入节点级熔断。
		w.Header().Set(relayUpstreamErrorHeader, "1")
		s.writeAPIError(w, http.StatusBadGateway, "upstream_unreachable", err.Error())
		return
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		w.Header().Set("Content-Length", cl)
	}
	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
		w.Header().Set(relayUpstreamErrorHeader, "1")
	}
	w.WriteHeader(resp.StatusCode)

	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, 16*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}

// nodeIngressGuard 挂载在节点对外业务接入端口，实时执行主机下发的「是否对外开放接入」开关。
// 注意不影响节点内网口（/internal/relay、/internal/ping 始终保持出站可用）。
func (s *Server) nodeIngressGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		self, ok := s.data.SelfNode(r.Context())
		if s.worker != nil {
			if !ok || !self.Enabled || !self.IngressEnabled {
				s.writeAPIError(w, http.StatusServiceUnavailable, "node_ingress_disabled",
					"当前节点未开启对外 API 接入（请改连主机或开启本节点接入开关）")
				return
			}
		} else if ok && !self.IngressEnabled {
			s.writeAPIError(w, http.StatusServiceUnavailable, "node_ingress_disabled",
				"当前节点未开启对外 API 接入（请改连其他已开放节点或在控制台开启主机接入开关）")
			return
		}
		next(w, r)
	}
}

// doUpstreamForTarget 统一路由本机直连与跨节点 Mesh 中继转发：
//   - targetNodeID 为空或等于本节点：直接由本节点出站（并受 provider:<name> 熔断保护）；
//   - targetNodeID 指向集群内其他节点：经节点级熔断器 node:<targetNodeID> + provider:<name> 双重保护，
//     直接通过 Tailscale 内网将请求发往目标节点的 /internal/relay 执行出站，不绕回主机！
func (s *Server) doUpstreamForTarget(
	ctx context.Context,
	targetNodeID, providerName, method, url string,
	headers map[string]string,
	body []byte,
) (*http.Response, error) {
	selfID := s.selfNodeID
	if selfID == "" {
		selfID = store.HubNodeID
	}
	targetID := strings.TrimSpace(targetNodeID)
	if targetID == "" || targetID == selfID {
		return s.doUpstreamWithHeaders(ctx, providerName, method, url, headers, body)
	}

	if err := s.cb.Allow(nodeBreakerKey(targetID)); err != nil {
		return nil, err
	}
	if err := s.cb.Allow(providerName); err != nil {
		return nil, err
	}

	node, err := s.data.GetNode(ctx, targetID)
	if err != nil {
		return nil, fmt.Errorf("出站节点 %s 不存在: %w", targetID, err)
	}
	if !node.Enabled {
		return nil, fmt.Errorf("出站节点 %s 已停用", targetID)
	}
	if strings.TrimSpace(node.InternalURL) == "" {
		return nil, fmt.Errorf("出站节点 %s 未配置 Tailscale 内网地址（internal_url）", targetID)
	}
	relaySecret := strings.TrimSpace(s.data.RelaySecret(ctx))
	if relaySecret == "" {
		return nil, fmt.Errorf("集群中继密钥尚未就绪")
	}

	hdrBytes, err := json.Marshal(headers)
	if err != nil {
		return nil, err
	}
	relayHeaders := map[string]string{
		relayTokenHeader:   relaySecret,
		relayMethodHeader:  method,
		relayURLHeader:     url,
		relayHeadersHeader: string(hdrBytes),
	}
	relayEndpoint := strings.TrimRight(node.InternalURL, "/") + "/internal/relay"

	resp, err := s.pc.DoWithHeaders(ctx, http.MethodPost, relayEndpoint, relayHeaders, body)
	if err != nil {
		// 无法到达目标节点内网端口：记入节点级熔断（不污染 provider 在其他节点的健康）
		s.cb.RecordResult(nodeBreakerKey(targetID), 0, err)
		return nil, fmt.Errorf("经节点 %s 中继失败: %w", targetID, err)
	}

	// 若目标节点自身回 502/503/504 且带 X-Veyra-Relay-Upstream-Error，说明中继隧道通畅，是真实上游故障
	if resp.Header.Get(relayUpstreamErrorHeader) == "1" {
		resp.Header.Del(relayUpstreamErrorHeader)
		s.cb.RecordResult(nodeBreakerKey(targetID), http.StatusOK, nil)
		s.cb.RecordResult(providerName, resp.StatusCode, nil)
		return resp, nil
	}
	s.cb.RecordResult(nodeBreakerKey(targetID), resp.StatusCode, nil)
	s.cb.RecordResult(providerName, resp.StatusCode, nil)
	return resp, nil
}

// ProbeNode 向指定节点发送 /internal/ping 探活并更新其在库中的状态与 RTT。
func (s *Server) ProbeNode(ctx context.Context, n store.ClusterNode) store.ClusterNode {
	if n.IsHub {
		return n
	}
	if !n.Enabled || strings.TrimSpace(n.InternalURL) == "" {
		_ = s.st.RecordNodeHeartbeat(ctx, n.ID, "", "", 0, false)
		updated, err := s.st.GetNode(ctx, n.ID)
		if err == nil {
			return updated
		}
		return n
	}

	probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, strings.TrimRight(n.InternalURL, "/")+"/internal/ping", nil)
	if err != nil {
		_ = s.st.RecordNodeHeartbeat(ctx, n.ID, "", "", 0, false)
		updated, _ := s.st.GetNode(ctx, n.ID)
		return updated
	}
	if sec, serr := s.st.EnsureRelaySecret(ctx); serr == nil && sec != "" {
		req.Header.Set(relayTokenHeader, sec)
	}
	start := time.Now()
	resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
	rttMs := time.Since(start).Milliseconds()
	if err != nil {
		_ = s.st.RecordNodeHeartbeat(ctx, n.ID, "", "", rttMs, false)
		updated, gerr := s.st.GetNode(ctx, n.ID)
		if gerr == nil {
			return updated
		}
		return n
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	online := resp.StatusCode == http.StatusOK
	if online {
		s.cb.RecordResult(nodeBreakerKey(n.ID), http.StatusOK, nil)
	}
	_ = s.st.RecordNodeHeartbeat(ctx, n.ID, "", "", rttMs, online)
	updated, gerr := s.st.GetNode(ctx, n.ID)
	if gerr == nil {
		return updated
	}
	return n
}

// ProbeAllNodes 并发探活集群内全部副机节点并写回库内状态。
func (s *Server) ProbeAllNodes(ctx context.Context) ([]store.ClusterNode, error) {
	nodes, err := s.st.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.ClusterNode, len(nodes))
	for i, n := range nodes {
		if n.IsHub {
			out[i] = n
			continue
		}
		out[i] = s.ProbeNode(ctx, n)
	}
	return out, nil
}

// StartNodeProber 在主机后台周期探活全部副机节点（默认每 15s），支撑运维面板状态与故障发现。
func (s *Server) StartNodeProber(ctx context.Context, interval time.Duration) {
	if s.st == nil {
		return
	}
	if interval <= 0 {
		interval = 15 * time.Second
	}
	if _, err := s.ProbeAllNodes(ctx); err != nil {
		s.log.Warn("初始探活副机节点失败", "err", err)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.ProbeAllNodes(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("周期探活副机节点失败", "err", err)
			}
		}
	}
}

// WorkerInternalHandler 装配副机内网端口（默认 :9090）：仅挂 /healthz、/internal/ping 与 /internal/relay，
// 绝对不暴露 /admin/*、/portal/* 与外部业务 /v1/*。
func (s *Server) WorkerInternalHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleWorkerHealthz)
	mux.HandleFunc("GET /internal/ping", s.handleInternalPing)
	mux.HandleFunc("POST /internal/relay", s.handleInternalRelay)
	return s.withLogging(s.withRecover(mux))
}

// WorkerPublicHandler 装配副机对外业务接入端口（VEYRA_LISTEN）：
// 仅挂推理接口（/v1/*、/v1beta/*）与 /healthz，并实时受主机下发的 ingress_enabled 开关控制；
// 彻底不挂载 /admin/*、/portal/*、/internal/* 与静态控制台。
func (s *Server) WorkerPublicHandler() http.Handler {
	mux := http.NewServeMux()
	infer := func(h http.HandlerFunc) http.HandlerFunc {
		return s.nodeIngressGuard(s.vkeyAuth(s.vkeyGovernance(h)))
	}
	mux.HandleFunc("POST /v1/chat/completions", infer(s.handleChat))
	mux.HandleFunc("POST /v1/messages", infer(s.handleMessages))
	mux.HandleFunc("POST /v1/responses", infer(s.handleResponses))
	mux.HandleFunc("POST /v1/systemone", infer(s.handleSystemOne))
	mux.HandleFunc("POST /v1/decisions", infer(s.handleGeminiDecisions))
	mux.HandleFunc("POST /v1beta/decisions", infer(s.handleGeminiDecisions))
	mux.HandleFunc("GET /v1/models", s.nodeIngressGuard(s.vkeyAuth(s.handleModels)))
	mux.HandleFunc("POST /v1beta/models/{rest...}", infer(s.handleGemini))
	mux.HandleFunc("GET /v1beta/models", s.nodeIngressGuard(s.vkeyAuth(s.handleGeminiModels)))
	mux.HandleFunc("GET /healthz", s.handleWorkerHealthz)
	return s.withLogging(s.withRecover(mux))
}

func (s *Server) handleWorkerHealthz(w http.ResponseWriter, r *http.Request) {
	if s.worker != nil && !s.worker.Ready() {
		http.Error(w, "syncing snapshot from hub", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}
