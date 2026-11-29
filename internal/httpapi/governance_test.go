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

func TestVKeyRPMLimitAndBudgetEnforcement(t *testing.T) {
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

	// 1. Test RPM limit = 2
	vkeyRPM, _, err := st.CreateVKey(ctx, "rpm-app")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateVKeyLimits(ctx, "rpm-app", 0, "monthly", 2); err != nil {
		t.Fatal(err)
	}

	callChat := func(vk string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions",
			strings.NewReader(`{"model":"mock/m1","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+vk)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	for i := 0; i < 2; i++ {
		r := callChat(vkeyRPM)
		r.Body.Close()
		if r.StatusCode != 200 {
			t.Fatalf("第 %d 次请求期望 200，实际 %d", i+1, r.StatusCode)
		}
	}
	r3 := callChat(vkeyRPM)
	r3.Body.Close()
	if r3.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("第 3 次请求期望 429，实际 %d", r3.StatusCode)
	}
	if r3.Header.Get("Retry-After") == "" {
		t.Fatalf("429 响应缺少 Retry-After 头")
	}

	// 2. Test Budget limit = $1.00 (1st call spends $1.00, 2nd call blocked with 402)
	vkeyBudget, _, err := st.CreateVKey(ctx, "budget-app")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateVKeyLimits(ctx, "budget-app", store.USDToNano(1.0), "monthly", 0); err != nil {
		t.Fatal(err)
	}
	b1 := callChat(vkeyBudget)
	b1.Body.Close()
	if b1.StatusCode != 200 {
		t.Fatalf("预算内首次请求期望 200，实际 %d", b1.StatusCode)
	}
	b2 := callChat(vkeyBudget)
	b2.Body.Close()
	if b2.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("超预算后请求期望 402，实际 %d", b2.StatusCode)
	}

	// 3. Test Admin PATCH /admin/api/vkeys/limits lifts budget to $5.00
	patchReq, _ := http.NewRequest(http.MethodPatch, ts.URL+"/admin/api/vkeys/limits",
		strings.NewReader(`{"app_name":"budget-app","budget_usd":5.0,"budget_period":"monthly","rpm_limit":0}`))
	patchReq.Header.Set("Authorization", "Bearer admin-secret")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	patchResp.Body.Close()
	if patchResp.StatusCode != 200 {
		t.Fatalf("PATCH /admin/api/vkeys/limits 期望 200，实际 %d", patchResp.StatusCode)
	}
	b3 := callChat(vkeyBudget)
	b3.Body.Close()
	if b3.StatusCode != 200 {
		t.Fatalf("提额后请求期望 200，实际 %d", b3.StatusCode)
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
	vk, _, _ := st.CreateVKey(ctx, "claude-code")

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
	egVKey, _, _ := egSt.CreateVKey(ctx, "primary-node")

	// Primary node cascading to egress
	prSt, primary := newTestServer(t, func(o *Options) {
		o.EgressURL = egress.URL
		o.EgressKey = egVKey
	})
	prSt.UpsertProvider(ctx, store.Provider{
		Name: "gemini", Kind: "gemini", BaseURL: "http://placeholder.invalid/v1beta", APIKey: "placeholder", Region: "overseas", Enabled: true,
	})
	prSt.UpsertModel(ctx, store.ModelInput{Provider: "gemini", Name: "gemini-decision-1"})
	prVKey, _, _ := prSt.CreateVKey(ctx, "decision-app")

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
