package httpapi

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

// handleGemini 透传 Gemini 原生协议（POST /v1beta/models/{rest}）。
// rest 形如 "route-name:generateContent"、"gemini/gemini-2.5-pro:generateContent"
// 或 "gemini-2.5-pro:generateContent"（唯一 enabled gemini provider）。
func (s *Server) handleGemini(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	vk := CurrentVKey(r.Context())
	ev := store.UsageEvent{VKeyID: vk.ID, AppName: vk.AppName, Endpoint: "gemini", Tags: CurrentTags(r.Context())}

	rest := r.PathValue("rest")
	pathPart, method, ok := strings.Cut(rest, ":")
	if !ok || pathPart == "" || method == "" {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_path",
			`URL 应为 /v1beta/models/{provider/}model:method`)
		return
	}

	plan, aerr := s.resolveTargets(r.Context(), vk, pathPart, "gemini", true)
	if aerr != nil {
		s.writeAPIError(w, aerr.status, aerr.code, aerr.msg)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxReqBody))
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "read_body", "读取请求体失败: "+err.Error())
		return
	}
	rawQuery := r.URL.RawQuery

	resp, chosen, err := s.executePlan(r.Context(), plan, func(cand store.ResolvedCandidate) (upstreamReqSpec, error) {
		p, mm := cand.Provider, cand.Model
		outURL, upKey := provider.GeminiURL(p.BaseURL, mm.UpstreamModel, method), p.APIKey
		if s.egressURL != "" && p.Region == "overseas" {
			outURL = s.egressURL + "/v1beta/models/" + p.Name + "/" + mm.Name + ":" + method
			upKey = s.egressKey
		}
		if rawQuery != "" {
			outURL += "?" + rawQuery
		}
		return upstreamReqSpec{
			method:  http.MethodPost,
			url:     outURL,
			headers: map[string]string{"x-goog-api-key": upKey},
			body:    body,
		}, nil
	})
	ev.ProviderID = chosen.Provider.ID
	ev.CatalogSlug, ev.PriceInNano, ev.PriceOutNano = plan.catalogSlug, plan.priceIn, plan.priceOut
	if ev.PriceInNano == 0 && ev.PriceOutNano == 0 {
		ev.PriceInNano, ev.PriceOutNano = chosen.Model.PriceInNano, chosen.Model.PriceOutNano
	}
	if plan.isRoute {
		ev.Model = plan.routeName
	} else {
		ev.Model = chosen.Provider.Name + "/" + chosen.Model.Name
	}
	if err != nil {
		s.writeUpstreamError(w, r, &ev, start, err)
		return
	}
	defer resp.Body.Close()

	if r.URL.Query().Get("alt") == "sse" {
		s.streamResponse(w, resp, &ev, start, provider.GeminiSSEExtractor)
		return
	}
	s.passthroughJSON(w, resp, &ev, start, provider.ExtractGeminiUsage)
}

// handleGeminiModels 输出 Gemini 格式的模型列表（GET /v1beta/models），
// 包含启用中的 gemini 路由与 gemini 白名单模型，并按团队权限过滤。
func (s *Server) handleGeminiModels(w http.ResponseWriter, r *http.Request) {
	vk := CurrentVKey(r.Context())
	routes, err := s.data.ListEnabledRoutes(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "list_routes", err.Error())
		return
	}
	models, err := s.data.ListModels(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "list_models", err.Error())
		return
	}
	providers, err := s.data.ListProviders(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "list_providers", err.Error())
		return
	}
	geminiNames := map[string]bool{}
	for _, p := range providers {
		if p.Kind == "gemini" && p.Enabled {
			geminiNames[p.Name] = true
		}
	}
	out := make([]map[string]any, 0, len(models))
	for _, rt := range routes {
		if rt.Kind == "gemini" && vk.AllowsTarget(rt.Name, "", "") {
			out = append(out, map[string]any{"name": "models/" + rt.Name})
		}
	}
	for _, m := range models {
		if !geminiNames[m.ProviderName] {
			continue
		}
		if !vk.AllowsTarget(m.ProviderName+"/"+m.Name, m.ProviderName, m.Name) {
			continue
		}
		out = append(out, map[string]any{
			"name": "models/" + m.Name,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": out})
}

// handleGeminiDecisions 透传 Gemini Decisions API（POST /v1beta/decisions 与 POST /v1/decisions）。
func (s *Server) handleGeminiDecisions(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	vk := CurrentVKey(r.Context())
	ev := store.UsageEvent{VKeyID: vk.ID, AppName: vk.AppName, Endpoint: "decisions", Tags: CurrentTags(r.Context())}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxReqBody))
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "read_body", "读取请求体失败: "+err.Error())
		return
	}
	model, m, err := provider.ParseSystemOneBody(body)
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if strings.TrimSpace(model) == "" {
		model = "gemini-decision-1"
	}

	plan, aerr := s.resolveTargets(r.Context(), vk, model, "gemini", true)
	if aerr != nil {
		s.writeAPIError(w, aerr.status, aerr.code, aerr.msg)
		return
	}

	resp, chosen, err := s.executePlan(r.Context(), plan, func(cand store.ResolvedCandidate) (upstreamReqSpec, error) {
		p, mm := cand.Provider, cand.Model
		outURL, upKey := provider.GeminiDecisionsURL(p.BaseURL), p.APIKey
		upstreamModel := mm.UpstreamModel
		if s.egressURL != "" && p.Region == "overseas" {
			outURL = s.egressURL + "/v1beta/decisions"
			upKey = s.egressKey
			upstreamModel = p.Name + "/" + mm.Name
		}
		reqBody := body
		if upstreamModel != "" && upstreamModel != model {
			m["model"] = upstreamModel
			var merr error
			if reqBody, merr = provider.MarshalBody(m); merr != nil {
				return upstreamReqSpec{}, merr
			}
		}
		return upstreamReqSpec{
			method:  http.MethodPost,
			url:     outURL,
			headers: map[string]string{"x-goog-api-key": upKey},
			body:    reqBody,
		}, nil
	})
	ev.ProviderID = chosen.Provider.ID
	ev.CatalogSlug, ev.PriceInNano, ev.PriceOutNano = plan.catalogSlug, plan.priceIn, plan.priceOut
	if ev.PriceInNano == 0 && ev.PriceOutNano == 0 {
		ev.PriceInNano, ev.PriceOutNano = chosen.Model.PriceInNano, chosen.Model.PriceOutNano
	}
	if plan.isRoute {
		ev.Model = plan.routeName
	} else {
		ev.Model = chosen.Provider.Name + "/" + chosen.Model.Name
	}
	if err != nil {
		s.writeUpstreamError(w, r, &ev, start, err)
		return
	}
	defer resp.Body.Close()

	s.passthroughJSON(w, resp, &ev, start, func(b []byte) provider.Usage {
		u := provider.ExtractGeminiUsage(b)
		if u.Input == 0 && u.Output == 0 {
			u = provider.ExtractSystemOneUsage(b)
		}
		return u
	})
}
