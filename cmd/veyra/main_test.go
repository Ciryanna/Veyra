package main

import (
	"bytes"
	"context"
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
}
