package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

// runtimeData 抽象数据面热路径所需的只读查询与用量记账操作，
// 让主机（hubData 直连 SQLite）与副机（workerData 内存只读快照 + 异步批量回传）共享 100% 相同的协议与路由逻辑。
type runtimeData interface {
	FindVKeyByHash(ctx context.Context, keyHash string) (store.VKey, error)
	TouchLastUsed(ctx context.Context, id int64) error
	VKeyCostSince(ctx context.Context, vkeyID, since int64) (int64, error)
	TeamCostSince(ctx context.Context, teamID, since int64) (int64, error)
	GetRouteByName(ctx context.Context, name string) (store.Route, error)
	ResolveRouteCandidates(ctx context.Context, routeID int64) ([]store.ResolvedCandidate, error)
	ListEnabledRoutes(ctx context.Context) ([]store.Route, error)
	GetProviderByName(ctx context.Context, name string) (store.Provider, error)
	GetGeminiProvider(ctx context.Context) (store.Provider, error)
	GetSystemOneProvider(ctx context.Context) (store.Provider, error)
	ListProviders(ctx context.Context) ([]store.Provider, error)
	GetModel(ctx context.Context, providerName, modelName string) (store.Model, error)
	ListModels(ctx context.Context) ([]store.Model, error)
	ListCatalogModels(ctx context.Context) ([]store.CatalogModel, error)
	ListEnabledDimensionKeys(ctx context.Context) (map[string]bool, error)
	InsertUsageEvent(ctx context.Context, ev store.UsageEvent) error

	GetNode(ctx context.Context, id string) (store.ClusterNode, error)
	SelfNode(ctx context.Context) (store.ClusterNode, bool)
	RelaySecret(ctx context.Context) string
}

// hubData 主机/单机实现：直接委托 *store.Store，保持原有 SQLite 零开销路径。
type hubData struct {
	st          *store.Store
	selfNodeID  string
	relaySecret sync.Map // cache latest? No, read dynamically via EnsureRelaySecret on demand or cached safely
}

func (h *hubData) FindVKeyByHash(ctx context.Context, keyHash string) (store.VKey, error) {
	return h.st.FindVKeyByHash(ctx, keyHash)
}
func (h *hubData) TouchLastUsed(ctx context.Context, id int64) error {
	return h.st.TouchLastUsed(ctx, id)
}
func (h *hubData) VKeyCostSince(ctx context.Context, vkeyID, since int64) (int64, error) {
	return h.st.VKeyCostSince(ctx, vkeyID, since)
}
func (h *hubData) TeamCostSince(ctx context.Context, teamID, since int64) (int64, error) {
	return h.st.TeamCostSince(ctx, teamID, since)
}
func (h *hubData) GetRouteByName(ctx context.Context, name string) (store.Route, error) {
	return h.st.GetRouteByName(ctx, name)
}
func (h *hubData) ResolveRouteCandidates(ctx context.Context, routeID int64) ([]store.ResolvedCandidate, error) {
	return h.st.ResolveRouteCandidates(ctx, routeID)
}
func (h *hubData) ListEnabledRoutes(ctx context.Context) ([]store.Route, error) {
	return h.st.ListEnabledRoutes(ctx)
}
func (h *hubData) GetProviderByName(ctx context.Context, name string) (store.Provider, error) {
	return h.st.GetProviderByName(ctx, name)
}
func (h *hubData) GetGeminiProvider(ctx context.Context) (store.Provider, error) {
	return h.st.GetGeminiProvider(ctx)
}
func (h *hubData) GetSystemOneProvider(ctx context.Context) (store.Provider, error) {
	return h.st.GetSystemOneProvider(ctx)
}
func (h *hubData) ListProviders(ctx context.Context) ([]store.Provider, error) {
	return h.st.ListProviders(ctx)
}
func (h *hubData) GetModel(ctx context.Context, providerName, modelName string) (store.Model, error) {
	return h.st.GetModel(ctx, providerName, modelName)
}
func (h *hubData) ListModels(ctx context.Context) ([]store.Model, error) {
	return h.st.ListModels(ctx)
}
func (h *hubData) ListCatalogModels(ctx context.Context) ([]store.CatalogModel, error) {
	return h.st.ListCatalogModels(ctx)
}
func (h *hubData) ListEnabledDimensionKeys(ctx context.Context) (map[string]bool, error) {
	return h.st.ListEnabledDimensionKeys(ctx)
}
func (h *hubData) InsertUsageEvent(ctx context.Context, ev store.UsageEvent) error {
	return h.st.InsertUsageEvent(ctx, ev)
}
func (h *hubData) GetNode(ctx context.Context, id string) (store.ClusterNode, error) {
	return h.st.GetNode(ctx, id)
}
func (h *hubData) SelfNode(ctx context.Context) (store.ClusterNode, bool) {
	id := h.selfNodeID
	if id == "" {
		id = store.HubNodeID
	}
	n, err := h.st.GetNode(ctx, id)
	if err != nil {
		return store.ClusterNode{}, false
	}
	return n, true
}
func (h *hubData) RelaySecret(ctx context.Context) string {
	sec, err := h.st.EnsureRelaySecret(ctx)
	if err != nil {
		return ""
	}
	return sec
}

