package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Ciryanna/Veyra/internal/store"
)

func TestStrictWhitelistRoutesFailoverAndTeamACL(t *testing.T) {
	var p1Status atomic.Int32
	p1Status.Store(200)
	var p1Hits, p2Hits atomic.Int32

	up1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p1Hits.Add(1)
		code := int(p1Status.Load())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if code == 200 {
			io.WriteString(w, `{"id":"u1","choices":[{"message":{"content":"from-p1"}}],"usage":{"prompt_tokens":100,"completion_tokens":50}}`)
		} else {
			io.WriteString(w, `{"error":"upstream failed"}`)
		}
	}))
	defer up1.Close()

	up2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p2Hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"u2","choices":[{"message":{"content":"from-p2"}}],"usage":{"prompt_tokens":100,"completion_tokens":50}}`)
	}))
	defer up2.Close()

	st, ts := newTestServer(t)
	ctx := t.Context()

	// 两个同协议 provider，各自配置严格白名单与不同单价
	st.UpsertProvider(ctx, store.Provider{
		Name: "ds-official", Kind: "openai-compat", BaseURL: up1.URL + "/v1", APIKey: "sk-1", Region: "domestic", Enabled: true,
	})
	st.UpsertProvider(ctx, store.Provider{
		Name: "ds-backup", Kind: "openai-compat", BaseURL: up2.URL + "/v1", APIKey: "sk-2", Region: "domestic", Enabled: true,
	})
	st.UpsertModel(ctx, store.ModelInput{
		Provider: "ds-official", Name: "deepseek-chat", PriceInNano: 100, PriceOutNano: 200,
	})
	st.UpsertModel(ctx, store.ModelInput{
		Provider: "ds-backup", Name: "deepseek-v3", PriceInNano: 300, PriceOutNano: 400,
	})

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

	// 1. 通过管理 API 创建优先路由 cn-deepseek (p1=ds-official/deepseek-chat -> p2=ds-backup/deepseek-v3)
	//    与权重路由 free
	r := adminDo(http.MethodPut, "/admin/api/routes", `{
		"name":"cn-deepseek","kind":"openai-compat","strategy":"priority","description":"国内 DeepSeek 聚合",
		"targets":[
			{"provider":"ds-official","model_name":"deepseek-chat","priority":1,"weight":1,"enabled":true},
			{"provider":"ds-backup","model_name":"deepseek-v3","priority":2,"weight":1,"enabled":true}
		]
	}`)
	if r.StatusCode != 200 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("创建 cn-deepseek 路由失败: %d %s", r.StatusCode, string(b))
	}
	r.Body.Close()

	r = adminDo(http.MethodPut, "/admin/api/routes", `{
		"name":"free","kind":"openai-compat","strategy":"weighted",
		"targets":[
			{"provider":"ds-official","model_name":"deepseek-chat","priority":1,"weight":3,"enabled":true},
			{"provider":"ds-backup","model_name":"deepseek-v3","priority":1,"weight":1,"enabled":true}
		]
	}`)
	if r.StatusCode != 200 {
		b, _ := io.ReadAll(r.Body)
		t.Fatalf("创建 free 路由失败: %d %s", r.StatusCode, string(b))
	}
	r.Body.Close()

	// 2. 创建受限团队 restricted（只允许访问 "free" 路由）与开放团队 open（不限）
	r = adminDo(http.MethodPut, "/admin/api/teams", `{
		"name":"restricted","description":"仅限免费路由","allowed_models":["free"]
	}`)
	r.Body.Close()
	r = adminDo(http.MethodPut, "/admin/api/teams", `{
		"name":"open","description":"全量可用","allowed_models":[]
	}`)
	r.Body.Close()

	vkRestricted, _, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "restricted", Label: "test", Purpose: "测试",
	})
	if err != nil {
		t.Fatal(err)
	}
	vkOpen, _, err := st.CreateVKeyWithOptions(ctx, store.CreateVKeyInput{
		TeamName: "open", Label: "prod", Purpose: "生产",
	})
	if err != nil {
		t.Fatal(err)
	}

	callChat := func(vk, model string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/chat/completions",
			bytes.NewBufferString(`{"model":"`+model+`","messages":[{"role":"user","content":"hi"}]}`))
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

	// 3. 验证 /v1/models 按团队权限过滤：restricted 只看到 free，看不到 cn-deepseek 或直连模型
	mReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/models", nil)
	mReq.Header.Set("Authorization", "Bearer "+vkRestricted)
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil {
		t.Fatal(err)
	}
	var mList struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	json.NewDecoder(mResp.Body).Decode(&mList)
	mResp.Body.Close()
	if len(mList.Data) != 1 || mList.Data[0].ID != "free" {
		t.Fatalf("restricted 团队 /v1/models 应仅含 free，实际 %+v", mList.Data)
	}

	// 4. 团队权限拦截：restricted 调 cn-deepseek 与直连 ds-official/deepseek-chat 均 403 team_model_not_allowed
	if code, body := callChat(vkRestricted, "cn-deepseek"); code != 403 || !strings.Contains(body, "team_model_not_allowed") {
		t.Fatalf("restricted 调 cn-deepseek 期望 403 team_model_not_allowed: %d %s", code, body)
	}
	if code, body := callChat(vkRestricted, "ds-official/deepseek-chat"); code != 403 || !strings.Contains(body, "team_model_not_allowed") {
		t.Fatalf("restricted 调直连模型期望 403 team_model_not_allowed: %d %s", code, body)
	}
	if code, body := callChat(vkRestricted, "free"); code != 200 {
		t.Fatalf("restricted 调 free 期望 200: %d %s", code, body)
	}

	// 5. 严格白名单校验：open 团队调用未登记模型返回 403 model_not_allowed
	if code, body := callChat(vkOpen, "ds-official/unlisted-expensive-model"); code != 403 || !strings.Contains(body, "model_not_allowed") {
		t.Fatalf("未在白名单的模型期望 403 model_not_allowed: %d %s", code, body)
	}

	// 6. priority 路由正常走 p1，p1 返回 502 或 429 时自动降级到 p2 并按 p2 单价记账
	p1Status.Store(200)
	if code, body := callChat(vkOpen, "cn-deepseek"); code != 200 || !strings.Contains(body, "from-p1") {
		t.Fatalf("cn-deepseek 正常应走 p1: %d %s", code, body)
	}
	p1Status.Store(502)
	if code, body := callChat(vkOpen, "cn-deepseek"); code != 200 || !strings.Contains(body, "from-p2") {
		t.Fatalf("p1 返回 502 时应自动降级到 p2: %d %s", code, body)
	}
	p1Status.Store(429)
	if code, body := callChat(vkOpen, "cn-deepseek"); code != 200 || !strings.Contains(body, "from-p2") {
		t.Fatalf("p1 返回 429 时应自动降级到 p2: %d %s", code, body)
	}
	// p1 返回 400（客户端参数错）绝不降级，直接透传 400
	p1Status.Store(400)
	if code, _ := callChat(vkOpen, "cn-deepseek"); code != 400 {
		t.Fatalf("p1 返回 400 不应降级，期望 400，实际 %d", code)
	}

	// 核查按实际命中的 provider 计费：p2 单价 100*300 + 50*400 = 50000 nanoUSD
	details, err := st.ListUsageEventsFiltered(ctx, 0, 0, "open")
	if err != nil {
		t.Fatal(err)
	}
	foundP2Billed := false
	for _, d := range details {
		if d.ProviderName == "ds-backup" && d.Model == "cn-deepseek" && d.CostNano == 100*300+50*400 {
			foundP2Billed = true
			break
		}
	}
	if !foundP2Billed {
		t.Fatalf("降级到 ds-backup 的记账未按实际 provider 单价锁定: %+v", details)
	}

	// 7. 禁用白名单模型后直连即刻被 403 拦截
	p1Status.Store(200)
	r = adminDo(http.MethodPatch, "/admin/api/models/enabled", `{"provider":"ds-official","name":"deepseek-chat","enabled":false}`)
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatalf("禁用模型期望 200，实际 %d", r.StatusCode)
	}
	if code, body := callChat(vkOpen, "ds-official/deepseek-chat"); code != 403 || !strings.Contains(body, "model_not_allowed") {
		t.Fatalf("禁用白名单模型后直连应 403: %d %s", code, body)
	}
}
