package httpapi

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

// adminAuth 管理端令牌认证。令牌来自 VEYRA_ADMIN_TOKEN，
// 恒定时间比较防时序侧信道。空 token 时这组路由根本不注册。
func (s *Server) adminAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		const prefix = "Bearer "
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, prefix) ||
			subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(h, prefix)), []byte(s.adminToken)) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":"管理令牌无效"}`)
			return
		}
		next(w, r.WithContext(r.Context()))
	}
}

// maskKey 上游 key 脱敏：UI 只需要"能认出是哪把 key"，
// 前 6 后 4 足够，中间永远不可见。
func maskKey(k string) string {
	if len(k) <= 10 {
		return strings.Repeat("*", len(k))
	}
	return k[:6] + "…" + k[len(k)-4:]
}

func (s *Server) adminRoutes(mux *http.ServeMux) {
	wrap := func(h http.HandlerFunc) http.HandlerFunc { return s.adminAuth(h) }
	mux.HandleFunc("GET /admin/api/stats", wrap(s.adminStats))
	mux.HandleFunc("GET /admin/api/providers", wrap(s.adminListProviders))
	mux.HandleFunc("PUT /admin/api/providers", wrap(s.adminPutProvider))
	mux.HandleFunc("PATCH /admin/api/providers/enabled", wrap(s.adminPatchProvider))
	mux.HandleFunc("DELETE /admin/api/providers", wrap(s.adminDeleteProvider))
	mux.HandleFunc("GET /admin/api/models", wrap(s.adminListModels))
	mux.HandleFunc("PUT /admin/api/models", wrap(s.adminPutModel))
	mux.HandleFunc("PATCH /admin/api/models/enabled", wrap(s.adminPatchModel))
	mux.HandleFunc("DELETE /admin/api/models", wrap(s.adminDeleteModel))
	mux.HandleFunc("GET /admin/api/routes", wrap(s.adminListRoutes))
	mux.HandleFunc("PUT /admin/api/routes", wrap(s.adminPutRoute))
	mux.HandleFunc("PATCH /admin/api/routes/enabled", wrap(s.adminPatchRoute))
	mux.HandleFunc("DELETE /admin/api/routes", wrap(s.adminDeleteRoute))
	mux.HandleFunc("GET /admin/api/teams", wrap(s.adminListTeams))
	mux.HandleFunc("PUT /admin/api/teams", wrap(s.adminPutTeam))
	mux.HandleFunc("DELETE /admin/api/teams", wrap(s.adminDeleteTeam))
	mux.HandleFunc("POST /admin/api/teams/portal/enable", wrap(s.adminTeamPortalEnable))
	mux.HandleFunc("POST /admin/api/teams/portal/reset-password", wrap(s.adminTeamPortalResetPassword))
	mux.HandleFunc("POST /admin/api/teams/portal/reset-totp", wrap(s.adminTeamPortalResetTOTP))
	mux.HandleFunc("PATCH /admin/api/teams/portal/enabled", wrap(s.adminTeamPortalSetEnabled))
	mux.HandleFunc("POST /admin/api/teams/portal/revoke-sessions", wrap(s.adminTeamPortalRevokeSessions))
	mux.HandleFunc("DELETE /admin/api/teams/portal", wrap(s.adminTeamPortalDelete))
	mux.HandleFunc("GET /admin/api/vkeys", wrap(s.adminListVKeys))
	mux.HandleFunc("POST /admin/api/vkeys", wrap(s.adminCreateVKey))
	mux.HandleFunc("POST /admin/api/vkeys/rotate", wrap(s.adminRotateVKey))
	mux.HandleFunc("PATCH /admin/api/vkeys/budgets", wrap(s.adminPatchVKeyBudgets))
	mux.HandleFunc("PATCH /admin/api/vkeys/meta", wrap(s.adminPatchVKeyMeta))
	mux.HandleFunc("DELETE /admin/api/vkeys", wrap(s.adminDeleteVKey))
	mux.HandleFunc("GET /admin/api/dimensions", wrap(s.adminListDimensions))
	mux.HandleFunc("PUT /admin/api/dimensions", wrap(s.adminPutDimension))
	mux.HandleFunc("PATCH /admin/api/dimensions/enabled", wrap(s.adminPatchDimension))
	mux.HandleFunc("DELETE /admin/api/dimensions", wrap(s.adminDeleteDimension))
	mux.HandleFunc("GET /admin/api/usage", wrap(s.adminUsage))
	mux.HandleFunc("GET /admin/api/usage/export", wrap(s.adminUsageExport))
	mux.HandleFunc("GET /admin/api/nodes", wrap(s.adminListNodes))
	mux.HandleFunc("POST /admin/api/nodes", wrap(s.adminCreateNode))
	mux.HandleFunc("PUT /admin/api/nodes", wrap(s.adminUpdateNode))
	mux.HandleFunc("POST /admin/api/nodes/rotate-token", wrap(s.adminRotateNodeToken))
	mux.HandleFunc("POST /admin/api/nodes/probe", wrap(s.adminProbeNodes))
	mux.HandleFunc("DELETE /admin/api/nodes", wrap(s.adminDeleteNode))
	mux.HandleFunc("GET /admin/api/catalog", wrap(s.adminGetCatalog))
	mux.HandleFunc("PUT /admin/api/catalog", wrap(s.adminPutCatalogModel))
	mux.HandleFunc("DELETE /admin/api/catalog", wrap(s.adminDeleteCatalogModel))
}

// ---- stats ----

