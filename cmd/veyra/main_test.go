package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIEndToEnd(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "veyra.db")
	t.Setenv("VEYRA_DB", dbPath)
	t.Setenv("VEYRA_ENV", "dev")
	t.Setenv("VEYRA_ROLE", "standalone")

	ctx := context.Background()
	exec := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if err := run(ctx, args, &out, &errOut); err != nil {
			t.Fatalf("run %v 失败: %v (stderr=%s)", args, err, errOut.String())
		}
		return out.String()
	}

	// provider add (via env key) + list
	t.Setenv("VEYRA_UPSTREAM_KEY", "sk-test-secret")
	got := exec("provider", "add", "--name", "gemini", "--kind", "gemini",
		"--base-url", "https://generativelanguage.googleapis.com/v1beta", "--region", "overseas")
	if !strings.Contains(got, "gemini") {
		t.Fatalf("provider add 输出异常: %s", got)
	}
	if !strings.Contains(exec("provider", "list"), "gemini") {
		t.Fatalf("provider list 未包含 gemini")
	}

	// model add + list
	exec("model", "add", "--provider", "gemini", "--name", "gemini-decision-1", "--price-in", "0.10")
	if !strings.Contains(exec("model", "list"), "gemini/gemini-decision-1") {
		t.Fatalf("model list 未包含 gemini/gemini-decision-1")
	}

	// vkey add with limits + limit update + list
	vkOut := exec("vkey", "add", "--app", "qa-bot", "--budget-usd", "5.5", "--budget-period", "daily", "--rpm", "30")
	if !strings.Contains(vkOut, "vkey=vk-") {
		t.Fatalf("vkey add 未输出明文 key: %s", vkOut)
	}
	exec("vkey", "limit", "--app", "qa-bot", "--budget-usd", "12.0", "--budget-period", "monthly", "--rpm", "60")
	listOut := exec("vkey", "list")
	if !strings.Contains(listOut, "12.0000") || !strings.Contains(listOut, "monthly") || !strings.Contains(listOut, "60") {
		t.Fatalf("vkey list 未反映更新后的限额: %s", listOut)
	}

	// usage (empty ok)
	if !strings.Contains(exec("usage", "--by", "vkey", "--since", "24h"), "LABEL") {
		t.Fatalf("usage 输出缺少表头")
	}

	// team add/list + team-scoped vkey add/list + usage --by team + team remove
	if !strings.Contains(exec("team", "add", "--name", "alpha", "--desc", "测试组", "--budget-usd", "25", "--allow", "free,gemini/*"), "alpha") {
		t.Fatalf("team add 输出异常")
	}
	if !strings.Contains(exec("route", "add", "--name", "gem-route", "--kind", "gemini", "--strategy", "priority", "--target", "gemini/gemini-decision-1:1:1"), "gem-route") {
		t.Fatalf("route add 输出异常")
	}
	if !strings.Contains(exec("route", "list"), "gem-route") {
		t.Fatalf("route list 未包含 gem-route")
	}
	exec("route", "disable", "gem-route")
	exec("route", "enable", "gem-route")
	exec("route", "remove", "gem-route")
	if !strings.Contains(exec("team", "list"), "alpha") {
		t.Fatalf("team list 未包含 alpha")
	}
	teamVK := exec("vkey", "add", "--team", "alpha", "--app", "prod", "--purpose", "生产", "--rpm", "120")
	if !strings.Contains(teamVK, "app=alpha/prod") {
		t.Fatalf("团队下 vkey add 应输出 app=alpha/prod: %s", teamVK)
	}
	if !strings.Contains(exec("vkey", "list", "--team", "alpha"), "alpha/prod") {
		t.Fatalf("vkey list --team alpha 未包含 alpha/prod")
	}
	if !strings.Contains(exec("usage", "--by", "team"), "LABEL") {
		t.Fatalf("usage --by team 输出缺少表头")
	}
	exec("team", "remove", "alpha")

	// crypto migrate (idempotent)
	t.Setenv("VEYRA_CRYPTO_KEY", "cli-test-secret")
	m1 := exec("crypto", "migrate")
	if !strings.Contains(m1, "新加密 1 个") {
		t.Fatalf("首次 crypto migrate 输出异常: %s", m1)
	}
	m2 := exec("crypto", "migrate")
	if !strings.Contains(m2, "新加密 0 个") || !strings.Contains(m2, "跳过 1 个") {
		t.Fatalf("二次 crypto migrate 应幂等跳过: %s", m2)
	}

	// provider/vkey enable & disable support both positional and --name/--app
	exec("provider", "disable", "--name", "gemini")
	exec("provider", "enable", "gemini")
	exec("vkey", "disable", "--app", "qa-bot")
	exec("vkey", "enable", "qa-bot")

	// usage --export to stdout (-) and file
	csvStdout := exec("usage", "--export", "-", "--since", "30d")
	recs, err := csv.NewReader(strings.NewReader(csvStdout)).ReadAll()
	if err != nil || len(recs) != 1 || recs[0][0] != "timestamp_utc" {
		t.Fatalf("usage --export - 输出异常: err=%v out=%q", err, csvStdout)
	}
	csvFile := filepath.Join(t.TempDir(), "usage.csv")
	exportMsg := exec("usage", "--export", csvFile, "--since", "30d")
	if !strings.Contains(exportMsg, csvFile) {
		t.Fatalf("usage --export 文件输出异常: %s", exportMsg)
	}
	if b, err := os.ReadFile(csvFile); err != nil || !strings.Contains(string(b), "timestamp_utc,app_name") {
		t.Fatalf("导出的 CSV 文件异常: err=%v content=%q", err, string(b))
	}
}
