package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

const (
	portalCookieName    = "veyra_portal_session"
	portalCSRFHeader    = "X-Veyra-Portal"
	portalSessionTTL    = 7 * 24 * time.Hour
	portalEnrollTTL     = 10 * time.Minute
	portalFailWindow    = 5 * time.Minute
	portalMaxPairFails  = 5
	portalMaxIPFails    = 20
	portalTOTPIssuer    = "Veyra"
)

type portalEnrollEntry struct {
	teamID    int64
	teamName  string
	expiresAt time.Time
}

type portalTeamCtxKey struct{}

func portalTeamFromContext(ctx context.Context) store.Team {
	t, _ := ctx.Value(portalTeamCtxKey{}).(store.Team)
	return t
}

func (s *Server) portalRoutes(mux *http.ServeMux) {
	// 公开认证端点（写操作强制 X-Veyra-Portal 头防跨站表单 CSRF）
	mux.HandleFunc("POST /portal/api/login", s.portalCSRF(s.portalLogin))
	mux.HandleFunc("POST /portal/api/totp/confirm", s.portalCSRF(s.portalConfirmTOTP))
	mux.HandleFunc("POST /portal/api/logout", s.portalCSRF(s.portalLogout))

	// 已登录团队隔离端点（严格绑定 Session 所属 team_id）
	authRead := func(h http.HandlerFunc) http.HandlerFunc { return s.portalAuth(h) }
	authWrite := func(h http.HandlerFunc) http.HandlerFunc { return s.portalCSRF(s.portalAuth(h)) }

	mux.HandleFunc("GET /portal/api/me", authRead(s.portalMe))
	mux.HandleFunc("POST /portal/api/password", authWrite(s.portalChangePassword))
	mux.HandleFunc("GET /portal/api/stats", authRead(s.portalStats))
	mux.HandleFunc("GET /portal/api/usage", authRead(s.portalUsage))
	mux.HandleFunc("GET /portal/api/usage/export", authRead(s.portalUsageExport))
	mux.HandleFunc("GET /portal/api/dimensions", authRead(s.portalListDimensions))
	mux.HandleFunc("GET /portal/api/models", authRead(s.portalListAllowedModels))

	mux.HandleFunc("GET /portal/api/vkeys", authRead(s.portalListVKeys))
	mux.HandleFunc("POST /portal/api/vkeys", authWrite(s.portalCreateVKey))
	mux.HandleFunc("POST /portal/api/vkeys/rotate", authWrite(s.portalRotateVKey))
	mux.HandleFunc("PATCH /portal/api/vkeys/budgets", authWrite(s.portalPatchVKeyBudgets))
	mux.HandleFunc("PATCH /portal/api/vkeys/meta", authWrite(s.portalPatchVKeyMeta))
	mux.HandleFunc("DELETE /portal/api/vkeys", authWrite(s.portalDeleteVKey))
}

func (s *Server) portalCSRF(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(portalCSRFHeader) != "1" {
			s.writeAPIError(w, http.StatusForbidden, "csrf_required", "缺少安全校验请求头")
			return
		}
		next(w, r)
	}
}

func (s *Server) portalAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw := portalCookieToken(r)
		if raw == "" {
			s.writeAPIError(w, http.StatusUnauthorized, "unauthorized", "请先登录团队门户")
			return
		}
		team, err := s.st.LookupTeamPortalSession(r.Context(), raw, s.now())
		if err != nil {
			clearPortalCookie(w, r)
			s.writeAPIError(w, http.StatusUnauthorized, "session_expired", "登录会话已失效，请重新登录")
			return
		}
		ctx := context.WithValue(r.Context(), portalTeamCtxKey{}, team)
		next(w, r.WithContext(ctx))
	}
}

func portalCookieToken(r *http.Request) string {
	c, err := r.Cookie(portalCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func setPortalCookie(w http.ResponseWriter, r *http.Request, rawToken string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     portalCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
		MaxAge:   int(ttl.Seconds()),
	})
}

func clearPortalCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     portalCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r),
		MaxAge:   -1,
	})
}

