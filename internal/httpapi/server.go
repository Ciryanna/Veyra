// Package httpapi 是 Veyra 的 HTTP 层：对外暴露 OpenAI 兼容入口、
// Anthropic Messages、Gemini 原生/Decisions、System One（Jev）入口与模型列表，
// 以及可选的管理端 API、公网团队门户 API 与内嵌 Web 控制台。
package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

type Server struct {
	st          *store.Store
	data        runtimeData
	worker      *WorkerRuntime
	selfNodeID  string
	pc          *provider.Client
	relayPC     *provider.Client // /internal/relay 专用零重试客户端，重试控制权统一由入口节点掌握
	cb          *provider.CircuitBreaker
	log         *slog.Logger
	lastTouch   sync.Map // vkey.ID (int64) -> last touch Unix seconds (int64)
	dimMu       sync.RWMutex
	dimKeys     map[string]bool
	dimLoadedAt time.Time
	now         func() time.Time
	adminToken  string
	egressURL   string // 非空 = primary 兼容模式：overseas provider 改道至此
	egressKey   string

	portalMu    sync.Mutex
	portalFails map[string][]time.Time
}

// Options 是唯一构造入口。AdminToken 为空 = 不注册管理路由，
// 网关退化为纯转发面（最小暴露面原则）。EgressURL/EgressKey 成对非空
// 才启用旧级联改道（primary 节点）；集群模式下可通过 WorkerRuntime 运行无库副机。
type Options struct {
	Store        *store.Store
	Worker       *WorkerRuntime
	NodeID       string
	Log          *slog.Logger
	AdminToken   string
	EgressURL    string // 如 http://100.64.0.2:8080（不含 /v1）
	EgressKey    string
	CBThreshold  int           // 连续失败熔断阈值；0 = 关闭（环境变量默认 5）
	CBCooldown   time.Duration // 熔断冷却时长；<=0 默认 30s
	RetryMax     int           // 首字节前瞬时网络错误最大重试次数（0-3）
	RetryBackoff time.Duration // 重试基础退避；<=0 默认 200ms
}

func New(opts Options) *Server {
	selfID := strings.TrimSpace(opts.NodeID)
	if selfID == "" {
		if opts.Worker != nil {
			selfID = opts.Worker.nodeID
		} else {
			selfID = store.HubNodeID
		}
	}
	var data runtimeData
	if opts.Worker != nil {
		data = opts.Worker
	} else {
		data = &hubData{st: opts.Store, selfNodeID: selfID}
	}
	return &Server{
		st:         opts.Store,
		data:       data,
		worker:     opts.Worker,
		selfNodeID: selfID,
		pc: provider.NewClientWithOptions(provider.ClientOptions{
			RetryMax:     opts.RetryMax,
			RetryBackoff: opts.RetryBackoff,
		}),
		relayPC: provider.NewClientWithOptions(provider.ClientOptions{
			RetryMax:     0,
			RetryBackoff: opts.RetryBackoff,
		}),
		cb:          provider.NewCircuitBreaker(opts.CBThreshold, opts.CBCooldown),
		log:         opts.Log,
		now:         time.Now,
		adminToken:  opts.AdminToken,
		egressURL:   strings.TrimRight(opts.EgressURL, "/"),
		egressKey:   opts.EgressKey,
		portalFails: make(map[string][]time.Time),
	}
}

func (s *Server) registerGatewayRoutes(mux *http.ServeMux) {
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
	mux.HandleFunc("GET /healthz", s.handleHealthz)
}

func (s *Server) registerSurfaceEndpoint(mux *http.ServeMux, mode string, adminEnabled bool) {
	mux.HandleFunc("GET /api/surface", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"mode":          mode,
			"admin_enabled": adminEnabled,
		})
	})
}

// Handler 装配单端口合设路由（未配置 VEYRA_ADMIN_LISTEN 时的默认/开发模式）：
// 同时挂载网关转发面、集群内部 Mesh 端点、公网团队门户（/portal 与 /portal/api/*）及可选超管控制台（/ 与 /admin/api/*）。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerGatewayRoutes(mux)
	s.registerSurfaceEndpoint(mux, "combined", s.adminToken != "")
	s.clusterRoutes(mux)
	s.portalRoutes(mux)
	if s.adminToken != "" {
		s.adminRoutes(mux)
		s.log.Info("管理端已启用", "routes", "/admin/api/*")
	}
	s.webRoutes(mux)
	return s.withLogging(s.withRecover(mux))
}

func (s *Server) rejectPrefix(mux *http.ServeMux, prefix, msg string) {
	h := func(w http.ResponseWriter, r *http.Request) {
		s.writeAPIError(w, http.StatusNotFound, "not_found", msg)
	}
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		mux.HandleFunc(m+" "+prefix, h)
	}
}

// PublicHandler 装配公网监听面路由（配合 VEYRA_ADMIN_LISTEN 启用物理隔离）：
// 仅挂载 LLM 转发面与团队门户（/ 与 /portal/api/*），彻底拒绝 /admin/api/* 与 /internal/*（404）。
func (s *Server) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	s.registerGatewayRoutes(mux)
	s.registerSurfaceEndpoint(mux, "portal", false)
	s.portalRoutes(mux)
	// 显式拦截 /admin/api/* 与 /internal/* 返回 404 JSON，避免落入前端 SPA 兜底路由或暴露内网集群接口。
	s.rejectPrefix(mux, "/admin/api/", "此监听端口未开放管理接口")
	s.rejectPrefix(mux, "/internal/", "此监听端口未开放集群内部接口")
	s.webRoutes(mux)
	return s.withLogging(s.withRecover(mux))
}

// AdminHandler 装配内网/Tailscale 专属超管监听面路由（VEYRA_ADMIN_LISTEN）：
// 挂载 /healthz、/internal/*（集群心跳/快照/用量/Mesh 中继）、/admin/api/* 与超管 Web 控制台。
func (s *Server) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	s.registerSurfaceEndpoint(mux, "admin", s.adminToken != "")
	s.clusterRoutes(mux)
	if s.adminToken != "" {
		s.adminRoutes(mux)
		s.log.Info("独立内网管理面已启用", "routes", "/admin/api/*")
	}
	s.rejectPrefix(mux, "/portal/api/", "团队门户接口仅在公网端口提供")
	s.webRoutes(mux)
	return s.withLogging(s.withRecover(mux))
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if err := s.st.Ping(r.Context()); err != nil {
		http.Error(w, "db: "+err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}
