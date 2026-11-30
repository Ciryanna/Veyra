package httpapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"time"

	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

// 请求体上限 32MB（多模态 base64 会被打到这个量级）；
// 响应体上限 64MB（非流式长输出）。
const (
	maxReqBody  = 32 << 20
	maxRespBody = 64 << 20
)

// handleChat 是 /v1/chat/completions 的透传内核：
// 支持命中虚拟路由（如 cn-deepseek、free）或直连白名单 "provider/model"。
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	vk := CurrentVKey(r.Context())
	ev := store.UsageEvent{VKeyID: vk.ID, AppName: vk.AppName, Endpoint: "chat", Tags: CurrentTags(r.Context())}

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

	stream := provider.IsStream(m)
	injected := false
	if stream {
		provider.InjectStreamUsage(m)
		injected = true
	}

	buildSpec := func(cand store.ResolvedCandidate) (upstreamReqSpec, error) {
		p, mm := cand.Provider, cand.Model
		upURL, upKey := provider.ChatURL(p.BaseURL), p.APIKey
		upstreamModel := mm.UpstreamModel
		if s.egressURL != "" && p.Region == "overseas" {
			upURL = provider.ChatURL(s.egressURL + "/v1")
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
	}

	resp, chosen, err := s.executePlan(r.Context(), plan, buildSpec)
	ev.ProviderID = chosen.Provider.ID
	ev.CatalogSlug, ev.PriceInNano, ev.PriceOutNano = plan.catalogSlug, plan.priceIn, plan.priceOut
	if ev.PriceInNano == 0 && ev.PriceOutNano == 0 {
		// 未归类目录模型：回退 provider 侧模型单价，保证未配置价格的模型仍可记账。
		ev.PriceInNano, ev.PriceOutNano = chosen.Model.PriceInNano, chosen.Model.PriceOutNano
	}
	if err != nil {
		s.writeUpstreamError(w, r, &ev, start, err)
		return
	}

	// 400 回退：个别 OpenAI 兼容端点不认识 stream_options。
	if resp.StatusCode == http.StatusBadRequest && injected {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if bytes.Contains(bytes.ToLower(errBody), []byte("stream_options")) {
			s.log.Warn("上游不支持 stream_options，去掉注入重发",
				"provider", chosen.Provider.Name, "model", model)
			provider.StripStreamUsage(m)
			spec, merr := buildSpec(chosen)
			if merr != nil {
				s.writeAPIError(w, http.StatusInternalServerError, "marshal", merr.Error())
				return
			}
			if resp, err = s.doUpstreamForTarget(r.Context(), chosen.Provider.NodeID, chosen.Provider.Name, spec.method, spec.url, spec.headers, spec.body); err != nil {
				s.writeUpstreamError(w, r, &ev, start, err)
				return
			}
		} else {
			ev.StatusCode, ev.DurationMs = resp.StatusCode, elapsedMs(start)
			ev.ErrorMsg = truncateErr(string(errBody))
			s.recordUsage(r.Context(), ev)
			passthrough(w, resp.StatusCode, resp.Header.Get("Content-Type"), errBody)
			return
		}
	}
	defer resp.Body.Close()

	if stream {
		s.streamResponse(w, resp, &ev, start, provider.OpenAIChunkUsage)
		return
	}
	s.passthroughJSON(w, resp, &ev, start, provider.ExtractChatUsage)
}

// recordUsage 同步落一行用量并打业务日志。
func (s *Server) recordUsage(ctx context.Context, ev store.UsageEvent) {
	ev.CostNano = ev.InputTokens*ev.PriceInNano + ev.OutputTokens*ev.PriceOutNano
	s.log.Info("调用完成",
		"app", ev.AppName, "endpoint", ev.Endpoint, "model", ev.Model,
		"status", ev.StatusCode, "in_tok", ev.InputTokens, "out_tok", ev.OutputTokens,
		"cost_usd", store.NanoToUSD(ev.CostNano),
		"dur_ms", ev.DurationMs, "err", ev.ErrorMsg,
	)
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.data.InsertUsageEvent(c, ev); err != nil {
		s.log.Error("落用量失败", "err", err, "model", ev.Model, "endpoint", ev.Endpoint)
	}
}

func elapsedMs(start time.Time) int64 { return time.Since(start).Milliseconds() }

func truncateErr(msg string) string {
	if len(msg) > 512 {
		return msg[:512] + "...(截断)"
	}
	return msg
}
