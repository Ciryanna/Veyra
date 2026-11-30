package httpapi

import (
	"io"
	"net/http"
	"time"

	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

// handleResponses 透传 OpenAI Responses 协议（POST /v1/responses）。
// 支持虚拟路由与白名单直连 "provider/model"。
func (s *Server) handleResponses(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	vk := CurrentVKey(r.Context())
	ev := store.UsageEvent{VKeyID: vk.ID, AppName: vk.AppName, Endpoint: "responses", Tags: CurrentTags(r.Context())}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxReqBody))
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "read_body", "读取请求体失败: "+err.Error())
		return
	}
	m, err := provider.ParseChatBody(body)
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	model, _ := m["model"].(string)
	ev.Model = model

	plan, aerr := s.resolveTargets(r.Context(), vk, model, "", false)
	if aerr != nil {
		s.writeAPIError(w, aerr.status, aerr.code, aerr.msg)
		return
	}

	resp, chosen, err := s.executePlan(r.Context(), plan, func(cand store.ResolvedCandidate) (upstreamReqSpec, error) {
		p, mm := cand.Provider, cand.Model
		upURL, upKey := provider.ResponsesURL(p.BaseURL), p.APIKey
		upstreamModel := mm.UpstreamModel
		if s.egressURL != "" && p.Region == "overseas" {
			upURL = provider.ResponsesURL(s.egressURL + "/v1")
			upKey = s.egressKey
			upstreamModel = p.Name + "/" + mm.Name
		}
		provider.RewriteModel(m, upstreamModel)
		upBody, err := provider.MarshalBody(m)
		if err != nil {
			return upstreamReqSpec{}, err
		}
		headers := map[string]string{}
		if upKey != "" {
			headers["Authorization"] = "Bearer " + upKey
		}
		return upstreamReqSpec{
			method:  http.MethodPost,
			url:     upURL,
			headers: headers,
			body:    upBody,
		}, nil
	})
	ev.ProviderID = chosen.Provider.ID
	ev.CatalogSlug, ev.PriceInNano, ev.PriceOutNano = plan.catalogSlug, plan.priceIn, plan.priceOut
	if ev.PriceInNano == 0 && ev.PriceOutNano == 0 {
		ev.PriceInNano, ev.PriceOutNano = chosen.Model.PriceInNano, chosen.Model.PriceOutNano
	}
	if err != nil {
		s.writeUpstreamError(w, r, &ev, start, err)
		return
	}
	defer resp.Body.Close()

	if provider.IsStream(m) {
		s.streamResponse(w, resp, &ev, start, provider.NewResponsesSSEExtractor())
		return
	}
	s.passthroughJSON(w, resp, &ev, start, provider.ExtractResponsesUsage)
}
