package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/Ciryanna/Veyra/internal/store"
)

func readRawAPIKey(t *testing.T, dbPath, providerName string) string {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("直连 sqlite 失败: %v", err)
	}
	defer db.Close()
	var raw string
	if err := db.QueryRow(`SELECT api_key FROM providers WHERE name = ?`, providerName).Scan(&raw); err != nil {
		t.Fatalf("查原始 api_key 失败: %v", err)
	}
	return raw
}

func TestProviderKeyEncryptionAndMigration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "crypto.db")

	// 1. 明文兼容模式：不设 VEYRA_CRYPTO_KEY 时明文落盘与读取。
	stPlain, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := stPlain.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := stPlain.UpsertProvider(ctx, store.Provider{
		Name: "legacy", Kind: "openai-compat", BaseURL: "https://a/v1",
		APIKey: "sk-plain-legacy", Region: "domestic", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := stPlain.UpsertProvider(ctx, store.Provider{
		Name: "gemini", Kind: "gemini", BaseURL: "https://g/v1beta",
		APIKey: "gm-plain-secret", Region: "overseas", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	stPlain.Close()

	if raw := readRawAPIKey(t, dbPath, "legacy"); raw != "sk-plain-legacy" {
		t.Fatalf("明文模式应原样落盘，得到 %q", raw)
	}

	// 2. 开启加密并执行幂等迁移 + 写入新加密 provider + 透明解密读取。
	stEnc, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := stEnc.SetCryptoKey("top-secret-passphrase"); err != nil {
		t.Fatal(err)
	}
	migrated, skipped, err := stEnc.MigrateProviderKeys(ctx)
	if err != nil {
		t.Fatalf("首次迁移失败: %v", err)
	}
	if migrated != 2 || skipped != 0 {
		t.Fatalf("首次迁移计数期望 (2,0)，实际 (%d,%d)", migrated, skipped)
	}

	// 幂等重跑
	migrated, skipped, err = stEnc.MigrateProviderKeys(ctx)
	if err != nil {
		t.Fatalf("二次迁移失败: %v", err)
	}
	if migrated != 0 || skipped != 2 {
		t.Fatalf("二次迁移计数期望 (0,2)，实际 (%d,%d)", migrated, skipped)
	}

	// 新写入的 provider 自动加密
	if _, err := stEnc.UpsertProvider(ctx, store.Provider{
		Name: "fresh", Kind: "systemone", BaseURL: "https://s/v1",
		APIKey: "ts-fresh-secret", Region: "overseas", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 透明读取覆盖所有查询入口
	if p, err := stEnc.GetProviderByName(ctx, "legacy"); err != nil || p.APIKey != "sk-plain-legacy" {
		t.Fatalf("GetProviderByName 解密失败: %v %+v", err, p)
	}
	if p, err := stEnc.GetProviderByNameAny(ctx, "fresh"); err != nil || p.APIKey != "ts-fresh-secret" {
		t.Fatalf("GetProviderByNameAny 解密失败: %v %+v", err, p)
	}
	if p, err := stEnc.GetGeminiProvider(ctx); err != nil || p.APIKey != "gm-plain-secret" {
		t.Fatalf("GetGeminiProvider 解密失败: %v %+v", err, p)
	}
	if p, err := stEnc.GetSystemOneProvider(ctx); err != nil || p.APIKey != "ts-fresh-secret" {
		t.Fatalf("GetSystemOneProvider 解密失败: %v %+v", err, p)
	}
	ps, err := stEnc.ListProviders(ctx)
	if err != nil || len(ps) != 3 {
		t.Fatalf("ListProviders 解密失败: %v len=%d", err, len(ps))
	}
	stEnc.Close()

	// 核查库中确实为 enc:v1: 密文，不含明文
	for _, name := range []string{"legacy", "gemini", "fresh"} {
		raw := readRawAPIKey(t, dbPath, name)
		if !store.IsEncryptedSecret(raw) || strings.Contains(raw, "secret") || strings.Contains(raw, "legacy") {
			t.Fatalf("provider %s 未以 enc:v1: 密文存储: %q", name, raw)
		}
	}

	// 3. 缺密钥读取密文应显式报错 ErrCryptoKeyRequired
	stNoKey, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stNoKey.GetProviderByName(ctx, "legacy"); !errors.Is(err, store.ErrCryptoKeyRequired) {
		t.Fatalf("缺密钥期望 ErrCryptoKeyRequired，实际 %v", err)
	}
	if _, _, err := stNoKey.MigrateProviderKeys(ctx); !errors.Is(err, store.ErrCryptoKeyRequired) {
		t.Fatalf("缺密钥迁移期望 ErrCryptoKeyRequired，实际 %v", err)
	}
	stNoKey.Close()

	// 4. 错误密钥读取密文应显式报错 ErrCryptoDecryptFailed
	stWrong, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer stWrong.Close()
	if err := stWrong.SetCryptoKey("wrong-passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, err := stWrong.GetProviderByName(ctx, "legacy"); !errors.Is(err, store.ErrCryptoDecryptFailed) {
		t.Fatalf("错误密钥期望 ErrCryptoDecryptFailed，实际 %v", err)
	}
	if _, _, err := stWrong.MigrateProviderKeys(ctx); !errors.Is(err, store.ErrCryptoDecryptFailed) {
		t.Fatalf("错误密钥迁移期望 ErrCryptoDecryptFailed，实际 %v", err)
	}
}

func TestListUsageEventsAndCSVExport(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()

	p, err := st.UpsertProvider(ctx, store.Provider{
		Name: "deepseek", Kind: "openai-compat",
		BaseURL: "https://x/v1", APIKey: "k", Region: "domestic", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertTeam(ctx, store.Team{Name: "audit"}); err != nil {
		t.Fatal(err)
	}
	_, vk, err := st.CreateVKey(ctx, "audit", "audit-app")
	if err != nil {
		t.Fatal(err)
	}

	if err := st.InsertUsageEvent(ctx, store.UsageEvent{
		VKeyID: vk.ID, ProviderID: p.ID, Model: "deepseek/chat", Endpoint: "chat",
		InputTokens: 1000, OutputTokens: 2000, StatusCode: 200, DurationMs: 420,
		CostNano: 2470000, // $0.002470000
	}); err != nil {
		t.Fatal(err)
	}
	specialErr := "upstream error, \"quoted\"\nline2, detail"
	if err := st.InsertUsageEvent(ctx, store.UsageEvent{
		VKeyID: vk.ID, ProviderID: 0, Model: "openai/gpt-5", Endpoint: "responses",
		StatusCode: 502, DurationMs: 55, CostNano: 42, // $0.000000042
		ErrorMsg: specialErr,
	}); err != nil {
		t.Fatal(err)
	}

	details, err := st.ListUsageEvents(ctx, 0, 0)
	if err != nil {
		t.Fatalf("ListUsageEvents 失败: %v", err)
	}
	if len(details) != 2 {
		t.Fatalf("期望 2 条明细，实际 %d", len(details))
	}
	// 最新在前
	if details[0].Endpoint != "responses" || details[0].ProviderName != "" || details[1].ProviderName != "deepseek" {
		t.Fatalf("明细排序或 JOIN 异常: %+v", details)
	}

	var buf bytes.Buffer
	if err := store.WriteUsageCSV(&buf, details); err != nil {
		t.Fatalf("WriteUsageCSV 失败: %v", err)
	}
	records, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatalf("解析 CSV 失败: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("期望 1 行表头 + 2 行数据，实际 %d 行", len(records))
	}
	wantHeader := "timestamp_utc,app_name,provider,model,endpoint,input_tokens,output_tokens,status_code,duration_ms,cost_usd,error_msg"
	if strings.Join(records[0], ",") != wantHeader {
		t.Fatalf("CSV 表头不匹配:\ngot:  %s\nwant: %s", strings.Join(records[0], ","), wantHeader)
	}
	// 第 1 条数据（含特殊字符转义与纳美元精度）
	if records[1][1] != "audit/audit-app" || records[1][9] != "0.000000042" || records[1][10] != specialErr {
		t.Fatalf("CSV 特殊字符或精度不符: %#v", records[1])
	}
	// 第 2 条数据
	if records[2][2] != "deepseek" || records[2][5] != "1000" || records[2][6] != "2000" || records[2][9] != "0.002470000" {
		t.Fatalf("CSV 第二行不符: %#v", records[2])
	}
}