// ---- Worker 副机无库内存数据面 + 异步批量用量回传 ----

type compiledSnapshot struct {
	raw        store.ClusterSnapshot
	vkeyByHash map[string]store.VKey
	provByName map[string]store.Provider
	routeByName map[string]store.Route
	modelKey   map[string]store.Model
	nodeByID   map[string]store.ClusterNode
}

type localSpentEvent struct {
	vkeyID    int64
	teamID    int64
	costNano  int64
	createdAt int64
}

// WorkerRuntime 管理副机从主机拉取只读内存快照与异步批量回传用量的生命周期。
// 零 SQLite 依赖，全部配置与凭据仅驻留内存。
type WorkerRuntime struct {
	nodeID      string
	hubURL      string
	nodeToken   string
	internalURL string
	version     string
	interval    time.Duration
	hc          *http.Client
	log         *slog.Logger

	snap atomic.Pointer[compiledSnapshot]

	spentMu    sync.Mutex
	spentDelta []localSpentEvent

	queueMu    sync.Mutex
	usageQueue []store.UsageEvent
	touches    map[int64]int64
}

func NewWorkerRuntime(nodeID, hubURL, nodeToken, internalURL string, interval time.Duration, log *slog.Logger) *WorkerRuntime {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &WorkerRuntime{
		nodeID:      strings.TrimSpace(nodeID),
		hubURL:      strings.TrimRight(strings.TrimSpace(hubURL), "/"),
		nodeToken:   strings.TrimSpace(nodeToken),
		internalURL: strings.TrimRight(strings.TrimSpace(internalURL), "/"),
		interval:    interval,
		hc:          &http.Client{Timeout: 15 * time.Second},
		log:         log,
		touches:     make(map[int64]int64),
	}
}

// ApplySnapshot 将主机下发快照编译为 O(1) 查找索引并原子切换，同时清理早于快照生成时刻的本地增量计费，避免重复计费。
func (w *WorkerRuntime) ApplySnapshot(snap store.ClusterSnapshot) {
	c := &compiledSnapshot{
		raw:         snap,
		vkeyByHash:  make(map[string]store.VKey, len(snap.VKeys)),
		provByName:  make(map[string]store.Provider, len(snap.Providers)),
		routeByName: make(map[string]store.Route, len(snap.Routes)),
		modelKey:    make(map[string]store.Model, len(snap.Models)),
		nodeByID:    make(map[string]store.ClusterNode, len(snap.Nodes)),
	}
	for _, v := range snap.VKeys {
		c.vkeyByHash[v.KeyHash] = v
	}
	for _, p := range snap.Providers {
		c.provByName[p.Name] = p
	}
	for _, rt := range snap.Routes {
		c.routeByName[rt.Name] = rt
	}
	for _, m := range snap.Models {
		c.modelKey[m.ProviderName+"/"+m.Name] = m
	}
	for _, n := range snap.Nodes {
		c.nodeByID[n.ID] = n
	}
	w.snap.Store(c)

	w.spentMu.Lock()
	kept := w.spentDelta[:0]
	for _, ev := range w.spentDelta {
		if ev.createdAt > snap.GeneratedAt {
			kept = append(kept, ev)
		}
	}
	w.spentDelta = kept
	w.spentMu.Unlock()
}

