package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

func newPortalTestServer(t *testing.T, adminToken string) (*Server, *store.Store) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "portal-http.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := New(Options{Store: st, Log: log, AdminToken: adminToken})
	return srv, st
}

func doPortalJSON(t *testing.T, h http.Handler, method, path string, body any, cookies []*http.Cookie, withCSRF bool) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.RemoteAddr = "198.51.100.10:12345"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if withCSRF {
		req.Header.Set(portalCSRFHeader, "1")
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestDualListenerIsolation(t *testing.T) {
	srv, _ := newPortalTestServer(t, "secret-admin-token")
	pubH := srv.PublicHandler()
	admH := srv.AdminHandler()

	// Public surface reports mode=portal and completely rejects /admin/api/* with 404
	rr := doPortalJSON(t, pubH, http.MethodGet, "/api/surface", nil, nil, false)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"mode":"portal"`) {
		t.Fatalf("unexpected public surface: %d %s", rr.Code, rr.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/admin/api/stats", nil)
	req.Header.Set("Authorization", "Bearer secret-admin-token")
	rr = httptest.NewRecorder()
	pubH.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("public listener must return 404 for /admin/api/*, got %d %s", rr.Code, rr.Body.String())
	}

	// Admin surface reports mode=admin, accepts /admin/api/* with token, rejects /portal/api/*
	rr = doPortalJSON(t, admH, http.MethodGet, "/api/surface", nil, nil, false)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"mode":"admin"`) {
		t.Fatalf("unexpected admin surface: %d %s", rr.Code, rr.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/admin/api/stats", nil)
	req.Header.Set("Authorization", "Bearer secret-admin-token")
	rr = httptest.NewRecorder()
	admH.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("admin listener should serve /admin/api/stats, got %d", rr.Code)
	}
	rr = doPortalJSON(t, admH, http.MethodPost, "/portal/api/login", map[string]any{"team_name": "a", "password": "b"}, nil, true)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("admin listener must return 404 for /portal/api/*, got %d", rr.Code)
	}
}

