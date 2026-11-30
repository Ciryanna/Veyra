package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"

	"github.com/Ciryanna/Veyra/internal/store"
)

type apiErr struct {
	status int
	code   string
	msg    string
}

type resolvedPlan struct {
	isRoute    bool
	routeName  string
	candidates []store.ResolvedCandidate
	// catalogSlug / priceIn / priceOut 是本次调用归属的目录模型与模型级计费单价；
	// 未归类到目录模型的调用按 provider 侧模型单价计费（向后兼容）。
	catalogSlug string
	priceIn     int64
	priceOut    int64
}

// resolveTargets 是所有推理端点的统一准入与路由解析入口：
//  1. 先查虚拟路由（routes 表）：命中后校验团队权限与协议匹配，按 priority 或 weighted 排列候选。
//  2. 未命中路由再按 "provider/model"（或 gemini/systemone 唯一 provider）直连解析，
//     严格校验团队权限与 Provider 模型白名单（未登记或已禁用的模型一律 403 model_not_allowed）。
//
// 计费统一按模型目录：命中目录模型（路由或直连归属同一模型）后采用模型级标准价并记录 catalog_slug；
// 未归类的调用回退 provider 侧模型单价。
func (s *Server) resolveTargets(ctx context.Context, vk store.VKey, requestedModel, requiredKind string, allowSoleKind bool) (*resolvedPlan, *apiErr) {
	reqModel := strings.TrimSpace(requestedModel)
	if reqModel == "" {
		return nil, &apiErr{
			status: http.StatusBadRequest,
			code:   "invalid_model",
			msg:    `model 不能为空，需填已配置路由名或 "provider/model"`,
		}
	}

	// 1. 尝试匹配虚拟路由
	route, err := s.data.GetRouteByName(ctx, reqModel)
	if err == nil {
		if !vk.AllowsTarget(route.Name, "", "") {
			return nil, &apiErr{
				status: http.StatusForbidden,
				code:   "team_model_not_allowed",
				msg:    fmt.Sprintf("团队 %s 无权访问路由 %s", vk.TeamName, route.Name),
			}
		}
		if requiredKind != "" && route.Kind != requiredKind {
			return nil, &apiErr{
				status: http.StatusBadRequest,
				code:   "route_kind_mismatch",
				msg:    fmt.Sprintf("路由 %s 为 %s 协议，当前端点需要 %s 协议", route.Name, route.Kind, requiredKind),
			}
		}
		cands, cerr := s.data.ResolveRouteCandidates(ctx, route.ID)
		if cerr != nil {
			if errors.Is(cerr, store.ErrCryptoKeyRequired) || errors.Is(cerr, store.ErrCryptoDecryptFailed) {
				return nil, &apiErr{status: http.StatusInternalServerError, code: "provider_key_decrypt_failed", msg: cerr.Error()}
			}
			return nil, &apiErr{status: http.StatusInternalServerError, code: "route_resolve_failed", msg: cerr.Error()}
		}
		if len(cands) == 0 {
			return nil, &apiErr{
				status: http.StatusServiceUnavailable,
				code:   "route_no_available_targets",
				msg:    fmt.Sprintf("路由 %s 当前没有可用的白名单候选目标", route.Name),
			}
		}
		if route.Strategy == "weighted" {
			cands = orderWeightedCandidates(cands)
		}
		plan := &resolvedPlan{isRoute: true, routeName: route.Name, candidates: cands}
		s.applyCatalogPricing(ctx, plan, route.Name)
		return plan, nil
	}
	if !errors.Is(err, store.ErrRouteNotFound) {
		return nil, &apiErr{status: http.StatusInternalServerError, code: "route_lookup_failed", msg: err.Error()}
	}

	// 2. 直连 provider/model 解析
	providerName, modelName, hasSlash := strings.Cut(reqModel, "/")
	var p store.Provider
	if hasSlash && providerName != "" && modelName != "" {
		p, err = s.data.GetProviderByName(ctx, providerName)
		if err != nil {
			if errors.Is(err, store.ErrCryptoKeyRequired) || errors.Is(err, store.ErrCryptoDecryptFailed) {
				return nil, &apiErr{status: http.StatusInternalServerError, code: "provider_key_decrypt_failed", msg: err.Error()}
			}
			return nil, &apiErr{
				status: http.StatusNotFound,
				code:   "provider_not_found",
				msg:    "未登记或已禁用的 provider: " + providerName,
			}
		}
	} else if allowSoleKind && requiredKind == "gemini" {
		modelName = reqModel
		p, err = s.data.GetGeminiProvider(ctx)
		if err != nil {
			if errors.Is(err, store.ErrCryptoKeyRequired) || errors.Is(err, store.ErrCryptoDecryptFailed) {
				return nil, &apiErr{status: http.StatusInternalServerError, code: "provider_key_decrypt_failed", msg: err.Error()}
			}
			return nil, &apiErr{
				status: http.StatusNotFound,
				code:   "provider_not_found",
				msg:    "未登记或已禁用的 gemini provider（veyra provider add --kind gemini）",
			}
		}
	} else if allowSoleKind && requiredKind == "systemone" {
		modelName = reqModel
		p, err = s.data.GetSystemOneProvider(ctx)
		if err != nil {
			if errors.Is(err, store.ErrCryptoKeyRequired) || errors.Is(err, store.ErrCryptoDecryptFailed) {
				return nil, &apiErr{status: http.StatusInternalServerError, code: "provider_key_decrypt_failed", msg: err.Error()}
			}
			return nil, &apiErr{
				status: http.StatusServiceUnavailable,
				code:   "systemone_not_configured",
				msg:    "未配置 systemone 类型的 provider（veyra provider add --kind systemone）",
			}
		}
	} else {
		return nil, &apiErr{
			status: http.StatusBadRequest,
			code:   "invalid_model",
			msg:    `model 需为已配置路由名或 "provider/model"（如 "deepseek/deepseek-chat"）`,
		}
	}

	if requiredKind != "" && p.Kind != requiredKind {
		return nil, &apiErr{
			status: http.StatusBadRequest,
			code:   "provider_kind_mismatch",
			msg:    fmt.Sprintf("provider %s 是 %s 类型，当前端点需要 %s 类型", p.Name, p.Kind, requiredKind),
		}
	}

	// 团队级访问范围检查
	if !vk.AllowsTarget(reqModel, p.Name, modelName) {
		return nil, &apiErr{
			status: http.StatusForbidden,
			code:   "team_model_not_allowed",
			msg:    fmt.Sprintf("团队 %s 无权访问模型 %s/%s", vk.TeamName, p.Name, modelName),
		}
	}

	// 严格白名单校验：仅放行已登记且启用中的白名单模型
	mm, err := s.data.GetModel(ctx, p.Name, modelName)
	if errors.Is(err, store.ErrModelNotFound) {
		return nil, &apiErr{
			status: http.StatusForbidden,
			code:   "model_not_allowed",
			msg:    fmt.Sprintf("模型 %s/%s 未在该 provider 的白名单中或已禁用", p.Name, modelName),
		}
	}
	if err != nil {
		return nil, &apiErr{status: http.StatusInternalServerError, code: "model_lookup_failed", msg: err.Error()}
	}

	plan := &resolvedPlan{
		isRoute: false,
		candidates: []store.ResolvedCandidate{
			{Provider: p, Model: mm, Priority: 1, Weight: 1},
		},
	}
	s.applyCatalogPricing(ctx, plan, reqModel)
	return plan, nil
}

