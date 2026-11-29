package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestLastUsedAtThrottleAndConcurrentAuth(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "throttle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}

	var curSec atomic.Int64
	curSec.Store(time.Now().Unix())

	srv := New(Options{
		Store: st,
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	srv.now = func() time.Time { return time.Unix(curSec.Load(), 0) }

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	if _, err := st.UpsertTeam(context.Background(), store.Team{Name: "ops"}); err != nil {
		t.Fatal(err)
	}
	vk, _, err := st.CreateVKey(context.Background(), "ops", "throttle-app")
	if err != nil {
		t.Fatal(err)
	}

	doModels := func() int {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+vk)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("请求失败: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if code := doModels(); code != 200 {
		t.Fatalf("首次请求期望 200，实际 %d", code)
	}
	// 等待首次异步 TouchLastUsed 落盘
	var firstTouch int64
	for i := 0; i < 50; i++ {
		v, err := st.FindVKeyByHash(context.Background(), store.HashVKey(vk))
		if err == nil && v.LastUsedAt > 0 {
			firstTouch = v.LastUsedAt
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if firstTouch == 0 {
		t.Fatalf("首次认证后 last_used_at 未落盘")
	}

	// 短时间内高频并发 20 次认证：全部成功、无 SQLITE_BUSY，且 60 秒内不再次写盘
	time.Sleep(15 * time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code := doModels(); code != 200 {
				t.Errorf("并发请求期望 200，实际 %d", code)
			}
		}()
	}
	wg.Wait()
	time.Sleep(30 * time.Millisecond)

	vAfter, err := st.FindVKeyByHash(context.Background(), store.HashVKey(vk))
	if err != nil {
		t.Fatal(err)
	}
	if vAfter.LastUsedAt != firstTouch {
		t.Fatalf("60 秒内重复认证不应再次写入 last_used_at: first=%d after=%d", firstTouch, vAfter.LastUsedAt)
	}

	// 时钟推进 61 秒后应允许再次写盘
	curSec.Add(61)
	if code := doModels(); code != 200 {
		t.Fatalf("窗口外请求期望 200，实际 %d", code)
	}
	updated := false
	for i := 0; i < 50; i++ {
		v, err := st.FindVKeyByHash(context.Background(), store.HashVKey(vk))
		if err == nil && v.LastUsedAt > firstTouch {
			updated = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !updated {
		t.Fatalf("超过 60 秒后 last_used_at 未更新")
	}
}

func TestHTTPAPICircuitBreakerAndRetry(t *testing.T) {
	var mode atomic.Int32 // 0=502, 1=400, 2=200, 3=hijack-once-then-200
	var hits atomic.Int32
	var hijackDone atomic.Bool

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch mode.Load() {
		case 0:
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, `{"error":"upstream 502"}`)
		case 1:
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"bad request"}`)
		case 2:
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"ok","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
		case 3:
			if hijackDone.CompareAndSwap(false, true) {
				hj := w.(http.Hijacker)
				conn, _, err := hj.Hijack()
				if err == nil {
					conn.Close()
				}
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"retry-ok","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`)
		}
	}))
	defer upstream.Close()

	st, ts := newTestServer(t, func(o *Options) {
		o.CBThreshold = 3
		o.CBCooldown = 120 * time.Millisecond
		o.RetryMax = 1
		o.RetryBackoff = 10 * time.Millisecond
	})
	ctx := context.Background()
	st.UpsertProvider(ctx, store.Provider{
		Name: "flaky", Kind: "openai-compat", BaseURL: upstream.URL, APIKey: "sk-up", Region: "domestic", Enabled: true,
	})
	st.UpsertModel(ctx, store.ModelInput{Provider: "flaky", Name: "m1"})
	st.UpsertTeam(ctx, store.Team{Name: "ops"})
	vk, _, err := st.CreateVKey(ctx, "ops", "cb-app")
	if err != nil {
		t.Fatal(err)
	}

	call := func() (int, string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions",
			strings.NewReader(`{"model":"flaky/m1","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+vk)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1. 连续 5 次 400 绝不触发熔断
	mode.Store(1)
	for i := 0; i < 5; i++ {
		code, _ := call()
		if code != http.StatusBadRequest {
			t.Fatalf("期望透传 400，实际 %d", code)
		}
	}

	// 2. 连续 3 次 502 触发熔断
	mode.Store(0)
	for i := 0; i < 3; i++ {
		code, _ := call()
		if code != http.StatusBadGateway {
			t.Fatalf("第 %d 次期望透传 502，实际 %d", i+1, code)
		}
	}
	hitsBeforeOpen := hits.Load()

	// 第 4 次直接 503 provider_circuit_open，不触达上游
	code, body := call()
	if code != http.StatusServiceUnavailable {
		t.Fatalf("熔断后期望 503，实际 %d: %s", code, body)
	}
	var errResp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal([]byte(body), &errResp)
	if errResp.Error.Code != "provider_circuit_open" {
		t.Fatalf("期望 code=provider_circuit_open，实际 %q (%s)", errResp.Error.Code, body)
	}
	if hits.Load() != hitsBeforeOpen {
		t.Fatalf("熔断打开后不应触达上游")
	}

	// 3. 冷却后半开探测成功恢复
	mode.Store(2)
	time.Sleep(150 * time.Millisecond)
	code, body = call()
	if code != http.StatusOK {
		t.Fatalf("冷却后半开探测期望 200，实际 %d: %s", code, body)
	}

	// 4. 首字节前断连自动重试 1 次成功
	mode.Store(3)
	code, body = call()
	if code != http.StatusOK || !strings.Contains(body, "retry-ok") {
		t.Fatalf("首字节前断连重试期望 200 retry-ok，实际 %d: %s", code, body)
	}
}

func TestAdminUsageExportCSV(t *testing.T) {
	st, ts := newTestServer(t)
	ctx := context.Background()

	p, err := st.UpsertProvider(ctx, store.Provider{
		Name: "openai", Kind: "openai-compat", BaseURL: "https://x/v1", APIKey: "sk-x", Region: "overseas", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{Name: "ops"}); err != nil {
		t.Fatal(err)
	}
	_, vk, err := st.CreateVKey(ctx, "ops", "export-app")
	if err != nil {
		t.Fatal(err)
	}
	errMsg := "rate limit, \"retry\"\nsoon"
	if err := st.InsertUsageEvent(ctx, store.UsageEvent{
		VKeyID: vk.ID, ProviderID: p.ID, Model: "openai/gpt-5", Endpoint: "chat",
		InputTokens: 500, OutputTokens: 100, StatusCode: 429, DurationMs: 88,
		CostNano: 1234567, ErrorMsg: errMsg,
	}); err != nil {
		t.Fatal(err)
	}

	// 未携带管理令牌应被 401 拒绝
	unauth, err := http.Get(ts.URL + "/admin/api/usage/export?since=30d&format=csv")
	if err != nil {
		t.Fatal(err)
	}
	unauth.Body.Close()
	if unauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("未认证期望 401，实际 %d", unauth.StatusCode)
	}

	// 携带管理令牌导出 CSV
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/admin/api/usage/export?since=30d&format=csv", nil)
	req.Header.Set("Authorization", "Bearer admin-secret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("导出期望 200，实际 %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type 不符: %q", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, "veyra-usage.csv") {
		t.Fatalf("Content-Disposition 不符: %q", cd)
	}

	recs, err := csv.NewReader(resp.Body).ReadAll()
	if err != nil {
		t.Fatalf("解析响应 CSV 失败: %v", err)
	}
	if len(recs) != 2 {
		t.Fatalf("期望 2 行（表头+1数据），实际 %d", len(recs))
	}
	if recs[1][1] != "ops/export-app" || recs[1][2] != "openai" || recs[1][9] != "0.001234567" || recs[1][10] != errMsg {
		t.Fatalf("CSV 内容不符: %#v", recs[1])
	}
}