func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := strings.TrimSpace(first); ip != "" {
			return ip
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *Server) checkPortalRateLimit(ip, teamKey string) bool {
	now := s.now()
	cutoff := now.Add(-portalFailWindow)

	s.portalMu.Lock()
	defer s.portalMu.Unlock()

	ipKey := "ip:" + ip
	ipHits := pruneTimestamps(s.portalFails[ipKey], cutoff)
	if len(ipHits) == 0 {
		delete(s.portalFails, ipKey)
	} else {
		s.portalFails[ipKey] = ipHits
	}
	if len(ipHits) >= portalMaxIPFails {
		return false
	}

	if teamKey != "" {
		pairKey := "pair:" + ip + "|" + strings.ToLower(teamKey)
		pairHits := pruneTimestamps(s.portalFails[pairKey], cutoff)
		if len(pairHits) == 0 {
			delete(s.portalFails, pairKey)
		} else {
			s.portalFails[pairKey] = pairHits
		}
		if len(pairHits) >= portalMaxPairFails {
			return false
		}
	}
	return true
}

func (s *Server) recordPortalFailure(ip, teamKey string) {
	now := s.now()
	cutoff := now.Add(-portalFailWindow)

	s.portalMu.Lock()
	defer s.portalMu.Unlock()

	ipKey := "ip:" + ip
	s.portalFails[ipKey] = append(pruneTimestamps(s.portalFails[ipKey], cutoff), now)
	if teamKey != "" {
		pairKey := "pair:" + ip + "|" + strings.ToLower(teamKey)
		s.portalFails[pairKey] = append(pruneTimestamps(s.portalFails[pairKey], cutoff), now)
	}
}

func (s *Server) clearPortalFailures(ip, teamKey string) {
	if teamKey == "" {
		return
	}
	s.portalMu.Lock()
	delete(s.portalFails, "pair:"+ip+"|"+strings.ToLower(teamKey))
	s.portalMu.Unlock()
}

func pruneTimestamps(list []time.Time, cutoff time.Time) []time.Time {
	out := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			out = append(out, ts)
		}
	}
	return out
}

func (s *Server) issuePortalEnrollToken(teamID int64, teamName string) (string, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	now := s.now()

	s.portalMu.Lock()
	defer s.portalMu.Unlock()
	for k, v := range s.portalEnrolls {
		if now.After(v.expiresAt) || v.teamID == teamID {
			delete(s.portalEnrolls, k)
		}
	}
	s.portalEnrolls[tok] = portalEnrollEntry{
		teamID:    teamID,
		teamName:  teamName,
		expiresAt: now.Add(portalEnrollTTL),
	}
	return tok, nil
}

func (s *Server) peekPortalEnrollToken(tok string) (portalEnrollEntry, bool) {
	now := s.now()
	s.portalMu.Lock()
	defer s.portalMu.Unlock()
	e, ok := s.portalEnrolls[tok]
	if !ok || now.After(e.expiresAt) {
		if ok {
			delete(s.portalEnrolls, tok)
		}
		return portalEnrollEntry{}, false
	}
	return e, true
}

func (s *Server) deletePortalEnrollToken(tok string) {
	s.portalMu.Lock()
	delete(s.portalEnrolls, tok)
	s.portalMu.Unlock()
}

func (s *Server) buildPortalTeamPayload(ctx context.Context, t store.Team) (map[string]any, error) {
	since := store.BudgetPeriodStart(t.BudgetPeriod, s.now())
	spent, err := s.st.TeamCostSince(ctx, t.ID, since)
	if err != nil {
		return nil, err
	}
	vs, err := s.st.ListVKeysByTeam(ctx, t.Name)
	if err != nil {
		return nil, err
	}
	allowed := t.AllowedModels
	if allowed == nil {
		allowed = []string{}
	}
	return map[string]any{
		"name":           t.Name,
		"description":    t.Description,
		"budget_usd":     store.NanoToUSD(t.BudgetNano),
		"budget_period":  t.BudgetPeriod,
		"spent_usd":      store.NanoToUSD(spent),
		"allowed_models": allowed,
		"key_count":      len(vs),
	}, nil
}

// ---- 登录 / TOTP 绑定 / 退出 ----