// applyCatalogPricing 查找本次调用归属的目录模型并覆写模型级标准价。
// 命中目录模型条目（路由名或 provider/model 直连）即采用其价格；未命中时保留候选模型单价。
func (s *Server) applyCatalogPricing(ctx context.Context, plan *resolvedPlan, ref string) {
	cms, err := s.data.ListCatalogModels(ctx)
	if err != nil {
		return
	}
	var cm *store.CatalogModel
	for i := range cms {
		for _, e := range cms[i].Entries {
			if e.Ref == ref {
				cm = &cms[i]
				break
			}
		}
		if cm != nil {
			break
		}
	}
	if cm == nil {
		return
	}
	plan.catalogSlug = cm.Slug
	plan.priceIn = cm.PriceInNano
	plan.priceOut = cm.PriceOutNano
}

// orderWeightedCandidates 按候选权重进行无放回加权随机排序：
// 权重越高的目标越可能排在最前，其余目标作为有序降级链。
func orderWeightedCandidates(in []store.ResolvedCandidate) []store.ResolvedCandidate {
	if len(in) <= 1 {
		return in
	}
	pool := make([]store.ResolvedCandidate, len(in))
	copy(pool, in)
	out := make([]store.ResolvedCandidate, 0, len(in))
	for len(pool) > 0 {
		total := 0
		for _, c := range pool {
			w := c.Weight
			if w <= 0 {
				w = 1
			}
			total += w
		}
		pick := rand.IntN(total)
		idx := 0
		for i, c := range pool {
			w := c.Weight
			if w <= 0 {
				w = 1
			}
			if pick < w {
				idx = i
				break
			}
			pick -= w
		}
		out = append(out, pool[idx])
		pool = append(pool[:idx], pool[idx+1:]...)
	}
	return out
}

// isFailoverStatus 判断上游 HTTP 状态码是否应触发路由降级到下一候选。
// 仅在 429（限流）与 502/503/504（上游不可用/网关超时）时切换；400 参数错直接透传不切。
func isFailoverStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

type upstreamReqSpec struct {
	method  string
	url     string
	headers map[string]string
	body    []byte
}

// executePlan 依次尝试候选目标，直到获得响应或耗尽全部候选。
// 熔断打开的 provider 会被自动跳过；仅在未向客户端写出任何字节前才执行降级切换。
func (s *Server) executePlan(
	ctx context.Context,
	plan *resolvedPlan,
	build func(cand store.ResolvedCandidate) (upstreamReqSpec, error),
) (*http.Response, store.ResolvedCandidate, error) {
	var lastErr error
	var lastCand store.ResolvedCandidate
	for i, cand := range plan.candidates {
		lastCand = cand
		spec, err := build(cand)
		if err != nil {
			return nil, cand, err
		}
		resp, callErr := s.doUpstreamForTarget(ctx, cand.Provider.NodeID, cand.Provider.Name, spec.method, spec.url, spec.headers, spec.body)
		if callErr != nil {
			lastErr = callErr
			if i < len(plan.candidates)-1 && ctx.Err() == nil {
				s.log.Warn("路由候选调用失败，切换下一候选",
					"route", plan.routeName, "provider", cand.Provider.Name,
					"model", cand.Model.Name, "err", callErr)
				continue
			}
			return nil, cand, callErr
		}
		if i < len(plan.candidates)-1 && isFailoverStatus(resp.StatusCode) {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			resp.Body.Close()
			s.log.Warn("路由候选返回可降级状态码，切换下一候选",
				"route", plan.routeName, "provider", cand.Provider.Name,
				"model", cand.Model.Name, "status", resp.StatusCode)
			continue
		}
		return resp, cand, nil
	}
	return nil, lastCand, lastErr
}