func TestTeamPortalAuthEnrollmentReplayAndIsolation(t *testing.T) {
	ctx := context.Background()
	srv, st := newPortalTestServer(t, "secret-admin-token")
	clock := time.Unix(1735689600, 0)
	srv.now = func() time.Time { return clock }

	// Setup providers, models, route, dimension, and two teams (alpha & beta)
	prov, err := st.UpsertProvider(ctx, store.Provider{
		Name: "deepseek", Kind: "openai-compat", BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-real-secret", Region: "domestic", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = st.UpsertModel(ctx, store.ModelInput{Provider: "deepseek", Name: "deepseek-chat", PriceInNano: 270, PriceOutNano: 1100})
	_, _ = st.UpsertModel(ctx, store.ModelInput{Provider: "deepseek", Name: "deepseek-reasoner", PriceInNano: 550, PriceOutNano: 2190})
	_, _ = st.UpsertRoute(ctx, store.Route{
		Name: "cn-ds", Kind: "openai-compat", Strategy: "priority", Description: "国内 DeepSeek",
		Targets: []store.RouteTarget{{ProviderName: "deepseek", ModelName: "deepseek-chat", Priority: 1, Weight: 1, Enabled: true}},
	})
	_, _ = st.UpsertDimension(ctx, store.UsageDimension{Key: "user", Label: "用户"})

	_, _ = st.UpsertTeam(ctx, store.Team{
		Name: "alpha", Description: "Alpha Team",
		Budgets: store.VKeyBudgets{
			DailyNano:   store.USDToNano(5),
			MonthlyNano: store.USDToNano(20),
		},
		AllowedModels: []string{"cn-ds", "deepseek/deepseek-chat"},
	})
	_, _ = st.UpsertTeam(ctx, store.Team{Name: "beta", Description: "Beta Team"})

	_, vkAlpha, _ := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{TeamName: "alpha", Label: "prod", Purpose: "生产"})
	_, vkBeta, _ := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{TeamName: "beta", Label: "secret", Purpose: "生产"})

	// Record usage for both teams
	_ = st.InsertUsageEvent(ctx, store.UsageEvent{
		VKeyID: vkAlpha.ID, ProviderID: prov.ID, Model: "deepseek-chat", Endpoint: "chat",
		InputTokens: 1000, OutputTokens: 500, CostNano: 1_000_000, StatusCode: 200,
		Tags: map[string]string{"user": "alice"},
	})
	_ = st.InsertUsageEvent(ctx, store.UsageEvent{
		VKeyID: vkBeta.ID, ProviderID: prov.ID, Model: "deepseek-chat", Endpoint: "chat",
		InputTokens: 9000, OutputTokens: 4000, CostNano: 9_000_000, StatusCode: 200,
		Tags: map[string]string{"user": "bob"},
	})

	admH := srv.AdminHandler()
	pubH := srv.PublicHandler()

	// 1) Admin provisions portal account for alpha -> receives initial password + TOTP secret/URI directly
	req := httptest.NewRequest(http.MethodPost, "/admin/api/teams/portal/enable", strings.NewReader(`{"team_name":"alpha"}`))
	req.Header.Set("Authorization", "Bearer secret-admin-token")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	admH.ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("admin enable portal failed: %d %s", rr.Code, rr.Body.String())
	}
	var enableResp struct {
		Password   string `json:"password"`
		TOTPSecret string `json:"totp_secret"`
		OTPAuthURI string `json:"otpauth_uri"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &enableResp)
	if enableResp.Password == "" || enableResp.TOTPSecret == "" || !strings.HasPrefix(enableResp.OTPAuthURI, "otpauth://totp/") {
		t.Fatalf("expected password + totp_secret + otpauth_uri, got %+v", enableResp)
	}

	// 2) CSRF header required on POST /portal/api/login
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/login", map[string]any{
		"team_name": "alpha", "password": enableResp.Password, "otp_code": "123456",
	}, nil, false)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF header, got %d", rr.Code)
	}

	// 3) Blank OTP is rejected immediately (no public self-enrollment flow)
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/login", map[string]any{
		"team_name": "alpha", "password": enableResp.Password, "otp_code": "",
	}, nil, true)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when otp_code is blank, got %d %s", rr.Code, rr.Body.String())
	}

	// 4) Strict 3-factor login with valid 6-digit OTP -> receives HttpOnly session cookie
	code1, _, err := store.GenerateTOTPAt(enableResp.TOTPSecret, clock)
	if err != nil {
		t.Fatal(err)
	}
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/login", map[string]any{
		"team_name": "alpha", "password": enableResp.Password, "otp_code": code1,
	}, nil, true)
	if rr.Code != 200 {
		t.Fatalf("3FA login failed: %d %s", rr.Code, rr.Body.String())
	}
	cookies := rr.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != portalCookieName || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly %s cookie, got %+v", portalCookieName, cookies)
	}

	// 5) Replay of same 30s-window OTP is blocked; next 30s-window succeeds
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/login", map[string]any{
		"team_name": "alpha", "password": enableResp.Password, "otp_code": code1,
	}, nil, true)
	if rr.Code != http.StatusUnauthorized || !strings.Contains(rr.Body.String(), "已使用") {
		t.Fatalf("expected replay rejection, got %d %s", rr.Code, rr.Body.String())
	}
	clock = clock.Add(30 * time.Second)
	code2, _, _ := store.GenerateTOTPAt(enableResp.TOTPSecret, clock)
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/login", map[string]any{
		"team_name": "alpha", "password": enableResp.Password, "otp_code": code2,
	}, nil, true)
	if rr.Code != 200 {
		t.Fatalf("login with next step OTP failed: %d %s", rr.Code, rr.Body.String())
	}
	cookies = rr.Result().Cookies()

	// 6) Strict Team Isolation Checks:
	// 6a. /portal/api/stats ignores ?team=beta and only returns alpha's 1 request
	rr = doPortalJSON(t, pubH, http.MethodGet, "/portal/api/stats?team=beta", nil, cookies, false)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"requests":1`) {
		t.Fatalf("expected only alpha stats (requests=1), got %d %s", rr.Code, rr.Body.String())
	}
	// 6b. /portal/api/usage?by=dim:user&team=beta only shows alice, never bob
	rr = doPortalJSON(t, pubH, http.MethodGet, "/portal/api/usage?by=dim:user&team=beta", nil, cookies, false)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "alice") || strings.Contains(rr.Body.String(), "bob") {
		t.Fatalf("dimension usage leaked beta data: %d %s", rr.Code, rr.Body.String())
	}
	// 6c. /portal/api/vkeys only lists alpha's keys, never beta's
	rr = doPortalJSON(t, pubH, http.MethodGet, "/portal/api/vkeys", nil, cookies, false)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "alpha/prod") || strings.Contains(rr.Body.String(), "beta/secret") {
		t.Fatalf("vkeys leaked beta data: %d %s", rr.Code, rr.Body.String())
	}
	// 6d. /portal/api/models respects alpha ACL (cn-ds + deepseek/deepseek-chat only; no deepseek-reasoner, no sk-real-secret!)
	rr = doPortalJSON(t, pubH, http.MethodGet, "/portal/api/models", nil, cookies, false)
	body := rr.Body.String()
	if rr.Code != 200 || !strings.Contains(body, "cn-ds") || !strings.Contains(body, "deepseek/deepseek-chat") ||
		strings.Contains(body, "deepseek-reasoner") || strings.Contains(body, "sk-real-secret") {
		t.Fatalf("models endpoint ACL/secret violation: %d %s", rr.Code, body)
	}
	// 6e. Cross-team IDOR attempts on beta/secret MUST fail with 404
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/vkeys/rotate", map[string]any{"app_name": "beta/secret"}, cookies, true)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("cross-team rotate must return 404, got %d", rr.Code)
	}
	rr = doPortalJSON(t, pubH, http.MethodDelete, "/portal/api/vkeys?app=beta/secret", nil, cookies, true)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("cross-team delete must return 404, got %d", rr.Code)
	}
	// 6f. Dimensions are strictly read-only for teams
	rr = doPortalJSON(t, pubH, http.MethodPut, "/portal/api/dimensions", map[string]any{"key": "hack", "label": "Hack"}, cookies, true)
	if rr.Code == 200 || rr.Code == 201 {
		t.Fatalf("team portal must not allow creating dimensions, got %d", rr.Code)
	}

	// 7) Team self-service key creation succeeds; self-service password change & totp confirm are disabled (404/405)
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/vkeys", map[string]any{
		"label": "staging", "purpose": "测试", "budget_daily_usd": 5,
	}, cookies, true)
	if rr.Code != http.StatusCreated || !strings.Contains(rr.Body.String(), `"app_name":"alpha/staging"`) {
		t.Fatalf("portal create vkey failed: %d %s", rr.Code, rr.Body.String())
	}
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/password", map[string]any{
		"current_password": enableResp.Password, "new_password": "NewTeamPass-2026!", "otp_code": "123456",
	}, cookies, true)
	if rr.Code != http.StatusNotFound && rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("team self password change must not be available, got %d", rr.Code)
	}

	// Admin resets TOTP -> returns new secret/URI and revokes old session
	req = httptest.NewRequest(http.MethodPost, "/admin/api/teams/portal/reset-totp", strings.NewReader(`{"team_name":"alpha"}`))
	req.Header.Set("Authorization", "Bearer secret-admin-token")
	req.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	admH.ServeHTTP(rr, req)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"totp_secret"`) {
		t.Fatalf("admin reset-totp failed: %d %s", rr.Code, rr.Body.String())
	}
	// Old cookie is immediately invalidated after TOTP reset
	rr = doPortalJSON(t, pubH, http.MethodGet, "/portal/api/me", nil, cookies, false)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected old cookie invalidated after TOTP reset, got %d", rr.Code)
	}

	// 8) Brute-force rate limiting triggers 429 after 5 wrong attempts
	for i := 0; i < 5; i++ {
		rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/login", map[string]any{
			"team_name": "alpha", "password": "wrong-password", "otp_code": "000000",
		}, nil, true)
		if rr.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, rr.Code)
		}
	}
	rr = doPortalJSON(t, pubH, http.MethodPost, "/portal/api/login", map[string]any{
		"team_name": "alpha", "password": enableResp.Password, "otp_code": "000000",
	}, nil, true)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after 5 failed attempts, got %d %s", rr.Code, rr.Body.String())
	}
}