func (s *Server) portalLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TeamName string `json:"team_name"`
		Password string `json:"password"`
		OTPCode  string `json:"otp_code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_json", "请求体不是合法 JSON")
		return
	}
	teamName := strings.TrimSpace(req.TeamName)
	password := req.Password
	otpCode := strings.TrimSpace(req.OTPCode)
	if teamName == "" || password == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_credentials", "请输入团队名与密码")
		return
	}

	ip := clientIP(r)
	if !s.checkPortalRateLimit(ip, teamName) {
		s.writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "登录失败次数过多，请 5 分钟后再试")
		return
	}

	acc, err := s.st.GetTeamPortalAccountByTeamName(r.Context(), teamName)
	if err != nil || !acc.Enabled {
		// 无论团队不存在、未开通或已停用，均做等时哑哈希并返回统一报错，防止枚举团队名。
		store.VerifyPasswordDummy(password)
		s.recordPortalFailure(ip, teamName)
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "团队名或密码无效")
		return
	}
	if !store.VerifyPassword(password, acc.PasswordHash) {
		s.recordPortalFailure(ip, teamName)
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_credentials", "团队名或密码无效")
		return
	}

	// 首次登录（或超管重置 OTP 后）：引导扫描二维码并回填 6 位动态码激活
	if !acc.TOTPEnabled {
		setupToken, err := s.issuePortalEnrollToken(acc.TeamID, acc.TeamName)
		if err != nil {
			s.writeAPIError(w, http.StatusInternalServerError, "enroll_token", "生成绑定令牌失败")
			return
		}
		s.clearPortalFailures(ip, teamName)
		writeJSON(w, http.StatusOK, map[string]any{
			"status":      "totp_setup_required",
			"setup_token": setupToken,
			"team_name":   acc.TeamName,
			"secret":      acc.TOTPSecret,
			"otpauth_uri": store.BuildOTPAuthURI(portalTOTPIssuer, acc.TeamName, acc.TOTPSecret),
		})
		return
	}

	// 已绑定 TOTP：强制校验 6 位动态码 + 30s 窗口防重放
	if otpCode == "" {
		s.writeAPIError(w, http.StatusUnauthorized, "otp_required", "请输入 6 位动态验证码（OTP）")
		return
	}
	step, ok := store.VerifyTOTP(acc.TOTPSecret, otpCode, s.now())
	if !ok {
		s.recordPortalFailure(ip, teamName)
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_otp", "动态验证码无效，请核对验证器时间后重试")
		return
	}
	if err := s.st.ConsumeTeamPortalTOTPStep(r.Context(), acc.TeamID, step); err != nil {
		if errors.Is(err, store.ErrTOTPReplayed) {
			s.recordPortalFailure(ip, teamName)
			s.writeAPIError(w, http.StatusUnauthorized, "otp_replayed", err.Error())
			return
		}
		s.writeAPIError(w, http.StatusInternalServerError, "otp_consume", err.Error())
		return
	}

	rawToken, _, err := s.st.CreateTeamPortalSession(r.Context(), acc.TeamID, portalSessionTTL)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "create_session", err.Error())
		return
	}
	team, err := s.st.GetTeamByID(r.Context(), acc.TeamID)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "load_team", err.Error())
		return
	}
	payload, err := s.buildPortalTeamPayload(r.Context(), team)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "load_team_stats", err.Error())
		return
	}
	s.clearPortalFailures(ip, teamName)
	setPortalCookie(w, r, rawToken, portalSessionTTL)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"team":   payload,
	})
}

func (s *Server) portalConfirmTOTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SetupToken string `json:"setup_token"`
		OTPCode    string `json:"otp_code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_json", "请求体不是合法 JSON")
		return
	}
	setupToken := strings.TrimSpace(req.SetupToken)
	otpCode := strings.TrimSpace(req.OTPCode)
	if setupToken == "" || otpCode == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_fields", "请输入 6 位动态验证码")
		return
	}

	ip := clientIP(r)
	entry, ok := s.peekPortalEnrollToken(setupToken)
	if !ok {
		s.writeAPIError(w, http.StatusUnauthorized, "setup_expired", "绑定会话已过期，请返回重新输入团队名与密码")
		return
	}
	if !s.checkPortalRateLimit(ip, entry.teamName) {
		s.writeAPIError(w, http.StatusTooManyRequests, "rate_limited", "验证失败次数过多，请 5 分钟后再试")
		return
	}

	acc, err := s.st.GetTeamPortalAccountByTeamID(r.Context(), entry.teamID)
	if err != nil || !acc.Enabled {
		s.deletePortalEnrollToken(setupToken)
		s.writeAPIError(w, http.StatusUnauthorized, "portal_disabled", "该团队门户账号已停用")
		return
	}
	step, valid := store.VerifyTOTP(acc.TOTPSecret, otpCode, s.now())
	if !valid {
		s.recordPortalFailure(ip, entry.teamName)
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_otp", "动态验证码不正确，请确认扫码无误后重试")
		return
	}
	if err := s.st.ActivateTeamPortalTOTP(r.Context(), acc.TeamID, step); err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "activate_totp", err.Error())
		return
	}
	s.deletePortalEnrollToken(setupToken)

	rawToken, _, err := s.st.CreateTeamPortalSession(r.Context(), acc.TeamID, portalSessionTTL)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "create_session", err.Error())
		return
	}
	team, err := s.st.GetTeamByID(r.Context(), acc.TeamID)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "load_team", err.Error())
		return
	}
	payload, err := s.buildPortalTeamPayload(r.Context(), team)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "load_team_stats", err.Error())
		return
	}
	s.clearPortalFailures(ip, entry.teamName)
	setPortalCookie(w, r, rawToken, portalSessionTTL)
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"team":   payload,
	})
}

