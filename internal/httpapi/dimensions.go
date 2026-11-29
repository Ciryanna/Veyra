package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

const (
	tagsCtxKey  ctxKey = 2
	dimCacheTTL        = 5 * time.Second
)

// CurrentTags 取当前请求经由 X-Veyra-<key> 采集到的已登记维度标签。
func CurrentTags(ctx context.Context) map[string]string {
	m, _ := ctx.Value(tagsCtxKey).(map[string]string)
	return m
}

func (s *Server) enabledDimensionKeys(ctx context.Context) map[string]bool {
	now := s.now()
	s.dimMu.RLock()
	if s.dimKeys != nil && now.Sub(s.dimLoadedAt) < dimCacheTTL {
		keys := s.dimKeys
		s.dimMu.RUnlock()
		return keys
	}
	s.dimMu.RUnlock()

	keys, err := s.data.ListEnabledDimensionKeys(ctx)
	if err != nil {
		s.log.Warn("读取启用统计维度失败", "err", err)
		return nil
	}
	s.dimMu.Lock()
	s.dimKeys = keys
	s.dimLoadedAt = now
	s.dimMu.Unlock()
	return keys
}

func (s *Server) invalidateDimensionCache() {
	s.dimMu.Lock()
	s.dimKeys = nil
	s.dimLoadedAt = time.Time{}
	s.dimMu.Unlock()
}

// extractAndStripDimensions 从请求头提取所有 X-Veyra-<key>：
// 1. 无论是否登记，一律从 r.Header 剥离，避免客户 ID 等内部标签外泄到上游厂商；
// 2. 仅对已登记且启用的维度做值清洗并写入返回 map，防止拼写错误或伪造头污染统计。
func (s *Server) extractAndStripDimensions(r *http.Request) map[string]string {
	var rawPairs map[string]string
	for name, vals := range r.Header {
		lower := strings.ToLower(name)
		if !strings.HasPrefix(lower, store.DimensionHeaderPrefix) {
			continue
		}
		delete(r.Header, name)
		key := strings.TrimPrefix(lower, store.DimensionHeaderPrefix)
		if key == "" || len(vals) == 0 {
			continue
		}
		val := store.SanitizeTagValue(vals[0])
		if val == "" {
			continue
		}
		if rawPairs == nil {
			rawPairs = make(map[string]string)
		}
		rawPairs[key] = val
	}
	if len(rawPairs) == 0 {
		return nil
	}
	allowed := s.enabledDimensionKeys(r.Context())
	if len(allowed) == 0 {
		return nil
	}
	var out map[string]string
	for k, v := range rawPairs {
		if !allowed[k] {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(rawPairs))
		}
		out[k] = v
	}
	return out
}
