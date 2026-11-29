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

	"github.com/Ciryanna/Veyra/internal/store"
)

func newTestServer(t *testing.T, opts ...func(*Options)) (*store.Store, *httptest.Server) {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	o := Options{
		Store:      st,
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		AdminToken: "admin-secret",
	}
	for _, fn := range opts {
		fn(&o)
	}
	ts := httptest.NewServer(New(o).Handler())
	t.Cleanup(ts.Close)
	return st, ts
}

func TestVKeyComposableBudgetsAndRotation(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"1","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":0}}`)
	}))
	defer upstream.Close()

	st, ts := newTestServer(t)
	ctx := context.Background()
	if _, err := st.UpsertProvider(ctx, store.Provider{
		Name: "mock", Kind: "openai-compat", BaseURL: upstream.URL, APIKey: "sk-up", Region: "domestic", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	// $1000/Mtok => 1000 tokens = $1.00
	if _, err := st.UpsertModel(ctx, store.ModelInput{
		Provider: "mock", Name: "m1", PriceInNano: store.USDPerMtokToNano(1000),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{Name: "ops"}); err != nil {
		t.Fatal(err)
	}

	adminDo := func(method, path, body string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer admin-secret")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. 不允许签发孤立 Key（未传 team_name 返回 400）
	orphanResp := adminDo(http.MethodPost, "/admin/api/vkeys", `{"label":"orphan"}`)
	orphanResp.Body.Close()
	if orphanResp.StatusCode != 400 {
		t.Fatalf("孤立 Key 期望 400，实际 %d", orphanResp.StatusCode)
	}

	// 2. 同时配置每日($1)、每周($2)、每月($3)、累计($4)四维预算
	vkeyBudget, _, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "ops", Label: "budget-app", Purpose: "生产",
		Budgets: store.VKeyBudgets{
			DailyNano:   store.USDToNano(1.0),
			WeeklyNano:  store.USDToNano(2.0),
			MonthlyNano: store.USDToNano(3.0),
			TotalNano:   store.USDToNano(4.0),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	callChat := func(vk string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions",
			strings.NewReader(`{"model":"mock/m1","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+vk)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 第 1 次成功（累计花费 $1.00），第 2 次触发每日上限($1)
	if code, body := callChat(vkeyBudget); code != 200 {
		t.Fatalf("预算内首次请求期望 200，实际 %d: %s", code, body)
	}
	if code, body := callChat(vkeyBudget); code != http.StatusPaymentRequired || !strings.Contains(body, "每日") {
		t.Fatalf("超每日预算期望 402 每日，实际 %d: %s", code, body)
	}

	// 仅放开每日上限（保留每周 $2），第 2 次应成功（累计 $2），第 3 次触发每周上限($2)
	p1 := adminDo(http.MethodPatch, "/admin/api/vkeys/budgets",
		`{"app_name":"ops/budget-app","budget_daily_usd":0,"budget_weekly_usd":2.0,"budget_monthly_usd":3.0,"budget_total_usd":4.0}`)
	p1.Body.Close()
	if p1.StatusCode != 200 {
		t.Fatalf("PATCH /admin/api/vkeys/budgets 期望 200，实际 %d", p1.StatusCode)
	}
	if code, body := callChat(vkeyBudget); code != 200 {
		t.Fatalf("放开每日上限后期望 200，实际 %d: %s", code, body)
	}
	if code, body := callChat(vkeyBudget); code != http.StatusPaymentRequired || !strings.Contains(body, "每周") {
		t.Fatalf("超每周预算期望 402 每周，实际 %d: %s", code, body)
	}

	// 放开全部预算到 $10 后，原地轮换 Key：旧 Key 立刻 401，新 Key 正常放行
	p2 := adminDo(http.MethodPatch, "/admin/api/vkeys/budgets",
		`{"app_name":"ops/budget-app","budget_daily_usd":0,"budget_weekly_usd":0,"budget_monthly_usd":0,"budget_total_usd":10.0}`)
	p2.Body.Close()
	rotResp := adminDo(http.MethodPost, "/admin/api/vkeys/rotate", `{"app_name":"ops/budget-app"}`)
	defer rotResp.Body.Close()
	if rotResp.StatusCode != 200 {
		b, _ := io.ReadAll(rotResp.Body)
		t.Fatalf("POST /admin/api/vkeys/rotate 期望 200，实际 %d: %s", rotResp.StatusCode, string(b))
	}
	var rotOut struct {
		Key string `json:"key"`
	}
	_ = json.NewDecoder(rotResp.Body).Decode(&rotOut)
	if rotOut.Key == "" || rotOut.Key == vkeyBudget {
		t.Fatalf("轮换应返回全新密钥: %+v", rotOut)
	}
	if code, _ := callChat(vkeyBudget); code != http.StatusUnauthorized {
		t.Fatalf("轮换后旧 Key 期望 401，实际 %d", code)
	}
	if code, body := callChat(rotOut.Key); code != 200 {
		t.Fatalf("轮换后新 Key 期望 200，实际 %d: %s", code, body)
	}
}

