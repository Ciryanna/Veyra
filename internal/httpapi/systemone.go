package httpapi

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

// handleSystemOne 透传 TypeSafe Jev 的 /v1/systemone。
// 支持 systemone 协议路由与严格白名单（允许无前缀，自动定位唯一 enabled systemone provider）。
func (s *Server) handleSystemOne(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	vk := CurrentVKey(r.Context())
	ev := store.UsageEvent{VKeyID: vk.ID, AppName: vk.AppName, Endpoint: "systemone", Tags: CurrentTags(r.Context())}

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
	ev.Model = model

	plan, aerr := s.resolveTargets(r.Context(), vk, model, "systemone", true)
	if aerr != nil {
		s.writeAPIError(w, aerr.status, aerr.code, aerr.msg)
		return
	}

	resp, chosen, err := s.executePlan(r.Context(), plan, func(cand store.ResolvedCandidate) (upstreamReqSpec, error) {
		p, mm := cand.Provider, cand.Model
		upURL, upKey := provider.SystemOneURL(p.BaseURL), p.APIKey
		upstreamModel := mm.UpstreamModel
		if s.egressURL != "" && p.Region == "overseas" {
			upURL = provider.SystemOneURL(s.egressURL + "/v1")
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
		headers := map[string]string{}
		if upKey != "" {
			headers["Authorization"] = "Bearer " + upKey
		}
		return upstreamReqSpec{
			method:  http.MethodPost,
			url:     upURL,
			headers: headers,
			body:    reqBody,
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

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))
	if err != nil {
		ev.StatusCode, ev.ErrorMsg, ev.DurationMs = resp.StatusCode, err.Error(), elapsedMs(start)
		s.recordUsage(context.Background(), ev)
		s.writeAPIError(w, http.StatusBadGateway, "read_upstream", "读上游响应失败: "+err.Error())
		return
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		u := provider.ExtractSystemOneUsage(respBody)
		ev.InputTokens, ev.OutputTokens = u.Input, u.Output
	} else {
		ev.ErrorMsg = truncateErr(string(respBody))
	}
	ev.StatusCode, ev.DurationMs = resp.StatusCode, elapsedMs(start)
	s.recordUsage(context.Background(), ev)

	passthrough(w, resp.StatusCode, resp.Header.Get("Content-Type"), respBody)
}
