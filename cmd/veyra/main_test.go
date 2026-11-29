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

	// team add/list (4D budgets) + team portal + route add/list/disable/enable/remove
	teamAddOut := exec("team", "add", "--name", "alpha", "--desc", "测试组",
		"--budget-daily", "5", "--budget-weekly", "25", "--budget-monthly", "80", "--budget-total", "200",
		"--allow", "free,gemini/*")
	if !strings.Contains(teamAddOut, "alpha") || !strings.Contains(teamAddOut, "weekly=$25.0000") {
		t.Fatalf("team add 输出异常: %s", teamAddOut)
	}
	portalOut := exec("team", "portal", "enable", "--name", "alpha")
	if !strings.Contains(portalOut, "TOTP密钥=") || !strings.Contains(portalOut, "otpauth://totp/") {
		t.Fatalf("team portal enable 输出异常: %s", portalOut)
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

	// vkey add (must specify --team) with 4D budgets + budget update + rotate + list + remove
	var tmpOut, tmpErr bytes.Buffer
	if err := run(ctx, []string{"vkey", "add", "--app", "orphan"}, &tmpOut, &tmpErr); err == nil {
		t.Fatalf("缺少 --team 的 vkey add 应当报错")
	}
	teamVK := exec("vkey", "add", "--team", "alpha", "--app", "prod", "--purpose", "生产",
		"--budget-daily", "2.5", "--budget-weekly", "10", "--budget-monthly", "30", "--budget-total", "100")
	if !strings.Contains(teamVK, "app=alpha/prod") || !strings.Contains(teamVK, "vkey=vk-") {
		t.Fatalf("团队下 vkey add 输出异常: %s", teamVK)
	}
	exec("vkey", "budget", "--app", "alpha/prod", "--budget-daily", "5.0", "--budget-monthly", "40.0")
	listOut := exec("vkey", "list", "--team", "alpha")
	if !strings.Contains(listOut, "alpha/prod") || !strings.Contains(listOut, "5.0000") || !strings.Contains(listOut, "40.0000") {
		t.Fatalf("vkey list 未反映更新后的四维预算: %s", listOut)
	}
	rotOut := exec("vkey", "rotate", "alpha/prod")
	if !strings.Contains(rotOut, "vkey=vk-") {
		t.Fatalf("vkey rotate 未输出新明文 key: %s", rotOut)
	}

	// 团队下仍有 Key 时 team remove 必须拒绝；删掉 Key 后可成功删除团队
	if err := run(ctx, []string{"team", "remove", "alpha"}, &tmpOut, &tmpErr); err == nil {
		t.Fatalf("含 Key 的团队删除应当报错")
	}
	exec("vkey", "remove", "alpha/prod")
	exec("team", "remove", "alpha")

	// dim CLI flow + usage (empty ok)
	if !strings.Contains(exec("dim", "add", "--key", "user", "--label", "客户", "--desc", "终端用户"), "X-Veyra-User") {
		t.Fatalf("dim add 输出异常")
	}
	if !strings.Contains(exec("dim", "list"), "X-Veyra-User") {
		t.Fatalf("dim list 未包含 X-Veyra-User")
	}
	exec("dim", "disable", "user")
	exec("dim", "enable", "--key", "user")
	if !strings.Contains(exec("usage", "--by", "dim:user", "--since", "24h"), "LABEL") {
		t.Fatalf("usage --by dim:user 输出缺少表头")
	}
	exec("dim", "remove", "user")
	if !strings.Contains(exec("usage", "--by", "team", "--since", "24h"), "LABEL") {
		t.Fatalf("usage 输出缺少表头")
	}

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

	// provider enable & disable support both positional and --name
	exec("provider", "disable", "--name", "gemini")
	exec("provider", "enable", "gemini")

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
