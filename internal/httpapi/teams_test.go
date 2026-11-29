package httpapi

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestTeamsSharedBudgetAndAdminEndpoints(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"1","choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":0}}`)
	}))
	defer upstream.Close()

	st, ts := newTestServer(t)
	ctx := t.Context()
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

	adminDo := func(method, path, body string) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, rdr)
		req.Header.Set("Authorization", "Bearer admin-secret")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. 创建 alpha（同时配置每日 $1.00 / 每周 $2.00 / 每月 $10.00 / 累计 $20.00 四维预算）与 beta（不限）团队
	r := adminDo(http.MethodPut, "/admin/api/teams",
		`{"name":"alpha","description":"业务组A","budget_daily_usd":1.0,"budget_weekly_usd":2.0,"budget_monthly_usd":10.0,"budget_total_usd":20.0}`)
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("PUT /admin/api/teams alpha 期望 200，实际 %d", r.StatusCode)
	}
	r = adminDo(http.MethodPut, "/admin/api/teams",
		`{"name":"beta","description":"业务组B"}`)
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("PUT /admin/api/teams beta 期望 200，实际 %d", r.StatusCode)
	}

	// 2. 在 alpha 下签发 prod 与 test，在 beta 下也签发 prod（验证跨团队同名允许）
	createKey := func(payload string) string {
		t.Helper()
		resp := adminDo(http.MethodPost, "/admin/api/vkeys", payload)
		defer resp.Body.Close()
		if resp.StatusCode != 201 {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("创建 vkey 期望 201，实际 %d: %s", resp.StatusCode, string(b))
		}
		var out struct {
			Key string `json:"key"`
		}
		json.NewDecoder(resp.Body).Decode(&out)
		return out.Key
	}
	alphaProdKey := createKey(`{"team_name":"alpha","label":"prod","purpose":"生产"}`)
	alphaTestKey := createKey(`{"team_name":"alpha","label":"test","purpose":"测试"}`)
	betaProdKey := createKey(`{"team_name":"beta","label":"prod","purpose":"生产"}`)

	callChat := func(vk string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions",
			bytes.NewBufferString(`{"model":"mock/m1","messages":[{"role":"user","content":"hi"}]}`))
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

	// 3. alpha/prod 消耗 $1.00 后，同团队的 alpha/test 应被每日总预算拦下（402 team_budget_exceeded）
	if code, body := callChat(alphaProdKey); code != 200 {
		t.Fatalf("alpha/prod 首次请求期望 200，实际 %d: %s", code, body)
	}
	if code, body := callChat(alphaTestKey); code != http.StatusPaymentRequired || !strings.Contains(body, "team_budget_exceeded") || !strings.Contains(body, "每日") {
		t.Fatalf("alpha/test 超团队每日预算期望 402 team_budget_exceeded，实际 %d: %s", code, body)
	}
	// beta/prod 不受 alpha 团队预算影响
	if code, body := callChat(betaProdKey); code != 200 {
		t.Fatalf("beta/prod 请求期望 200，实际 %d: %s", code, body)
	}

	// 4. 调高 alpha 每日预算至 $5.00（保留每周 $2.00）：第 2 次成功，累计达 $2.00 后第 3 次被每周预算拦下
	r = adminDo(http.MethodPut, "/admin/api/teams",
		`{"name":"alpha","description":"业务组A","budget_daily_usd":5.0,"budget_weekly_usd":2.0,"budget_monthly_usd":10.0,"budget_total_usd":20.0}`)
	r.Body.Close()
	if code, body := callChat(alphaTestKey); code != 200 {
		t.Fatalf("提额每日后 alpha/test 期望 200，实际 %d: %s", code, body)
	}
	if code, body := callChat(alphaTestKey); code != http.StatusPaymentRequired || !strings.Contains(body, "team_budget_exceeded") || !strings.Contains(body, "每周") {
		t.Fatalf("alpha/test 超团队每周预算期望 402 team_budget_exceeded，实际 %d: %s", code, body)
	}

	// 5. 验证按团队统计、团队下钻 stats/usage/export CSV
	usageResp := adminDo(http.MethodGet, "/admin/api/usage?by=team", "")
	defer usageResp.Body.Close()
	var teamUsage []struct {
		Label    string  `json:"label"`
		Requests int64   `json:"requests"`
		CostUSD  float64 `json:"cost_usd"`
	}
	json.NewDecoder(usageResp.Body).Decode(&teamUsage)
	if len(teamUsage) != 2 || teamUsage[0].Label != "alpha" || teamUsage[0].Requests != 2 {
		t.Fatalf("GET /admin/api/usage?by=team 结果异常: %+v", teamUsage)
	}

	csvResp := adminDo(http.MethodGet, "/admin/api/usage/export?team=alpha&format=csv", "")
	defer csvResp.Body.Close()
	recs, err := csv.NewReader(csvResp.Body).ReadAll()
	if err != nil || len(recs) != 3 { // 1 header + 2 rows for alpha
		t.Fatalf("按团队导出 CSV 异常: err=%v rows=%d", err, len(recs))
	}

	// 6. 团队下仍有 Key 时 DELETE /admin/api/teams 返回 409 team_has_keys
	delResp := adminDo(http.MethodDelete, "/admin/api/teams?name=alpha", "")
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusConflict {
		t.Fatalf("删除含 Key 的团队期望 409，实际 %d", delResp.StatusCode)
	}
}
