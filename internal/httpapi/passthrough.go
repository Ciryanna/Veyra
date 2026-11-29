package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Ciryanna/Veyra/internal/provider"
	"github.com/Ciryanna/Veyra/internal/store"
)

// doUpstream / doUpstreamWithHeaders 统一封装所有协议 handler 对上游的转发：
// 请求前做熔断判定，请求后按网络错误与 502/503/504 推进熔断状态机。
func (s *Server) doUpstream(ctx context.Context, providerName, method, url, apiKey string, body []byte) (*http.Response, error) {
	headers := map[string]string{}
	if apiKey != "" {
		headers["Authorization"] = "Bearer " + apiKey
	}
	return s.doUpstreamWithHeaders(ctx, providerName, method, url, headers, body)
}

func (s *Server) doUpstreamWithHeaders(ctx context.Context, providerName, method, url string, headers map[string]string, body []byte) (*http.Response, error) {
	if err := s.cb.Allow(providerName); err != nil {
		return nil, err
	}
	resp, err := s.pc.DoWithHeaders(ctx, method, url, headers, body)
	if err != nil {
		s.cb.RecordResult(providerName, 0, err)
		return nil, err
	}
	s.cb.RecordResult(providerName, resp.StatusCode, nil)
	return resp, nil
}

// writeUpstreamError 统一处理熔断拒绝（503 provider_circuit_open）与上游网络不可达（502）。
func (s *Server) writeUpstreamError(w http.ResponseWriter, r *http.Request, ev *store.UsageEvent, start time.Time, err error) {
	ev.DurationMs = elapsedMs(start)
	ev.ErrorMsg = err.Error()
	if errors.Is(err, provider.ErrCircuitOpen) {
		ev.StatusCode = http.StatusServiceUnavailable
		s.recordUsage(r.Context(), *ev)
		s.writeAPIError(w, http.StatusServiceUnavailable, "provider_circuit_open", err.Error())
		return
	}
	ev.StatusCode = 0
	s.recordUsage(r.Context(), *ev)
	s.writeAPIError(w, http.StatusBadGateway, "upstream_unreachable", err.Error())
}

// writeProviderLookupError 区分 provider 未找到与加密密钥缺失/解密失败，
// 避免把解密配置事故误报成 404 provider_not_found。
func (s *Server) writeProviderLookupError(w http.ResponseWriter, notFoundStatus int, notFoundCode, notFoundMsg string, err error) {
	if errors.Is(err, store.ErrCryptoKeyRequired) || errors.Is(err, store.ErrCryptoDecryptFailed) {
		s.writeAPIError(w, http.StatusInternalServerError, "provider_key_decrypt_failed", err.Error())
		return
	}
	s.writeAPIError(w, notFoundStatus, notFoundCode, notFoundMsg)
}

// passthroughJSON 非流式响应的透传公共路径（chat/messages/responses/gemini
// 共用）：整读上游 body，extract 提 usage，记账，原样回写。
func (s *Server) passthroughJSON(w http.ResponseWriter, resp *http.Response,
	ev *store.UsageEvent, start time.Time, extract func([]byte) provider.Usage) {
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))
	if err != nil {
		ev.StatusCode, ev.ErrorMsg, ev.DurationMs = resp.StatusCode, err.Error(), elapsedMs(start)
		s.recordUsage(context.Background(), *ev)
		s.writeAPIError(w, http.StatusBadGateway, "read_upstream", "读上游响应失败: "+err.Error())
		return
	}
	u := extract(respBody)
	ev.InputTokens, ev.OutputTokens = u.Input, u.Output
	ev.StatusCode, ev.DurationMs = resp.StatusCode, elapsedMs(start)
	s.recordUsage(context.Background(), *ev)

	h := w.Header()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		h.Set("Content-Type", ct)
	}
	h.Set("Content-Length", strconv.Itoa(len(respBody)))
	w.WriteHeader(resp.StatusCode)
	w.Write(respBody)
}

// streamResponse SSE 流的透传公共路径：逐行转发 + extractor 抓 usage + 记账。
// 客户端断开也照常记账（已完成的 token 消耗是事实）。
func (s *Server) streamResponse(w http.ResponseWriter, resp *http.Response,
	ev *store.UsageEvent, start time.Time, extract provider.SSEUsageExtractor) {
	ct := resp.Header.Get("Content-Type")
	if ct == "" {
		ct = "text/event-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(resp.StatusCode)

	u, err := provider.StreamSSE(w, resp.Body, extract)
	ev.InputTokens, ev.OutputTokens = u.Input, u.Output
	ev.StatusCode, ev.DurationMs = resp.StatusCode, elapsedMs(start)
	if err != nil {
		ev.ErrorMsg = err.Error()
	}
	// 用脱离请求生命周期的 context：客户端断开也会触发 r.Context() 取消，
	// 但已完成的调用必须记下账。
	s.recordUsage(context.Background(), *ev)
}