func usageFilterFromRequest(r *http.Request) store.UsageFilter {
	q := r.URL.Query()
	return store.UsageFilter{
		Since:    sinceMillis(q.Get("since")),
		Team:     strings.TrimSpace(q.Get("team")),
		DimKey:   strings.TrimSpace(q.Get("dim_key")),
		DimValue: strings.TrimSpace(q.Get("dim_value")),
	}
}

func (s *Server) adminStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.st.StatsWithFilter(r.Context(), usageFilterFromRequest(r))
	if err != nil {
		s.writeAPIError(w, 500, "stats", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"requests": st.Requests, "input_tokens": st.InputTok,
		"output_tokens": st.OutputTok, "errors": st.Errors, "active_apps": st.ActiveApps,
		"cost_usd": store.NanoToUSD(st.CostNano),
	})
}

// ---- providers ----

func (s *Server) adminListProviders(w http.ResponseWriter, r *http.Request) {
	ps, err := s.st.ListProviders(r.Context())
	if err != nil {
		s.writeAPIError(w, 500, "list_providers", err.Error())
		return
	}
	nodeNames := map[string]string{store.HubNodeID: "一号机（主机）"}
	if ns, nerr := s.st.ListNodes(r.Context()); nerr == nil {
		for _, n := range ns {
			nodeNames[n.ID] = n.Name
		}
	}
	out := make([]map[string]any, len(ps))
	for i, p := range ps {
		nid := p.NodeID
		if nid == "" {
			nid = store.HubNodeID
		}
		out[i] = map[string]any{
			"name": p.Name, "kind": p.Kind, "base_url": p.BaseURL,
			"api_key_masked": maskKey(p.APIKey), "region": p.Region,
			"node_id": nid, "node_name": nodeNames[nid],
			"enabled": p.Enabled, "created_at": p.CreatedAt, "updated_at": p.UpdatedAt,
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminPutProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
		Region  string `json:"region"`
		NodeID  string `json:"node_id"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	req.Name, req.BaseURL = strings.TrimSpace(req.Name), strings.TrimSpace(req.BaseURL)
	req.NodeID = strings.ToLower(strings.TrimSpace(req.NodeID))
	if req.Name == "" || req.BaseURL == "" {
		s.writeAPIError(w, 400, "missing_fields", "name 与 base_url 必填")
		return
	}
	if req.Kind == "" {
		req.Kind = "openai-compat"
	}
	if req.NodeID == "" {
		req.NodeID = store.HubNodeID
	}
	if req.Region == "" {
		if req.NodeID == store.HubNodeID {
			req.Region = "domestic"
		} else {
			req.Region = "overseas"
		}
	}
	switch req.Kind {
	case "openai-compat", "systemone", "anthropic", "gemini":
	default:
		s.writeAPIError(w, 400, "invalid_kind",
			"kind 只接受 openai-compat / systemone / anthropic / gemini")
		return
	}
	if req.Region != "domestic" && req.Region != "overseas" {
		s.writeAPIError(w, 400, "invalid_region", "region 只接受 domestic 或 overseas")
		return
	}
	// api_key 留空 = 保留原 key：编辑连接信息不该强制重填密钥。
	if req.APIKey == "" {
		if old, err := s.st.GetProviderByNameAny(r.Context(), req.Name); err == nil {
			req.APIKey = old.APIKey
		}
	}
	p, err := s.st.UpsertProvider(r.Context(), store.Provider{
		Name: req.Name, Kind: req.Kind, BaseURL: req.BaseURL,
		APIKey: req.APIKey, Region: req.Region, NodeID: req.NodeID, Enabled: true,
	})
	if err != nil {
		code := 500
		if errors.Is(err, store.ErrNodeNotFound) {
			code = 400
		}
		s.writeAPIError(w, code, "upsert_provider", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"name": p.Name, "node_id": p.NodeID, "updated_at": p.UpdatedAt})
}

func (s *Server) adminPatchProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil ||
		strings.TrimSpace(req.Name) == "" {
		s.writeAPIError(w, 400, "invalid_request", "需要 name 与 enabled")
		return
	}
	if err := s.st.SetProviderEnabled(r.Context(), req.Name, req.Enabled); err != nil {
		s.writeAPIError(w, 404, "provider_not_found", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) adminDeleteProvider(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		s.writeAPIError(w, 400, "missing_name", "name 查询参数必填")
		return
	}
	if err := s.st.DeleteProvider(r.Context(), name); err != nil {
		s.writeAPIError(w, 404, "provider_not_found", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- models ----
// 注意：模型名可含 "/"（如 qwen/qwen3-max），一律走 body/query，
// 不用路径通配——{name} 不匹配带斜杠的段。

func (s *Server) adminListModels(w http.ResponseWriter, r *http.Request) {
	ms, err := s.st.ListAllModels(r.Context())
	if err != nil {
		s.writeAPIError(w, 500, "list_models", err.Error())
		return
	}
	out := make([]map[string]any, len(ms))
	for i, m := range ms {
		out[i] = map[string]any{
			"provider": m.ProviderName, "name": m.Name,
			"upstream_model": m.UpstreamModel, "enabled": m.Enabled,
			// 价格用人类单位（USD/Mtok）返回；0 = 未定价。
			"price_in_per_mtok":  store.NanoToUSD(m.PriceInNano * 1e6),
			"price_out_per_mtok": store.NanoToUSD(m.PriceOutNano * 1e6),
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminPatchModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		Name     string `json:"name"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil ||
		strings.TrimSpace(req.Provider) == "" || strings.TrimSpace(req.Name) == "" {
		s.writeAPIError(w, 400, "invalid_request", "需要 provider、name 与 enabled")
		return
	}
	if err := s.st.SetModelEnabled(r.Context(), req.Provider, req.Name, req.Enabled); err != nil {
		s.writeAPIError(w, 404, "model_not_found", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) adminPutModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider      string `json:"provider"`
		Name          string `json:"name"`
		UpstreamModel string `json:"upstream_model"`
		// USD per Mtok；0/缺省 = 保留原价（store 层"非零即更新"约定）。
		PriceIn  float64 `json:"price_in_per_mtok"`
		PriceOut float64 `json:"price_out_per_mtok"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Provider) == "" || strings.TrimSpace(req.Name) == "" {
		s.writeAPIError(w, 400, "missing_fields", "provider 与 name 必填")
		return
	}
	m, err := s.st.UpsertModel(r.Context(), store.ModelInput{
		Provider: req.Provider, Name: req.Name, UpstreamModel: req.UpstreamModel,
		PriceInNano:  store.USDPerMtokToNano(req.PriceIn),
		PriceOutNano: store.USDPerMtokToNano(req.PriceOut),
	})
	if err != nil {
		s.writeAPIError(w, 500, "upsert_model", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":                 true,
		"price_in_per_mtok":  store.NanoToUSD(m.PriceInNano * 1e6),
		"price_out_per_mtok": store.NanoToUSD(m.PriceOutNano * 1e6),
	})
}

func (s *Server) adminDeleteModel(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("provider") == "" || q.Get("name") == "" {
		s.writeAPIError(w, 400, "missing_fields", "provider 与 name 查询参数必填")
		return
	}
	if err := s.st.DeleteModel(r.Context(), q.Get("provider"), q.Get("name")); err != nil {
		s.writeAPIError(w, 404, "model_not_found", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- routes ----

func (s *Server) adminListRoutes(w http.ResponseWriter, r *http.Request) {
	routes, err := s.st.ListRoutes(r.Context())
	if err != nil {
		s.writeAPIError(w, 500, "list_routes", err.Error())
		return
	}
	out := make([]map[string]any, len(routes))
	for i, rt := range routes {
		targets := make([]map[string]any, len(rt.Targets))
		for j, t := range rt.Targets {
			targets[j] = map[string]any{
				"provider":   t.ProviderName,
				"model_name": t.ModelName,
				"priority":   t.Priority,
				"weight":     t.Weight,
				"enabled":    t.Enabled,
			}
		}
		out[i] = map[string]any{
			"id":          rt.ID,
			"name":        rt.Name,
			"kind":        rt.Kind,
			"strategy":    rt.Strategy,
			"description": rt.Description,
			"enabled":     rt.Enabled,
			"targets":     targets,
			"created_at":  rt.CreatedAt,
			"updated_at":  rt.UpdatedAt,
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminPutRoute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string `json:"name"`
		Kind        string `json:"kind"`
		Strategy    string `json:"strategy"`
		Description string `json:"description"`
		Targets     []struct {
			Provider  string `json:"provider"`
			ModelName string `json:"model_name"`
			Priority  int    `json:"priority"`
			Weight    int    `json:"weight"`
			Enabled   *bool  `json:"enabled"`
		} `json:"targets"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		s.writeAPIError(w, 400, "missing_name", "name 必填")
		return
	}
	if req.Kind == "" {
		req.Kind = "openai-compat"
	}
	if req.Strategy == "" {
		req.Strategy = "priority"
	}
	targets := make([]store.RouteTarget, len(req.Targets))
	for i, t := range req.Targets {
		en := true
		if t.Enabled != nil {
			en = *t.Enabled
		}
		targets[i] = store.RouteTarget{
			ProviderName: t.Provider,
			ModelName:    t.ModelName,
			Priority:     t.Priority,
			Weight:       t.Weight,
			Enabled:      en,
		}
	}
	rt, err := s.st.UpsertRoute(r.Context(), store.Route{
		Name:        req.Name,
		Kind:        req.Kind,
		Strategy:    req.Strategy,
		Description: req.Description,
		Targets:     targets,
	})
	if err != nil {
		s.writeAPIError(w, 400, "upsert_route", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"id": rt.ID, "name": rt.Name, "kind": rt.Kind, "strategy": rt.Strategy,
		"enabled": rt.Enabled, "updated_at": rt.UpdatedAt,
	})
}

func (s *Server) adminPatchRoute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil ||
		strings.TrimSpace(req.Name) == "" {
		s.writeAPIError(w, 400, "invalid_request", "需要 name 与 enabled")
		return
	}
	if err := s.st.SetRouteEnabled(r.Context(), req.Name, req.Enabled); err != nil {
		s.writeAPIError(w, 404, "route_not_found", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) adminDeleteRoute(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		s.writeAPIError(w, 400, "missing_name", "name 查询参数必填")
		return
	}
	if err := s.st.DeleteRoute(r.Context(), name); err != nil {
		s.writeAPIError(w, 404, "route_not_found", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- teams ----

func portalStatusPayload(ps store.TeamPortalStatus) map[string]any {
	return map[string]any{
		"configured":      ps.Configured,
		"enabled":         ps.Enabled,
		"totp_enabled":    ps.TOTPEnabled,
		"active_sessions": ps.ActiveSessions,
		"last_login_at":   ps.LastLoginAt,
	}
}

func (s *Server) adminListTeams(w http.ResponseWriter, r *http.Request) {
	teams, err := s.st.ListTeams(r.Context())
	if err != nil {
		s.writeAPIError(w, 500, "list_teams", err.Error())
		return
	}
	portals, err := s.st.ListTeamPortalStatuses(r.Context())
	if err != nil {
		s.writeAPIError(w, 500, "list_team_portals", err.Error())
		return
	}
	out := make([]map[string]any, len(teams))
	for i, t := range teams {
		allowed := t.AllowedModels
		if allowed == nil {
			allowed = []string{}
		}
		ps := portals[t.ID]
		bd, bw, bm, bt := vkeyBudgetFields(t.Budgets)
		sd, sw, sm, st := vkeyBudgetFields(t.Spent)
		out[i] = map[string]any{
			"id":                 t.ID,
			"name":               t.Name,
			"description":        t.Description,
			"budget_daily_usd":   bd,
			"budget_weekly_usd":  bw,
			"budget_monthly_usd": bm,
			"budget_total_usd":   bt,
			"spent_daily_usd":    sd,
			"spent_weekly_usd":   sw,
			"spent_monthly_usd":  sm,
			"spent_total_usd":    st,
			"allowed_models":     allowed,
			"key_count":          t.KeyCount,
			"active_key_count":   t.ActiveKeyCount,
			"portal":             portalStatusPayload(ps),
			"created_at":         t.CreatedAt,
			"updated_at":         t.UpdatedAt,
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminPutTeam(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name             string   `json:"name"`
		NewName          string   `json:"new_name"`
		Description      string   `json:"description"`
		BudgetDailyUSD   float64  `json:"budget_daily_usd"`
		BudgetWeeklyUSD  float64  `json:"budget_weekly_usd"`
		BudgetMonthlyUSD float64  `json:"budget_monthly_usd"`
		BudgetTotalUSD   float64  `json:"budget_total_usd"`
		AllowedModels    []string `json:"allowed_models"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.NewName = strings.TrimSpace(req.NewName)
	if req.Name == "" {
		s.writeAPIError(w, 400, "missing_name", "name 必填")
		return
	}
	if req.BudgetDailyUSD < 0 || req.BudgetWeeklyUSD < 0 || req.BudgetMonthlyUSD < 0 || req.BudgetTotalUSD < 0 {
		s.writeAPIError(w, 400, "invalid_budget", "团队预算上限不能为负数")
		return
	}
	targetName := req.Name
	if req.NewName != "" && req.NewName != req.Name {
		renamed, err := s.st.RenameTeam(r.Context(), req.Name, req.NewName)
		if err != nil {
			s.writeAPIError(w, 400, "rename_team", err.Error())
			return
		}
		targetName = renamed.Name
	}
	t, err := s.st.UpsertTeam(r.Context(), store.Team{
		Name:        targetName,
		Description: req.Description,
		Budgets: store.VKeyBudgets{
			DailyNano:   store.USDToNano(req.BudgetDailyUSD),
			WeeklyNano:  store.USDToNano(req.BudgetWeeklyUSD),
			MonthlyNano: store.USDToNano(req.BudgetMonthlyUSD),
			TotalNano:   store.USDToNano(req.BudgetTotalUSD),
		},
		AllowedModels: req.AllowedModels,
	})
	if err != nil {
		s.writeAPIError(w, 400, "upsert_team", err.Error())
		return
	}
	allowed := t.AllowedModels
	if allowed == nil {
		allowed = []string{}
	}
	bd, bw, bm, bt := vkeyBudgetFields(t.Budgets)
	writeJSON(w, 200, map[string]any{
		"id":                 t.ID,
		"name":               t.Name,
		"description":        t.Description,
		"budget_daily_usd":   bd,
		"budget_weekly_usd":  bw,
		"budget_monthly_usd": bm,
		"budget_total_usd":   bt,
		"allowed_models":     allowed,
		"updated_at":         t.UpdatedAt,
	})
}

func (s *Server) adminDeleteTeam(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		s.writeAPIError(w, 400, "missing_name", "name 查询参数必填")
		return
	}
	if err := s.st.DeleteTeam(r.Context(), name); err != nil {
		if errors.Is(err, store.ErrTeamHasKeys) {
			s.writeAPIError(w, 409, "team_has_keys", err.Error())
			return
		}
		s.writeAPIError(w, 404, "team_not_found", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) adminTeamPortalEnable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamName string `json:"team_name"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.TeamName) == "" {
		s.writeAPIError(w, 400, "missing_team", "team_name 必填")
		return
	}
	pwd, secret, st, err := s.st.EnableTeamPortal(r.Context(), req.TeamName, req.Password)
	if err != nil {
		code := 400
		if errors.Is(err, store.ErrTeamNotFound) {
			code = 404
		}
		s.writeAPIError(w, code, "portal_enable", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"team_name":   st.TeamName,
		"password":    pwd,
		"totp_secret": secret,
		"otpauth_uri": store.BuildOTPAuthURI(portalTOTPIssuer, st.TeamName, secret),
		"portal":      portalStatusPayload(st),
	})
}

func (s *Server) adminTeamPortalResetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamName string `json:"team_name"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.TeamName) == "" {
		s.writeAPIError(w, 400, "missing_team", "team_name 必填")
		return
	}
	pwd, st, err := s.st.ResetTeamPortalPassword(r.Context(), req.TeamName, req.Password)
	if err != nil {
		code := 400
		if errors.Is(err, store.ErrTeamNotFound) || errors.Is(err, store.ErrPortalNotConfigured) {
			code = 404
		}
		s.writeAPIError(w, code, "portal_reset_password", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"team_name": st.TeamName,
		"password":  pwd,
		"portal":    portalStatusPayload(st),
	})
}

func (s *Server) adminTeamPortalResetTOTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamName string `json:"team_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.TeamName) == "" {
		s.writeAPIError(w, 400, "missing_team", "team_name 必填")
		return
	}
	secret, st, err := s.st.ResetTeamPortalTOTP(r.Context(), req.TeamName)
	if err != nil {
		code := 400
		if errors.Is(err, store.ErrTeamNotFound) || errors.Is(err, store.ErrPortalNotConfigured) {
			code = 404
		}
		s.writeAPIError(w, code, "portal_reset_totp", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"team_name":   st.TeamName,
		"totp_secret": secret,
		"otpauth_uri": store.BuildOTPAuthURI(portalTOTPIssuer, st.TeamName, secret),
		"portal":      portalStatusPayload(st),
	})
}

func (s *Server) adminTeamPortalSetEnabled(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamName string `json:"team_name"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.TeamName) == "" {
		s.writeAPIError(w, 400, "missing_team", "team_name 必填")
		return
	}
	st, err := s.st.SetTeamPortalEnabled(r.Context(), req.TeamName, req.Enabled)
	if err != nil {
		code := 400
		if errors.Is(err, store.ErrTeamNotFound) || errors.Is(err, store.ErrPortalNotConfigured) {
			code = 404
		}
		s.writeAPIError(w, code, "portal_set_enabled", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"team_name": st.TeamName,
		"portal":    portalStatusPayload(st),
	})
}

func (s *Server) adminTeamPortalRevokeSessions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamName string `json:"team_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(req.TeamName) == "" {
		s.writeAPIError(w, 400, "missing_team", "team_name 必填")
		return
	}
	revoked, err := s.st.RevokeTeamPortalSessions(r.Context(), req.TeamName)
	if err != nil {
		code := 400
		if errors.Is(err, store.ErrTeamNotFound) {
			code = 404
		}
		s.writeAPIError(w, code, "portal_revoke_sessions", err.Error())
		return
	}
	st, _ := s.st.GetTeamPortalStatus(r.Context(), req.TeamName)
	writeJSON(w, 200, map[string]any{
		"revoked": revoked,
		"portal":  portalStatusPayload(st),
	})
}

func (s *Server) adminTeamPortalDelete(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		s.writeAPIError(w, 400, "missing_name", "name 查询参数必填")
		return
	}
	if err := s.st.DeleteTeamPortal(r.Context(), name); err != nil {
		code := 400
		if errors.Is(err, store.ErrTeamNotFound) {
			code = 404
		}
		s.writeAPIError(w, code, "portal_delete", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- vkeys ----

func vkeyBudgetFields(b store.VKeyBudgets) (daily, weekly, monthly, total float64) {
	return store.NanoToUSD(b.DailyNano),
		store.NanoToUSD(b.WeeklyNano),
		store.NanoToUSD(b.MonthlyNano),
		store.NanoToUSD(b.TotalNano)
}

func (s *Server) adminListVKeys(w http.ResponseWriter, r *http.Request) {
	teamFilter := strings.TrimSpace(r.URL.Query().Get("team"))
	vs, err := s.st.ListVKeysByTeam(r.Context(), teamFilter)
	if err != nil {
		s.writeAPIError(w, 500, "list_vkeys", err.Error())
		return
	}
	out := make([]map[string]any, len(vs))
	for i, v := range vs {
		bd, bw, bm, bt := vkeyBudgetFields(v.Budgets)
		out[i] = map[string]any{
			"app_name":           v.AppName,
			"team_name":          v.TeamName,
			"label":              v.Label,
			"purpose":            v.Purpose,
			"key_prefix":         v.KeyPrefix,
			"budget_daily_usd":   bd,
			"budget_weekly_usd":  bw,
			"budget_monthly_usd": bm,
			"budget_total_usd":   bt,
			"created_at":         v.CreatedAt,
			"last_used_at":       v.LastUsedAt,
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminCreateVKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppName          string  `json:"app_name"`
		TeamName         string  `json:"team_name"`
		Label            string  `json:"label"`
		Purpose          string  `json:"purpose"`
		BudgetDailyUSD   float64 `json:"budget_daily_usd"`
		BudgetWeeklyUSD  float64 `json:"budget_weekly_usd"`
		BudgetMonthlyUSD float64 `json:"budget_monthly_usd"`
		BudgetTotalUSD   float64 `json:"budget_total_usd"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_request", "请求体不是合法 JSON")
		return
	}
	if strings.TrimSpace(req.TeamName) == "" {
		s.writeAPIError(w, 400, "missing_team", "必须指定所属团队 team_name（虚拟 Key 不能孤立存在）")
		return
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		label = strings.TrimSpace(req.AppName)
	}
	if label == "" {
		s.writeAPIError(w, 400, "invalid_request", "需要 label 或 app_name")
		return
	}
	if req.BudgetDailyUSD < 0 || req.BudgetWeeklyUSD < 0 || req.BudgetMonthlyUSD < 0 || req.BudgetTotalUSD < 0 {
		s.writeAPIError(w, 400, "invalid_budgets", "预算上限不能为负数")
		return
	}
	key, v, err := s.st.CreateVKeyWithOptions(r.Context(), store.CreateVKeyInput{
		TeamName: req.TeamName,
		Label:    label,
		Purpose:  req.Purpose,
		Budgets: store.VKeyBudgets{
			DailyNano:   store.USDToNano(req.BudgetDailyUSD),
			WeeklyNano:  store.USDToNano(req.BudgetWeeklyUSD),
			MonthlyNano: store.USDToNano(req.BudgetMonthlyUSD),
			TotalNano:   store.USDToNano(req.BudgetTotalUSD),
		},
	})
	if err != nil {
		s.writeAPIError(w, 400, "create_vkey", err.Error())
		return
	}
	bd, bw, bm, bt := vkeyBudgetFields(v.Budgets)
	// 明文 key 只在这一刻返回一次，与 CLI 行为一致。
	writeJSON(w, 201, map[string]any{
		"app_name":           v.AppName,
		"team_name":          v.TeamName,
		"label":              v.Label,
		"purpose":            v.Purpose,
		"key":                key,
		"key_prefix":         v.KeyPrefix,
		"budget_daily_usd":   bd,
		"budget_weekly_usd":  bw,
		"budget_monthly_usd": bm,
		"budget_total_usd":   bt,
	})
}

func (s *Server) adminRotateVKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppName string `json:"app_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil ||
		strings.TrimSpace(req.AppName) == "" {
		s.writeAPIError(w, 400, "invalid_request", "需要 app_name")
		return
	}
	key, v, err := s.st.RotateVKey(r.Context(), req.AppName)
	if err != nil {
		s.writeAPIError(w, 404, "vkey_not_found", err.Error())
		return
	}
	bd, bw, bm, bt := vkeyBudgetFields(v.Budgets)
	writeJSON(w, 200, map[string]any{
		"app_name":           v.AppName,
		"team_name":          v.TeamName,
		"label":              v.Label,
		"purpose":            v.Purpose,
		"key":                key,
		"key_prefix":         v.KeyPrefix,
		"budget_daily_usd":   bd,
		"budget_weekly_usd":  bw,
		"budget_monthly_usd": bm,
		"budget_total_usd":   bt,
	})
}

func (s *Server) adminPatchVKeyMeta(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppName  string `json:"app_name"`
		TeamName string `json:"team_name"`
		Label    string `json:"label"`
		Purpose  string `json:"purpose"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil ||
		strings.TrimSpace(req.AppName) == "" {
		s.writeAPIError(w, 400, "invalid_request", "需要 app_name")
		return
	}
	if strings.TrimSpace(req.TeamName) == "" {
		s.writeAPIError(w, 400, "missing_team", "必须指定所属团队，虚拟 Key 不能移至未分组")
		return
	}
	v, err := s.st.UpdateVKeyMeta(r.Context(), req.AppName, req.TeamName, req.Label, req.Purpose)
	if err != nil {
		s.writeAPIError(w, 400, "update_vkey_meta", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok": true, "app_name": v.AppName, "team_name": v.TeamName,
		"label": v.Label, "purpose": v.Purpose,
	})
}

func (s *Server) adminPatchVKeyBudgets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AppName          string  `json:"app_name"`
		BudgetDailyUSD   float64 `json:"budget_daily_usd"`
		BudgetWeeklyUSD  float64 `json:"budget_weekly_usd"`
		BudgetMonthlyUSD float64 `json:"budget_monthly_usd"`
		BudgetTotalUSD   float64 `json:"budget_total_usd"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil ||
		strings.TrimSpace(req.AppName) == "" {
		s.writeAPIError(w, 400, "invalid_request", "需要 app_name")
		return
	}
	if req.BudgetDailyUSD < 0 || req.BudgetWeeklyUSD < 0 || req.BudgetMonthlyUSD < 0 || req.BudgetTotalUSD < 0 {
		s.writeAPIError(w, 400, "invalid_budgets", "预算上限不能为负数")
		return
	}
	b := store.VKeyBudgets{
		DailyNano:   store.USDToNano(req.BudgetDailyUSD),
		WeeklyNano:  store.USDToNano(req.BudgetWeeklyUSD),
		MonthlyNano: store.USDToNano(req.BudgetMonthlyUSD),
		TotalNano:   store.USDToNano(req.BudgetTotalUSD),
	}
	if err := s.st.UpdateVKeyBudgets(r.Context(), req.AppName, b); err != nil {
		s.writeAPIError(w, 404, "vkey_not_found", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":                 true,
		"budget_daily_usd":   req.BudgetDailyUSD,
		"budget_weekly_usd":  req.BudgetWeeklyUSD,
		"budget_monthly_usd": req.BudgetMonthlyUSD,
		"budget_total_usd":   req.BudgetTotalUSD,
	})
}

func (s *Server) adminDeleteVKey(w http.ResponseWriter, r *http.Request) {
	app := strings.TrimSpace(r.URL.Query().Get("app"))
	if app == "" {
		s.writeAPIError(w, 400, "missing_app", "app 查询参数必填")
		return
	}
	if err := s.st.DeleteVKey(r.Context(), app); err != nil {
		if errors.Is(err, store.ErrVKeyNotFound) {
			s.writeAPIError(w, 404, "vkey_not_found", err.Error())
			return
		}
		s.writeAPIError(w, 500, "delete_vkey", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- dimensions ----

func (s *Server) adminListDimensions(w http.ResponseWriter, r *http.Request) {
	dims, err := s.st.ListDimensions(r.Context())
	if err != nil {
		s.writeAPIError(w, 500, "list_dimensions", err.Error())
		return
	}
	out := make([]map[string]any, len(dims))
	for i, d := range dims {
		out[i] = map[string]any{
			"id":          d.ID,
			"key":         d.Key,
			"label":       d.Label,
			"description": d.Description,
			"header_name": d.HeaderName(),
			"enabled":     d.Enabled,
			"created_at":  d.CreatedAt,
			"updated_at":  d.UpdatedAt,
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminPutDimension(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key         string `json:"key"`
		Label       string `json:"label"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.writeAPIError(w, 400, "invalid_request", "请求体不是合法 JSON")
		return
	}
	d, err := s.st.UpsertDimension(r.Context(), store.UsageDimension{
		Key:         req.Key,
		Label:       req.Label,
		Description: req.Description,
	})
	if err != nil {
		s.writeAPIError(w, 400, "upsert_dimension", err.Error())
		return
	}
	s.invalidateDimensionCache()
	writeJSON(w, 200, map[string]any{
		"ok":          true,
		"id":          d.ID,
		"key":         d.Key,
		"label":       d.Label,
		"description": d.Description,
		"header_name": d.HeaderName(),
		"enabled":     d.Enabled,
	})
}

func (s *Server) adminPatchDimension(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key     string `json:"key"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil ||
		strings.TrimSpace(req.Key) == "" {
		s.writeAPIError(w, 400, "invalid_request", "需要 key 与 enabled")
		return
	}
	if err := s.st.SetDimensionEnabled(r.Context(), req.Key, req.Enabled); err != nil {
		s.writeAPIError(w, 404, "dimension_not_found", err.Error())
		return
	}
	s.invalidateDimensionCache()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) adminDeleteDimension(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		s.writeAPIError(w, 400, "missing_key", "key 查询参数必填")
		return
	}
	if err := s.st.DeleteDimension(r.Context(), key); err != nil {
		s.writeAPIError(w, 404, "dimension_not_found", err.Error())
		return
	}
	s.invalidateDimensionCache()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---- usage ----

func (s *Server) adminUsage(w http.ResponseWriter, r *http.Request) {
	by := strings.TrimSpace(r.URL.Query().Get("by"))
	if by == "" {
		by = "vkey"
	}
	f := usageFilterFromRequest(r)
	var rows []store.UsageRow
	var err error
	switch {
	case by == "team":
		rows, err = s.st.UsageByTeamWithFilter(r.Context(), f)
	case by == "vkey":
		rows, err = s.st.UsageByVKeyWithFilter(r.Context(), f)
	case by == "provider":
		rows, err = s.st.UsageByProviderWithFilter(r.Context(), f)
	case by == "model":
		rows, err = s.st.UsageByCatalogModel(r.Context(), f)
	case strings.HasPrefix(by, "dim:"):
		dimKey := strings.TrimSpace(strings.TrimPrefix(by, "dim:"))
		if dimKey == "" {
			s.writeAPIError(w, 400, "invalid_by", "dim:<key> 缺少维度标识")
			return
		}
		rows, err = s.st.UsageByDimension(r.Context(), dimKey, f)
	default:
		s.writeAPIError(w, 400, "invalid_by", "by 只接受 team、vkey、model、provider 或 dim:<key>")
		return
	}
	if err != nil {
		s.writeAPIError(w, 500, "usage", err.Error())
		return
	}
	out := make([]map[string]any, len(rows))
	for i, r := range rows {
		out[i] = map[string]any{
			"label": r.Label, "requests": r.Requests, "input_tokens": r.InputTokens,
			"output_tokens": r.OutputTokens, "total_tokens": r.TotalTokens,
			"errors": r.ErrorCount, "avg_duration_ms": r.AvgDurationMs,
			"cost_usd": store.NanoToUSD(r.CostNano),
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) adminUsageExport(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format != "" && format != "csv" {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_format", "format 仅支持 csv")
		return
	}
	f := usageFilterFromRequest(r)
	rows, err := s.st.ListUsageEventsWithFilter(r.Context(), f)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "usage_export", err.Error())
		return
	}
	dims, err := s.st.ListDimensions(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "usage_export", err.Error())
		return
	}
	dimKeys := make([]string, 0, len(dims))
	for _, d := range dims {
		dimKeys = append(dimKeys, d.Key)
	}
	var buf bytes.Buffer
	if err := store.WriteUsageCSVWithDimensions(&buf, rows, dimKeys); err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "usage_export", err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="veyra-usage.csv"`)
	w.WriteHeader(http.StatusOK)
	w.Write(buf.Bytes())
}

// ---- cluster nodes ----

type adminNodeView struct {
	store.ClusterNode
	CircuitState string `json:"circuit_state"`
}

func (s *Server) toAdminNodeView(n store.ClusterNode) adminNodeView {
	cbState := provider.CircuitClosed
	if !n.IsHub && s.cb != nil {
		cbState = s.cb.State(nodeBreakerKey(n.ID))
	}
	return adminNodeView{
		ClusterNode:  n,
		CircuitState: cbState.String(),
	}
}

func (s *Server) toAdminNodeViews(nodes []store.ClusterNode) []adminNodeView {
	out := make([]adminNodeView, len(nodes))
	for i, n := range nodes {
		out[i] = s.toAdminNodeView(n)
	}
	return out
}

func (s *Server) adminListNodes(w http.ResponseWriter, r *http.Request) {
	nodes, err := s.st.ListNodes(r.Context())
	if err != nil {
		s.writeAPIError(w, 500, "list_nodes", err.Error())
		return
	}
	writeJSON(w, 200, s.toAdminNodeViews(nodes))
}

func (s *Server) adminCreateNode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Description    string `json:"description"`
		InternalURL    string `json:"internal_url"`
		PublicURL      string `json:"public_url"`
		IngressEnabled bool   `json:"ingress_enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeAPIError(w, 400, "invalid_json", "请求体不是合法 JSON")
		return
	}
	rawTok, node, err := s.st.CreateWorkerNode(r.Context(), store.CreateNodeInput{
		ID:             body.ID,
		Name:           body.Name,
		Description:    body.Description,
		InternalURL:    body.InternalURL,
		PublicURL:      body.PublicURL,
		IngressEnabled: body.IngressEnabled,
	})
	if err != nil {
		s.writeAPIError(w, 400, "create_node", err.Error())
		return
	}
	if strings.TrimSpace(node.InternalURL) != "" {
		node = s.ProbeNode(r.Context(), node)
	}
	writeJSON(w, 201, map[string]any{
		"token": rawTok,
		"node":  s.toAdminNodeView(node),
	})
}

func (s *Server) adminUpdateNode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID             string  `json:"id"`
		Name           *string `json:"name"`
		Description    *string `json:"description"`
		InternalURL    *string `json:"internal_url"`
		PublicURL      *string `json:"public_url"`
		IngressEnabled *bool   `json:"ingress_enabled"`
		Enabled        *bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		s.writeAPIError(w, 400, "invalid_json", "请求体不是合法 JSON")
		return
	}
	cur, err := s.st.GetNode(r.Context(), body.ID)
	if err != nil {
		if errors.Is(err, store.ErrNodeNotFound) {
			s.writeAPIError(w, 404, "node_not_found", err.Error())
			return
		}
		s.writeAPIError(w, 400, "update_node", err.Error())
		return
	}
	if body.Name != nil {
		cur.Name = *body.Name
	}
	if body.Description != nil {
		cur.Description = *body.Description
	}
	if body.InternalURL != nil {
		cur.InternalURL = *body.InternalURL
	}
	if body.PublicURL != nil {
		cur.PublicURL = *body.PublicURL
	}
	if body.IngressEnabled != nil {
		cur.IngressEnabled = *body.IngressEnabled
	}
	if body.Enabled != nil {
		cur.Enabled = *body.Enabled
	}
	updated, err := s.st.UpdateNode(r.Context(), cur)
	if err != nil {
		s.writeAPIError(w, 400, "update_node", err.Error())
		return
	}
	if !updated.IsHub && updated.Enabled && strings.TrimSpace(updated.InternalURL) != "" {
		updated = s.ProbeNode(r.Context(), updated)
	}
	writeJSON(w, 200, s.toAdminNodeView(updated))
}

func (s *Server) adminRotateNodeToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	id := strings.TrimSpace(body.ID)
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if id == "" {
		s.writeAPIError(w, 400, "invalid_request", "缺少节点 id")
		return
	}
	rawTok, node, err := s.st.RotateNodeToken(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNodeNotFound) {
			s.writeAPIError(w, 404, "node_not_found", err.Error())
			return
		}
		s.writeAPIError(w, 400, "rotate_node_token", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{
		"token": rawTok,
		"node":  s.toAdminNodeView(node),
	})
}

func (s *Server) adminProbeNodes(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		var body struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id = strings.TrimSpace(body.ID)
	}
	if id != "" {
		n, err := s.st.GetNode(r.Context(), id)
		if err != nil {
			if errors.Is(err, store.ErrNodeNotFound) {
				s.writeAPIError(w, 404, "node_not_found", err.Error())
				return
			}
			s.writeAPIError(w, 400, "probe_node", err.Error())
			return
		}
		probed := s.ProbeNode(r.Context(), n)
		writeJSON(w, 200, map[string]any{"nodes": []adminNodeView{s.toAdminNodeView(probed)}})
		return
	}
	nodes, err := s.ProbeAllNodes(r.Context())
	if err != nil {
		s.writeAPIError(w, 500, "probe_nodes", err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"nodes": s.toAdminNodeViews(nodes)})
}

func (s *Server) adminDeleteNode(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		var body struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id = strings.TrimSpace(body.ID)
	}
	if id == "" {
		s.writeAPIError(w, 400, "invalid_request", "缺少节点 id")
		return
	}
	err := s.st.DeleteNode(r.Context(), id)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNodeNotFound):
			s.writeAPIError(w, 404, "node_not_found", err.Error())
		case errors.Is(err, store.ErrNodeHasProviders):
			s.writeAPIError(w, 409, "node_has_providers", err.Error())
		default:
			s.writeAPIError(w, 400, "delete_node", err.Error())
		}
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": id})
}

// sinceMillis 解析 "24h"/"7d" 类窗口为起始毫秒；空或非法返回 0（全量）。
// stats 聚合容忍默认全量，非法输入不 500——仪表盘传错参数不该白屏。
func sinceMillis(s string) int64 {
	if s == "" {
		return 0
	}
	var d time.Duration
	if n := len(s); n > 1 && (s[n-1] == 'd' || s[n-1] == 'D') {
		days, err := strconv.Atoi(s[:n-1])
		if err != nil || days <= 0 {
			return 0
		}
		d = time.Duration(days) * 24 * time.Hour
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil || d <= 0 {
			return 0
		}
	}
	return time.Now().Add(-d).UnixMilli()
}
