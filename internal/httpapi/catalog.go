package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/Ciryanna/Veyra/internal/store"
)

// ---- 模型目录：以「模型」为中心，下挂可调用它的虚拟路由与供应商直连 ----
//
// 超管控制台（/admin/api/catalog，含出站节点、上游模型名与路由候选链等内部信息）与
// 团队门户（/portal/api/catalog，按团队白名单过滤，绝不返回上游 Key/BaseURL/节点信息）共用同一份数据。

const (
	catalogStatusOK       = "ok"
	catalogStatusDisabled = "disabled"
	catalogStatusMissing  = "missing"
)

type catalogTargetView struct {
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	Priority  int    `json:"priority"`
	Weight    int    `json:"weight"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
}

type catalogEntryView struct {
	Kind        string  `json:"kind"`                  // route | direct
	ID          string  `json:"id"`                    // 调用时填入 SDK model 字段的标识
	Protocol    string  `json:"protocol,omitempty"`    // openai-compat | anthropic | gemini | systemone
	Strategy    string  `json:"strategy,omitempty"`    // 仅路由
	Description string  `json:"description,omitempty"` // 仅路由
	Provider    string  `json:"provider,omitempty"`    // 仅直连
	Model       string  `json:"model,omitempty"`       // 仅直连：登记的对外模型名
	PriceIn     float64 `json:"price_in_usd_per_mtok"`
	PriceOut    float64 `json:"price_out_usd_per_mtok"`
	Enabled     bool    `json:"enabled"`
	Status      string  `json:"status"` // ok | disabled | missing

	// 以下仅超管视图返回
	UpstreamModel string              `json:"upstream_model,omitempty"`
	NodeID        string              `json:"node_id,omitempty"`
	NodeName      string              `json:"node_name,omitempty"`
	Targets       []catalogTargetView `json:"targets,omitempty"`
}

type catalogModelView struct {
	ID          int64              `json:"id"`
	Slug        string             `json:"slug"`
	Name        string             `json:"name"`
	Vendor      string             `json:"vendor"`
	Description string             `json:"description"`
	Enabled     bool               `json:"enabled"`
	SortOrder   int                `json:"sort_order"`
	PriceIn     float64            `json:"price_in_usd_per_mtok"`
	PriceOut    float64            `json:"price_out_usd_per_mtok"`
	Entries     []catalogEntryView `json:"entries"`
}

type catalogResp struct {
	Restricted bool               `json:"restricted"`
	Models     []catalogModelView `json:"models"`
	Unassigned []catalogEntryView `json:"unassigned"`
}

func catalogKey(kind, ref string) string { return kind + "\x00" + ref }

// buildCatalog 组装目录视图。admin=true 时返回全部（含禁用/失效）及内部信息；
// 否则按 acl（团队白名单）过滤，只返回当前可调用的条目。
func (s *Server) buildCatalog(ctx context.Context, admin bool, acl store.VKey) (catalogResp, error) {
	cms, err := s.st.ListCatalogModels(ctx)
	if err != nil {
		return catalogResp{}, err
	}
	routes, err := s.st.ListRoutes(ctx)
	if err != nil {
		return catalogResp{}, err
	}
	providers, err := s.st.ListProviders(ctx)
	if err != nil {
		return catalogResp{}, err
	}
	models, err := s.st.ListAllModels(ctx)
	if err != nil {
		return catalogResp{}, err
	}

	nodeNames := map[string]string{store.HubNodeID: "一号机（主机）"}
	if admin {
		if ns, nerr := s.st.ListNodes(ctx); nerr == nil {
			for _, n := range ns {
				nodeNames[n.ID] = n.Name
			}
		}
	}

	routeByName := make(map[string]store.Route, len(routes))
	for _, rt := range routes {
		routeByName[rt.Name] = rt
	}
	provByName := make(map[string]store.Provider, len(providers))
	for _, p := range providers {
		provByName[p.Name] = p
	}
	modelByID := make(map[string]store.Model, len(models))
	for _, m := range models {
		modelByID[m.ProviderName+"/"+m.Name] = m
	}

	routeView := func(rt store.Route) catalogEntryView {
		v := catalogEntryView{
			Kind: store.CatalogKindRoute, ID: rt.Name, Protocol: rt.Kind,
			Strategy: rt.Strategy, Description: rt.Description,
			Enabled: rt.Enabled, Status: catalogStatusOK,
		}
		if !rt.Enabled {
			v.Status = catalogStatusDisabled
		}
		if admin {
			for _, t := range rt.Targets {
				p, pok := provByName[t.ProviderName]
				m, mok := modelByID[t.ProviderName+"/"+t.ModelName]
			v.Targets = append(v.Targets, catalogTargetView{
					Provider: t.ProviderName, Model: t.ModelName,
					Priority: t.Priority, Weight: t.Weight, Enabled: t.Enabled,
					Available: t.Enabled && pok && p.Enabled && mok && m.Enabled,
				})
			}
		}
		return v
	}
	directView := func(id string, m store.Model, p store.Provider) catalogEntryView {
		v := catalogEntryView{
			Kind: store.CatalogKindDirect, ID: id, Protocol: p.Kind,
			Provider: p.Name, Model: m.Name,
			PriceIn:  store.NanoToUSD(m.PriceInNano * 1e6),
			PriceOut: store.NanoToUSD(m.PriceOutNano * 1e6),
			Enabled:  p.Enabled && m.Enabled, Status: catalogStatusOK,
		}
		if !v.Enabled {
			v.Status = catalogStatusDisabled
		}
		if admin {
			v.UpstreamModel = m.UpstreamModel
			nid := p.NodeID
			if nid == "" {
				nid = store.HubNodeID
			}
			v.NodeID = nid
			v.NodeName = nodeNames[nid]
		}
		return v
	}
	missingView := func(kind, ref string) catalogEntryView {
		v := catalogEntryView{Kind: kind, ID: ref, Enabled: false, Status: catalogStatusMissing}
		if kind == store.CatalogKindDirect {
			if prov, name, ok := strings.Cut(ref, "/"); ok {
				v.Provider, v.Model = prov, name
			}
		}
		return v
	}
	allowed := func(v catalogEntryView) bool {
		if admin {
			return true
		}
		if v.Status != catalogStatusOK {
			return false
		}
		if v.Kind == store.CatalogKindRoute {
			return acl.AllowsTarget(v.ID, "", "")
		}
		return acl.AllowsTarget(v.ID, v.Provider, v.Model)
	}
	resolve := func(kind, ref string) catalogEntryView {
		if kind == store.CatalogKindRoute {
			if rt, ok := routeByName[ref]; ok {
				return routeView(rt)
			}
			return missingView(kind, ref)
		}
		if m, ok := modelByID[ref]; ok {
			if p, pok := provByName[m.ProviderName]; pok {
				return directView(ref, m, p)
			}
		}
		return missingView(kind, ref)
	}

	assigned := make(map[string]struct{})
	resp := catalogResp{
		Restricted: len(acl.TeamAllowedModels) > 0,
		Models:     []catalogModelView{},
		Unassigned: []catalogEntryView{},
	}
	for _, cm := range cms {
		for _, e := range cm.Entries {
			assigned[catalogKey(e.Kind, e.Ref)] = struct{}{}
		}
		if !admin && !cm.Enabled {
			continue
		}
		view := catalogModelView{
			ID: cm.ID, Slug: cm.Slug, Name: cm.Name, Vendor: cm.Vendor,
			Description: cm.Description, Enabled: cm.Enabled, SortOrder: cm.SortOrder,
			PriceIn:     store.NanoToUSD(cm.PriceInNano * 1e6),
			PriceOut:    store.NanoToUSD(cm.PriceOutNano * 1e6),
			Entries:     []catalogEntryView{},
		}
		for _, e := range cm.Entries {
			ev := resolve(e.Kind, e.Ref)
			if allowed(ev) {
				view.Entries = append(view.Entries, ev)
			}
		}
		sortCatalogEntries(view.Entries)
		if !admin && len(view.Entries) == 0 {
			continue
		}
		resp.Models = append(resp.Models, view)
	}

	for _, rt := range routes {
		if _, ok := assigned[catalogKey(store.CatalogKindRoute, rt.Name)]; ok {
			continue
		}
		if ev := routeView(rt); allowed(ev) {
			resp.Unassigned = append(resp.Unassigned, ev)
		}
	}
	for _, m := range models {
		id := m.ProviderName + "/" + m.Name
		if _, ok := assigned[catalogKey(store.CatalogKindDirect, id)]; ok {
			continue
		}
		p, ok := provByName[m.ProviderName]
		if !ok {
			continue
		}
		if ev := directView(id, m, p); allowed(ev) {
			resp.Unassigned = append(resp.Unassigned, ev)
		}
	}
	sortCatalogEntries(resp.Unassigned)
	return resp, nil
}

// sortCatalogEntries 路由在前、直连在后，同类按标识字典序。
func sortCatalogEntries(list []catalogEntryView) {
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Kind != list[j].Kind {
			return list[i].Kind == store.CatalogKindRoute
		}
		return list[i].ID < list[j].ID
	})
}

func (s *Server) adminGetCatalog(w http.ResponseWriter, r *http.Request) {
	resp, err := s.buildCatalog(r.Context(), true, store.VKey{})
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "catalog", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) adminPutCatalogModel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Slug        string               `json:"slug"`
		Name        string               `json:"name"`
		Vendor      string               `json:"vendor"`
		Description string               `json:"description"`
		Enabled     *bool                `json:"enabled"`
		SortOrder   int                  `json:"sort_order"`
		PriceIn     float64              `json:"price_in_per_mtok"`
		PriceOut    float64              `json:"price_out_per_mtok"`
		Entries     []store.CatalogEntry `json:"entries"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}

	// 条目必须指向已存在的路由 / 直连模型，避免拼写错误悄悄变成「已失效」。
	routes, err := s.st.ListRoutes(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "catalog", err.Error())
		return
	}
	models, err := s.st.ListModels(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "catalog", err.Error())
		return
	}
	routeSet := make(map[string]struct{}, len(routes))
	for _, rt := range routes {
		routeSet[rt.Name] = struct{}{}
	}
	modelSet := make(map[string]struct{}, len(models))
	for _, m := range models {
		modelSet[m.ProviderName+"/"+m.Name] = struct{}{}
	}
	for _, e := range req.Entries {
		ref := strings.TrimSpace(e.Ref)
		switch strings.ToLower(strings.TrimSpace(e.Kind)) {
		case store.CatalogKindRoute:
			if _, ok := routeSet[ref]; !ok {
				s.writeAPIError(w, http.StatusBadRequest, "unknown_route", "路由不存在："+ref)
				return
			}
		case store.CatalogKindDirect:
			if _, ok := modelSet[ref]; !ok {
				s.writeAPIError(w, http.StatusBadRequest, "unknown_model", "直连模型未登记："+ref)
				return
			}
		}
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	cm, err := s.st.UpsertCatalogModel(r.Context(), store.CatalogModel{
		Slug: req.Slug, Name: req.Name, Vendor: req.Vendor, Description: req.Description,
		Enabled: enabled, SortOrder: req.SortOrder,
		PriceInNano:  store.USDPerMtokToNano(req.PriceIn),
		PriceOutNano: store.USDPerMtokToNano(req.PriceOut),
		Entries:      req.Entries,
	})
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "upsert_catalog_model", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "slug": cm.Slug, "entries": len(cm.Entries),
		"price_in_per_mtok":  store.NanoToUSD(cm.PriceInNano * 1e6),
		"price_out_per_mtok": store.NanoToUSD(cm.PriceOutNano * 1e6),
	})
}

func (s *Server) adminDeleteCatalogModel(w http.ResponseWriter, r *http.Request) {
	slug := strings.TrimSpace(r.URL.Query().Get("slug"))
	if slug == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_slug", "slug 查询参数必填")
		return
	}
	if err := s.st.DeleteCatalogModel(r.Context(), slug); err != nil {
		if errors.Is(err, store.ErrCatalogModelNotFound) {
			s.writeAPIError(w, http.StatusNotFound, "catalog_model_not_found", err.Error())
			return
		}
		s.writeAPIError(w, http.StatusInternalServerError, "delete_catalog_model", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// portalGetCatalog 返回当前团队可调用范围内的模型目录（只读；不含 Key/BaseURL/节点/上游模型名/路由候选链）。
func (s *Server) portalGetCatalog(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	resp, err := s.buildCatalog(r.Context(), false, store.VKey{TeamAllowedModels: team.AllowedModels})
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "catalog", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