func TestAnthropicBetaHeaderPassthrough(t *testing.T) {
	var gotBeta, gotVer string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBeta = r.Header.Get("anthropic-beta")
		gotVer = r.Header.Get("anthropic-version")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","usage":{"input_tokens":10,"output_tokens":5}}`)
	}))
	defer upstream.Close()

	st, ts := newTestServer(t)
	ctx := context.Background()
	st.UpsertProvider(ctx, store.Provider{
		Name: "anthropic", Kind: "anthropic", BaseURL: upstream.URL, APIKey: "sk-ant", Region: "domestic", Enabled: true,
	})
	st.UpsertModel(ctx, store.ModelInput{Provider: "anthropic", Name: "claude-sonnet-4-5"})
	st.UpsertTeam(ctx, store.Team{Name: "default"})
	vk, _, _ := st.CreateVKey(ctx, "default", "claude-code")

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/messages",
		strings.NewReader(`{"model":"anthropic/claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("x-api-key", vk)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Add("anthropic-beta", "prompt-caching-2024-07-31")
	req.Header.Add("anthropic-beta", "interleaved-thinking-2025-05-14")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("期望 200，实际 %d", resp.StatusCode)
	}
	if gotVer != "2023-06-01" {
		t.Fatalf("anthropic-version 不匹配: %q", gotVer)
	}
	if gotBeta != "prompt-caching-2024-07-31,interleaved-thinking-2025-05-14" {
		t.Fatalf("anthropic-beta 未正确透传: %q", gotBeta)
	}
}

func TestGeminiDecisionsEndpointAndCascade(t *testing.T) {
	var gotPath, gotKey, gotModel string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-goog-api-key")
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		gotModel, _ = m["model"].(string)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"answers":[{"probability":0.969}],"usageMetadata":{"promptTokenCount":500,"candidatesTokenCount":0}}`)
	}))
	defer upstream.Close()

	// Egress node
	egSt, egress := newTestServer(t)
	ctx := context.Background()
	egSt.UpsertProvider(ctx, store.Provider{
		Name: "gemini", Kind: "gemini", BaseURL: upstream.URL + "/v1beta", APIKey: "real-gemini-key", Region: "overseas", Enabled: true,
	})
	egSt.UpsertModel(ctx, store.ModelInput{
		Provider: "gemini", Name: "gemini-decision-1", PriceInNano: store.USDPerMtokToNano(0.10),
	})
	egSt.UpsertTeam(ctx, store.Team{Name: "nodes"})
	egVKey, _, _ := egSt.CreateVKey(ctx, "nodes", "primary-node")

	// Primary node cascading to egress
	prSt, primary := newTestServer(t, func(o *Options) {
		o.EgressURL = egress.URL
		o.EgressKey = egVKey
	})
	prSt.UpsertProvider(ctx, store.Provider{
		Name: "gemini", Kind: "gemini", BaseURL: "http://placeholder.invalid/v1beta", APIKey: "placeholder", Region: "overseas", Enabled: true,
	})
	prSt.UpsertModel(ctx, store.ModelInput{Provider: "gemini", Name: "gemini-decision-1"})
	prSt.UpsertTeam(ctx, store.Team{Name: "apps"})
	prVKey, _, _ := prSt.CreateVKey(ctx, "apps", "decision-app")

	// Call via /v1/decisions (Bifrost-compatible path) on primary
	body := bytes.NewBufferString(`{"model":"gemini/gemini-decision-1","state":"test","questions":["ok?"]}`)
	req, _ := http.NewRequest(http.MethodPost, primary.URL+"/v1/decisions", body)
	req.Header.Set("x-goog-api-key", prVKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("期望 200，实际 %d: %s", resp.StatusCode, string(b))
	}
	if gotPath != "/v1beta/decisions" {
		t.Fatalf("上游路径期望 /v1beta/decisions，实际 %q", gotPath)
	}
	if gotKey != "real-gemini-key" {
		t.Fatalf("上游 key 期望 real-gemini-key，实际 %q", gotKey)
	}
	if gotModel != "gemini-decision-1" {
		t.Fatalf("发往上游的 model 应剥离前缀，实际 %q", gotModel)
	}
	rows, err := egSt.UsageByVKey(ctx, 0, 0)
	if err != nil || len(rows) != 1 || rows[0].InputTokens != 500 || rows[0].CostNano != 500*100 {
		t.Fatalf("egress 记账异常: %+v, err=%v", rows, err)
	}
}
