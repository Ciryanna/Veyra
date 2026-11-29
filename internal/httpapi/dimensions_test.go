package httpapi

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestUsageDimensionsCaptureStripAggregateAndExport(t *testing.T) {
	var mu sync.Mutex
	var leakedHeaders []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		for k := range r.Header {
			if strings.HasPrefix(strings.ToLower(k), "x-veyra-") {
				leakedHeaders = append(leakedHeaders, k)
			}
		}
		mu.Unlock()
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
	if _, err := st.UpsertModel(ctx, store.ModelInput{
		Provider: "mock", Name: "m1", PriceInNano: store.USDPerMtokToNano(1000), // 1000 tok = $1.00
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{Name: "app-a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{Name: "app-b"}); err != nil {
		t.Fatal(err)
	}
	vkA, _, err := st.CreateVKey(ctx, "app-a", "prod")
	if err != nil {
		t.Fatal(err)
	}
	vkB, _, err := st.CreateVKey(ctx, "app-b", "prod")
	if err != nil {
		t.Fatal(err)
	}

	adminDo := func(method, path, body string) (int, string) {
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
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// 1. 登记两个维度：user 与 feature；非法/保留维度名应返回 400
	if code, body := adminDo(http.MethodPut, "/admin/api/dimensions", `{"key":"team","label":"冲突"}`); code != 400 {
		t.Fatalf("保留维度名期望 400，实际 %d: %s", code, body)
	}
	if code, body := adminDo(http.MethodPut, "/admin/api/dimensions", `{"key":"user","label":"客户","description":"终端用户 ID"}`); code != 200 {
		t.Fatalf("登记 user 维度失败: %d %s", code, body)
	}
	if code, body := adminDo(http.MethodPut, "/admin/api/dimensions", `{"key":"feature","label":"功能模块"}`); code != 200 {
		t.Fatalf("登记 feature 维度失败: %d %s", code, body)
	}

	callChat := func(vk string, extraHeaders map[string]string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions",
			bytes.NewBufferString(`{"model":"mock/m1","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+vk)
		req.Header.Set("Content-Type", "application/json")
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("推理期望 200，实际 %d: %s", resp.StatusCode, string(b))
		}
	}

	// 2. 发起 4 笔调用：
	// - app-a: alice (grading), alice (chat), 未标记 (chat)
	// - app-b: bob (grading) + 未登记头 X-Veyra-Secret（必须被剥离且不入库）
	callChat(vkA, map[string]string{"X-Veyra-User": "alice", "X-Veyra-Feature": "grading", "X-Veyra-Secret": "should-not-leak"})
	callChat(vkA, map[string]string{"x-veyra-user": "alice", "x-veyra-feature": "chat"})
	callChat(vkA, map[string]string{"X-Veyra-Feature": "chat"})
	callChat(vkB, map[string]string{"X-Veyra-User": "bob", "X-Veyra-Feature": "grading"})

	// 确认上游未收到任何 X-Veyra-* 请求头
	mu.Lock()
	if len(leakedHeaders) != 0 {
		t.Fatalf("X-Veyra-* 请求头泄露到上游: %v", leakedHeaders)
	}
	mu.Unlock()

	// 3. 按 user 维度全量聚合：alice (2 req, $2), bob (1 req, $1), (未标记) (1 req, $1)
	code, body := adminDo(http.MethodGet, "/admin/api/usage?by=dim:user", "")
	if code != 200 {
		t.Fatalf("GET usage?by=dim:user 期望 200，实际 %d: %s", code, body)
	}
	var userRows []struct {
		Label    string  `json:"label"`
		Requests int64   `json:"requests"`
		CostUSD  float64 `json:"cost_usd"`
	}
	if err := json.Unmarshal([]byte(body), &userRows); err != nil {
		t.Fatal(err)
	}
	if len(userRows) != 3 || userRows[0].Label != "alice" || userRows[0].Requests != 2 || userRows[0].CostUSD != 2.0 {
		t.Fatalf("按 user 聚合结果不符: %+v", userRows)
	}

	// 4. 叠加团队筛选 + 维度下钻：team=app-a & dim_key=user & dim_value=alice -> 2 req, $2
	code, statsBody := adminDo(http.MethodGet, "/admin/api/stats?team=app-a&dim_key=user&dim_value=alice", "")
	if code != 200 || !strings.Contains(statsBody, `"requests":2`) || !strings.Contains(statsBody, `"cost_usd":2`) {
		t.Fatalf("叠加团队与维度筛选 stats 异常: %d %s", code, statsBody)
	}
	code, featBody := adminDo(http.MethodGet, "/admin/api/usage?by=dim:feature&team=app-a&dim_key=user&dim_value=alice", "")
	if code != 200 || !strings.Contains(featBody, `"grading"`) || !strings.Contains(featBody, `"chat"`) {
		t.Fatalf("下钻后按 feature 聚合异常: %d %s", code, featBody)
	}

	// 5. CSV 导出应自动追加 dim_feature 与 dim_user 列（按 key 升序）
	code, csvBody := adminDo(http.MethodGet, "/admin/api/usage/export?team=app-a&dim_key=user&dim_value=alice&format=csv", "")
	if code != 200 {
		t.Fatalf("导出 CSV 期望 200，实际 %d: %s", code, csvBody)
	}
	recs, err := csv.NewReader(strings.NewReader(csvBody)).ReadAll()
	if err != nil || len(recs) != 3 { // 1 header + 2 rows for alice
		t.Fatalf("导出 CSV 行数异常: err=%v rows=%d body=%q", err, len(recs), csvBody)
	}
	header := strings.Join(recs[0], ",")
	if !strings.HasSuffix(header, ",dim_feature,dim_user") {
		t.Fatalf("CSV 表头应包含 dim_feature,dim_user，实际: %s", header)
	}
	if recs[1][len(recs[1])-1] != "alice" || recs[2][len(recs[2])-1] != "alice" {
		t.Fatalf("CSV dim_user 列值不符: %#v", recs)
	}

	// 6. 禁用 user 维度后，新请求不再记录 user 标签
	if code, body := adminDo(http.MethodPatch, "/admin/api/dimensions/enabled", `{"key":"user","enabled":false}`); code != 200 {
		t.Fatalf("禁用 user 维度失败: %d %s", code, body)
	}
	callChat(vkB, map[string]string{"X-Veyra-User": "charlie"})
	code, body = adminDo(http.MethodGet, "/admin/api/usage?by=dim:user", "")
	if strings.Contains(body, "charlie") {
		t.Fatalf("禁用维度后不应再采集 charlie: %s", body)
	}
}
