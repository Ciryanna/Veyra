// Package httpapi 是 Veyra 的 HTTP 层：对外暴露 OpenAI 兼容入口、
// Anthropic Messages、Gemini 原生/Decisions、System One（Jev）入口与模型列表，
// 以及可选的管理端 API 与内嵌 Web 控制台。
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
	pc          *provider.Client
	cb          *provider.CircuitBreaker
	log         *slog.Logger
	lastTouch   sync.Map // vkey.ID (int64) -> last touch Unix seconds (int64)
	dimMu       sync.RWMutex
	dimKeys     map[string]bool
	dimLoadedAt time.Time
	now         func() time.Time
	adminToken  string
	egressURL   string // 非空 = primary 模式：overseas provider 改道至此
	egressKey   string
}

// Options 是唯一构造入口。AdminToken 为空 = 不注册管理路由，
// 网关退化为纯转发面（最小暴露面原则）。EgressURL/EgressKey 成对非空
// 才启用级联改道（primary 节点）。
type Options struct {
	Store        *store.Store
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
	return &Server{
		st: opts.Store,
		pc: provider.NewClientWithOptions(provider.ClientOptions{
			RetryMax:     opts.RetryMax,
			RetryBackoff: opts.RetryBackoff,
		}),
		cb:         provider.NewCircuitBreaker(opts.CBThreshold, opts.CBCooldown),
		log:        opts.Log,
		now:        time.Now,
		adminToken: opts.AdminToken,
		egressURL:  strings.TrimRight(opts.EgressURL, "/"),
		egressKey:  opts.EgressKey,
	}
}

// Handler 装配全部路由。Go 1.22+ 的方法+路径模式直接挂在 ServeMux 上，
// 不引第三方路由——自用网关的路由复杂度撑不起一个依赖。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	infer := func(h http.HandlerFunc) http.HandlerFunc {
		return s.vkeyAuth(s.vkeyGovernance(h))
	}
	mux.HandleFunc("POST /v1/chat/completions", infer(s.handleChat))
	mux.HandleFunc("POST /v1/messages", infer(s.handleMessages))
	mux.HandleFunc("POST /v1/responses", infer(s.handleResponses))
	mux.HandleFunc("POST /v1/systemone", infer(s.handleSystemOne))
	mux.HandleFunc("POST /v1/decisions", infer(s.handleGeminiDecisions))
	mux.HandleFunc("POST /v1beta/decisions", infer(s.handleGeminiDecisions))
	mux.HandleFunc("GET /v1/models", s.vkeyAuth(s.handleModels))
	mux.HandleFunc("POST /v1beta/models/{rest...}", infer(s.handleGemini))
	mux.HandleFunc("GET /v1beta/models", s.vkeyAuth(s.handleGeminiModels))
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	if s.adminToken != "" {
		s.adminRoutes(mux)
		s.log.Info("管理端已启用", "routes", "/admin/api/*")
	}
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