func (s *Server) portalLogout(w http.ResponseWriter, r *http.Request) {
	if raw := portalCookieToken(r); raw != "" {
		_ = s.st.DeleteTeamPortalSession(r.Context(), raw)
	}
	clearPortalCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---- 已登录团队工作台接口（全部严格按 team.Name / team.ID 隔离） ----

func (s *Server) portalMe(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	payload, err := s.buildPortalTeamPayload(r.Context(), team)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "me", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"team":         payload,
		"totp_enabled": true,
	})
}

func (s *Server) portalChangePassword(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		OTPCode         string `json:"otp_code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_json", "请求体不是合法 JSON")
		return
	}
	if req.CurrentPassword == "" || strings.TrimSpace(req.NewPassword) == "" || strings.TrimSpace(req.OTPCode) == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_fields", "请填写当前密码、新密码与 6 位动态验证码")
		return
	}
	acc, err := s.st.GetTeamPortalAccountByTeamID(r.Context(), team.ID)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "load_account", err.Error())
		return
	}
	step, ok := store.VerifyTOTP(acc.TOTPSecret, req.OTPCode, s.now())
	if !ok {
		s.writeAPIError(w, http.StatusUnauthorized, "invalid_otp", "动态验证码无效")
		return
	}
	if err := s.st.ConsumeTeamPortalTOTPStep(r.Context(), team.ID, step); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrTOTPReplayed) {
			status = http.StatusUnauthorized
		}
		s.writeAPIError(w, status, "otp_replayed", err.Error())
		return
	}
	if err := s.st.ChangeTeamPortalPassword(r.Context(), team.ID, req.CurrentPassword, req.NewPassword, portalCookieToken(r)); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "change_password", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func portalUsageFilter(r *http.Request, teamName string) store.UsageFilter {
	q := r.URL.Query()
	return store.UsageFilter{
		Since:    sinceMillis(q.Get("since")),
		Team:     teamName, // 服务端强制锁定本团队，完全忽略客户端传入的 team 参数
		DimKey:   strings.TrimSpace(q.Get("dim_key")),
		DimValue: strings.TrimSpace(q.Get("dim_value")),
	}
}

func (s *Server) portalStats(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	st, err := s.st.StatsWithFilter(r.Context(), portalUsageFilter(r, team.Name))
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "stats", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"requests":      st.Requests,
		"input_tokens":  st.InputTok,
		"output_tokens": st.OutputTok,
		"errors":        st.Errors,
		"active_apps":   st.ActiveApps,
		"cost_usd":      store.NanoToUSD(st.CostNano),
	})
}

func (s *Server) portalUsage(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	by := strings.TrimSpace(r.URL.Query().Get("by"))
	if by == "" {
		by = "vkey"
	}
	filter := portalUsageFilter(r, team.Name)
	var (
		rows []store.UsageRow
		err  error
	)
	switch {
	case by == "vkey":
		rows, err = s.st.UsageByVKeyWithFilter(r.Context(), filter)
	case by == "provider":
		rows, err = s.st.UsageByProviderWithFilter(r.Context(), filter)
	case strings.HasPrefix(by, "dim:"):
		dk := strings.TrimSpace(strings.TrimPrefix(by, "dim:"))
		if dk == "" {
			s.writeAPIError(w, http.StatusBadRequest, "invalid_dimension", "by=dim:<key> 缺少维度标识")
			return
		}
		rows, err = s.st.UsageByDimension(r.Context(), dk, filter)
	default:
		s.writeAPIError(w, http.StatusBadRequest, "invalid_by", "by 只支持 vkey|provider|dim:<key>")
		return
	}
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "usage", err.Error())
		return
	}
	out := make([]map[string]any, len(rows))
	for i, row := range rows {
		out[i] = map[string]any{
			"label":           row.Label,
			"requests":        row.Requests,
			"input_tokens":    row.InputTokens,
			"output_tokens":   row.OutputTokens,
			"total_tokens":    row.InputTokens + row.OutputTokens,
			"errors":          row.ErrorCount,
			"avg_duration_ms": row.AvgDurationMs,
			"cost_usd":        store.NanoToUSD(row.CostNano),
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) portalUsageExport(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	details, err := s.st.ListUsageEventsWithFilter(r.Context(), portalUsageFilter(r, team.Name))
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
	if err := store.WriteUsageCSVWithDimensions(&buf, details, dimKeys); err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "usage_export", err.Error())
		return
	}
	filename := "veyra-" + team.Name + "-usage-" + s.now().UTC().Format("20060102-150405") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.WriteHeader(http.StatusOK)
	w.Write(buf.Bytes())
}

// portalListDimensions 只读返回超管登记的统计维度，供团队查看本团队维度用量与下钻。
func (s *Server) portalListDimensions(w http.ResponseWriter, r *http.Request) {
	dims, err := s.st.ListDimensions(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "list_dimensions", err.Error())
		return
	}
	out := make([]map[string]any, 0, len(dims))
	for _, d := range dims {
		if !d.Enabled {
			continue
		}
		out = append(out, map[string]any{
			"key":         d.Key,
			"label":       d.Label,
			"header_name": d.HeaderName(),
			"description": d.Description,
			"enabled":     d.Enabled,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// portalListAllowedModels 只读返回当前团队获准调用的虚拟路由与直连模型（严禁返回上游 API Key/BaseURL）。
func (s *Server) portalListAllowedModels(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	acl := store.VKey{TeamAllowedModels: team.AllowedModels}

	routes, err := s.st.ListRoutes(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "list_routes", err.Error())
		return
	}
	allowedRoutes := make([]map[string]any, 0)
	for _, rt := range routes {
		if !rt.Enabled || !acl.AllowsTarget(rt.Name, "", "") {
			continue
		}
		allowedRoutes = append(allowedRoutes, map[string]any{
			"name":        rt.Name,
			"kind":        rt.Kind,
			"strategy":    rt.Strategy,
			"description": rt.Description,
		})
	}

	providers, err := s.st.ListProviders(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "list_providers", err.Error())
		return
	}
	provEnabled := make(map[string]string, len(providers))
	for _, p := range providers {
		if p.Enabled {
			provEnabled[p.Name] = p.Kind
		}
	}

	models, err := s.st.ListModels(r.Context())
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "list_models", err.Error())
		return
	}
	allowedModels := make([]map[string]any, 0)
	for _, m := range models {
		kind, ok := provEnabled[m.ProviderName]
		if !ok || !m.Enabled {
			continue
		}
		fullID := m.ProviderName + "/" + m.Name
		if !acl.AllowsTarget(fullID, m.ProviderName, m.Name) {
			continue
		}
		allowedModels = append(allowedModels, map[string]any{
			"id":                    fullID,
			"provider":              m.ProviderName,
			"name":                  m.Name,
			"kind":                  kind,
			"price_in_usd_per_mtok": store.NanoToUSD(m.PriceInNano * 1e6),
			"price_out_usd_per_mtok": store.NanoToUSD(m.PriceOutNano * 1e6),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"restricted": len(team.AllowedModels) > 0,
		"routes":     allowedRoutes,
		"models":     allowedModels,
	})
}

func (s *Server) portalListVKeys(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	vs, err := s.st.ListVKeysByTeam(r.Context(), team.Name)
	if err != nil {
		s.writeAPIError(w, http.StatusInternalServerError, "list_vkeys", err.Error())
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
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) portalCreateVKey(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	var req struct {
		Label            string  `json:"label"`
		Purpose          string  `json:"purpose"`
		BudgetDailyUSD   float64 `json:"budget_daily_usd"`
		BudgetWeeklyUSD  float64 `json:"budget_weekly_usd"`
		BudgetMonthlyUSD float64 `json:"budget_monthly_usd"`
		BudgetTotalUSD   float64 `json:"budget_total_usd"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_request", "请求体不是合法 JSON")
		return
	}
	label := strings.TrimSpace(req.Label)
	if label == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_label", "Key 名称不能为空")
		return
	}
	if req.BudgetDailyUSD < 0 || req.BudgetWeeklyUSD < 0 || req.BudgetMonthlyUSD < 0 || req.BudgetTotalUSD < 0 {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_budgets", "预算上限不能为负数")
		return
	}
	key, v, err := s.st.CreateVKeyWithOptions(r.Context(), store.CreateVKeyInput{
		TeamName: team.Name, // 服务端强制锁定本团队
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
		s.writeAPIError(w, http.StatusBadRequest, "create_vkey", err.Error())
		return
	}
	bd, bw, bm, bt := vkeyBudgetFields(v.Budgets)
	writeJSON(w, http.StatusCreated, map[string]any{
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

func (s *Server) ensurePortalOwnsVKey(w http.ResponseWriter, r *http.Request, team store.Team, appName string) bool {
	owned, err := s.st.VKeyBelongsToTeam(r.Context(), appName, team.ID)
	if err != nil {
		if errors.Is(err, store.ErrVKeyNotFound) {
			s.writeAPIError(w, http.StatusNotFound, "vkey_not_found", "虚拟 Key 不存在")
			return false
		}
		s.writeAPIError(w, http.StatusInternalServerError, "check_vkey", err.Error())
		return false
	}
	if !owned {
		// 统一返回 404，避免暴露其他团队是否存在同名 Key。
		s.writeAPIError(w, http.StatusNotFound, "vkey_not_found", "虚拟 Key 不存在")
		return false
	}
	return true
}

func (s *Server) portalRotateVKey(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	var req struct {
		AppName string `json:"app_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_request", "请求体不是合法 JSON")
		return
	}
	appName := strings.TrimSpace(req.AppName)
	if appName == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_app", "app_name 必填")
		return
	}
	if !s.ensurePortalOwnsVKey(w, r, team, appName) {
		return
	}
	key, v, err := s.st.RotateVKey(r.Context(), appName)
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "rotate_vkey", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app_name":   v.AppName,
		"key":        key,
		"key_prefix": v.KeyPrefix,
	})
}

func (s *Server) portalPatchVKeyBudgets(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	var req struct {
		AppName          string  `json:"app_name"`
		BudgetDailyUSD   float64 `json:"budget_daily_usd"`
		BudgetWeeklyUSD  float64 `json:"budget_weekly_usd"`
		BudgetMonthlyUSD float64 `json:"budget_monthly_usd"`
		BudgetTotalUSD   float64 `json:"budget_total_usd"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_request", "请求体不是合法 JSON")
		return
	}
	appName := strings.TrimSpace(req.AppName)
	if appName == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_app", "app_name 必填")
		return
	}
	if req.BudgetDailyUSD < 0 || req.BudgetWeeklyUSD < 0 || req.BudgetMonthlyUSD < 0 || req.BudgetTotalUSD < 0 {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_budgets", "预算上限不能为负数")
		return
	}
	if !s.ensurePortalOwnsVKey(w, r, team, appName) {
		return
	}
	if err := s.st.UpdateVKeyBudgets(r.Context(), appName, store.VKeyBudgets{
		DailyNano:   store.USDToNano(req.BudgetDailyUSD),
		WeeklyNano:  store.USDToNano(req.BudgetWeeklyUSD),
		MonthlyNano: store.USDToNano(req.BudgetMonthlyUSD),
		TotalNano:   store.USDToNano(req.BudgetTotalUSD),
	}); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "patch_budgets", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) portalPatchVKeyMeta(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	var req struct {
		AppName string `json:"app_name"`
		Label   string `json:"label"`
		Purpose string `json:"purpose"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "invalid_request", "请求体不是合法 JSON")
		return
	}
	appName := strings.TrimSpace(req.AppName)
	if appName == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_app", "app_name 必填")
		return
	}
	if !s.ensurePortalOwnsVKey(w, r, team, appName) {
		return
	}
	// 团队门户只能改本团队内的名称与用途标签，严禁跨团队迁移。
	v, err := s.st.UpdateVKeyMeta(r.Context(), appName, team.Name, req.Label, req.Purpose)
	if err != nil {
		s.writeAPIError(w, http.StatusBadRequest, "patch_meta", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"app_name": v.AppName,
		"label":    v.Label,
		"purpose":  v.Purpose,
	})
}

func (s *Server) portalDeleteVKey(w http.ResponseWriter, r *http.Request) {
	team := portalTeamFromContext(r.Context())
	appName := strings.TrimSpace(r.URL.Query().Get("app"))
	if appName == "" {
		s.writeAPIError(w, http.StatusBadRequest, "missing_app", "app 查询参数必填")
		return
	}
	if !s.ensurePortalOwnsVKey(w, r, team, appName) {
		return
	}
	if err := s.st.DeleteVKey(r.Context(), appName); err != nil {
		s.writeAPIError(w, http.StatusNotFound, "vkey_not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