// SyncOnce 立即向主机拉取一次最新集群快照。
func (w *WorkerRuntime) SyncOnce(ctx context.Context) error {
	u := w.hubURL + "/internal/cluster/snapshot"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+w.nodeToken)
	if w.internalURL != "" {
		req.Header.Set("X-Veyra-Node-Internal-URL", w.internalURL)
	}
	if w.version != "" {
		req.Header.Set("X-Veyra-Node-Version", w.version)
	}
	resp, err := w.hc.Do(req)
	if err != nil {
		return fmt.Errorf("请求主机快照 %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("主机返回状态 %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var snap store.ClusterSnapshot
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&snap); err != nil {
		return fmt.Errorf("解析主机快照: %w", err)
	}
	w.ApplySnapshot(snap)
	return nil
}

type clusterUsageBatchReq struct {
	Events  []store.UsageEvent `json:"events"`
	Touches map[int64]int64    `json:"touches,omitempty"`
}

// FlushUsage 立即把本地待报账队列与 last_used_at 批量刷回主机入库；失败时保留待重试。
func (w *WorkerRuntime) FlushUsage(ctx context.Context) error {
	w.queueMu.Lock()
	if len(w.usageQueue) == 0 && len(w.touches) == 0 {
		w.queueMu.Unlock()
		return nil
	}
	events := make([]store.UsageEvent, len(w.usageQueue))
	copy(events, w.usageQueue)
	w.usageQueue = nil
	touches := w.touches
	w.touches = make(map[int64]int64)
	w.queueMu.Unlock()

	payload, err := json.Marshal(clusterUsageBatchReq{Events: events, Touches: touches})
	if err != nil {
		w.requeue(events, touches)
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.hubURL+"/internal/cluster/usage", bytes.NewReader(payload))
	if err != nil {
		w.requeue(events, touches)
		return err
	}
	req.Header.Set("Authorization", "Bearer "+w.nodeToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.hc.Do(req)
	if err != nil {
		w.requeue(events, touches)
		return fmt.Errorf("回传用量到主机: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		w.requeue(events, touches)
		return fmt.Errorf("主机用量接收返回 %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (w *WorkerRuntime) requeue(events []store.UsageEvent, touches map[int64]int64) {
	w.queueMu.Lock()
	defer w.queueMu.Unlock()
	w.usageQueue = append(events, w.usageQueue...)
	// 安全上限防止极端失联下内存无限增长
	if len(w.usageQueue) > 10000 {
		w.usageQueue = w.usageQueue[len(w.usageQueue)-10000:]
	}
	for id, ts := range touches {
		if ts > w.touches[id] {
			w.touches[id] = ts
		}
	}
}

// Start 阻塞运行定期快照同步与用量批量冲刷循环，直到 ctx 取消，并在退出前最后冲刷一次待报用量。
func (w *WorkerRuntime) Start(ctx context.Context) {
	syncTicker := time.NewTicker(w.interval)
	flushTicker := time.NewTicker(2 * time.Second)
	defer syncTicker.Stop()
	defer flushTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := w.FlushUsage(fctx); err != nil {
				w.log.Warn("停机前冲刷用量队列失败", "err", err)
			}
			cancel()
			return
		case <-syncTicker.C:
			if err := w.SyncOnce(ctx); err != nil {
				w.log.Warn("从主机同步集群快照失败", "node", w.nodeID, "err", err)
			}
		case <-flushTicker.C:
			if err := w.FlushUsage(ctx); err != nil {
				w.log.Warn("异步回传用量到主机失败，将重试", "node", w.nodeID, "err", err)
			}
		}
	}
}

func (w *WorkerRuntime) Ready() bool {
	return w.snap.Load() != nil
}

func (w *WorkerRuntime) loadSnap() (*compiledSnapshot, error) {
	c := w.snap.Load()
	if c == nil {
		return nil, fmt.Errorf("副机尚未同步到主机快照")
	}
	return c, nil
}

func (w *WorkerRuntime) FindVKeyByHash(_ context.Context, keyHash string) (store.VKey, error) {
	c, err := w.loadSnap()
	if err != nil {
		return store.VKey{}, err
	}
	v, ok := c.vkeyByHash[keyHash]
	if !ok {
		return store.VKey{}, store.ErrVKeyNotFound
	}
	return v, nil
}

func (w *WorkerRuntime) TouchLastUsed(_ context.Context, id int64) error {
	now := time.Now().UnixMilli()
	w.queueMu.Lock()
	w.touches[id] = now
	w.queueMu.Unlock()
	return nil
}

func costByPeriodStart(b store.VKeyBudgets, dayStart, weekStart, monthStart, since int64) int64 {
	switch {
	case since == 0:
		return b.TotalNano
	case since >= dayStart:
		return b.DailyNano
	case since >= weekStart:
		return b.WeeklyNano
	default:
		return b.MonthlyNano
	}
}

func (w *WorkerRuntime) VKeyCostSince(_ context.Context, vkeyID, since int64) (int64, error) {
	c, err := w.loadSnap()
	if err != nil {
		return 0, err
	}
	now := time.Now()
	base := costByPeriodStart(
		c.raw.VKeySpent[vkeyID],
		store.BudgetPeriodStart("daily", now),
		store.BudgetPeriodStart("weekly", now),
		store.BudgetPeriodStart("monthly", now),
		since,
	)
	w.spentMu.Lock()
	for _, ev := range w.spentDelta {
		if ev.vkeyID == vkeyID && ev.createdAt > c.raw.GeneratedAt && ev.createdAt >= since {
			base += ev.costNano
		}
	}
	w.spentMu.Unlock()
	return base, nil
}

func (w *WorkerRuntime) TeamCostSince(_ context.Context, teamID, since int64) (int64, error) {
	c, err := w.loadSnap()
	if err != nil {
		return 0, err
	}
	now := time.Now()
	base := costByPeriodStart(
		c.raw.TeamSpent[teamID],
		store.BudgetPeriodStart("daily", now),
		store.BudgetPeriodStart("weekly", now),
		store.BudgetPeriodStart("monthly", now),
		since,
	)
	w.spentMu.Lock()
	for _, ev := range w.spentDelta {
		if ev.teamID == teamID && ev.createdAt > c.raw.GeneratedAt && ev.createdAt >= since {
			base += ev.costNano
		}
	}
	w.spentMu.Unlock()
	return base, nil
}

func (w *WorkerRuntime) GetRouteByName(_ context.Context, name string) (store.Route, error) {
	c, err := w.loadSnap()
	if err != nil {
		return store.Route{}, err
	}
	rt, ok := c.routeByName[strings.TrimSpace(name)]
	if !ok {
		return store.Route{}, store.ErrRouteNotFound
	}
	return rt, nil
}

func (w *WorkerRuntime) ResolveRouteCandidates(_ context.Context, routeID int64) ([]store.ResolvedCandidate, error) {
	c, err := w.loadSnap()
	if err != nil {
		return nil, err
	}
	return c.raw.RouteCandidates[routeID], nil
}

func (w *WorkerRuntime) ListEnabledRoutes(_ context.Context) ([]store.Route, error) {
	c, err := w.loadSnap()
	if err != nil {
		return nil, err
	}
	return c.raw.Routes, nil
}

func (w *WorkerRuntime) GetProviderByName(_ context.Context, name string) (store.Provider, error) {
	c, err := w.loadSnap()
	if err != nil {
		return store.Provider{}, err
	}
	p, ok := c.provByName[name]
	if !ok {
		return store.Provider{}, store.ErrProviderNotFound
	}
	return p, nil
}

func (w *WorkerRuntime) GetGeminiProvider(_ context.Context) (store.Provider, error) {
	c, err := w.loadSnap()
	if err != nil {
		return store.Provider{}, err
	}
	for _, p := range c.raw.Providers {
		if p.Kind == "gemini" && p.Enabled {
			return p, nil
		}
	}
	return store.Provider{}, store.ErrProviderNotFound
}

func (w *WorkerRuntime) GetSystemOneProvider(_ context.Context) (store.Provider, error) {
	c, err := w.loadSnap()
	if err != nil {
		return store.Provider{}, err
	}
	for _, p := range c.raw.Providers {
		if p.Kind == "systemone" && p.Enabled {
			return p, nil
		}
	}
	return store.Provider{}, store.ErrProviderNotFound
}

func (w *WorkerRuntime) ListProviders(_ context.Context) ([]store.Provider, error) {
	c, err := w.loadSnap()
	if err != nil {
		return nil, err
	}
	return c.raw.Providers, nil
}

func (w *WorkerRuntime) GetModel(_ context.Context, providerName, modelName string) (store.Model, error) {
	c, err := w.loadSnap()
	if err != nil {
		return store.Model{}, err
	}
	m, ok := c.modelKey[providerName+"/"+modelName]
	if !ok {
		return store.Model{}, store.ErrModelNotFound
	}
	return m, nil
}

func (w *WorkerRuntime) ListModels(_ context.Context) ([]store.Model, error) {
	c, err := w.loadSnap()
	if err != nil {
		return nil, err
	}
	return c.raw.Models, nil
}

func (w *WorkerRuntime) ListCatalogModels(_ context.Context) ([]store.CatalogModel, error) {
	c, err := w.loadSnap()
	if err != nil {
		return nil, err
	}
	return c.raw.CatalogModels, nil
}

func (w *WorkerRuntime) ListEnabledDimensionKeys(_ context.Context) (map[string]bool, error) {
	c, err := w.loadSnap()
	if err != nil {
		return nil, err
	}
	return c.raw.EnabledDimensionKeys, nil
}

func (w *WorkerRuntime) InsertUsageEvent(_ context.Context, ev store.UsageEvent) error {
	if ev.CreatedAt <= 0 {
		ev.CreatedAt = time.Now().UnixMilli()
	}
	if ev.CostNano > 0 {
		var teamID int64
		if c := w.snap.Load(); c != nil {
			for _, v := range c.raw.VKeys {
				if v.ID == ev.VKeyID {
					teamID = v.TeamID
					break
				}
			}
		}
		w.spentMu.Lock()
		w.spentDelta = append(w.spentDelta, localSpentEvent{
			vkeyID:    ev.VKeyID,
			teamID:    teamID,
			costNano:  ev.CostNano,
			createdAt: ev.CreatedAt,
		})
		w.spentMu.Unlock()
	}
	w.queueMu.Lock()
	w.usageQueue = append(w.usageQueue, ev)
	w.queueMu.Unlock()
	return nil
}

func (w *WorkerRuntime) GetNode(_ context.Context, id string) (store.ClusterNode, error) {
	c, err := w.loadSnap()
	if err != nil {
		return store.ClusterNode{}, err
	}
	n, ok := c.nodeByID[id]
	if !ok {
		return store.ClusterNode{}, store.ErrNodeNotFound
	}
	return n, nil
}

func (w *WorkerRuntime) SelfNode(_ context.Context) (store.ClusterNode, bool) {
	c := w.snap.Load()
	if c == nil {
		return store.ClusterNode{}, false
	}
	return c.raw.SelfNode, true
}

func (w *WorkerRuntime) RelaySecret(_ context.Context) string {
	c := w.snap.Load()
	if c == nil {
		return ""
	}
	return c.raw.RelaySecret
}
