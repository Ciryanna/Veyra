package httpapi

import (
	"net/http"
)

// handleModels 输出 OpenAI 格式的可用模型列表（虚拟路由 + 启用中的白名单 provider/model），
// 并按当前虚拟 Key 所属团队的 allowed_models 权限过滤。
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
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

	data := make([]map[string]any, 0, len(routes)+len(models))
	for _, rt := range routes {
		if !vk.AllowsTarget(rt.Name, "", "") {
			continue
		}
		data = append(data, map[string]any{
			"id":       rt.Name,
			"object":   "model",
			"owned_by": "route:" + rt.Strategy,
		})
	}
	for _, m := range models {
		full := m.ProviderName + "/" + m.Name
		if !vk.AllowsTarget(full, m.ProviderName, m.Name) {
			continue
		}
		data = append(data, map[string]any{
			"id":       full,
			"object":   "model",
			"owned_by": m.ProviderName,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   data,
	})
}
