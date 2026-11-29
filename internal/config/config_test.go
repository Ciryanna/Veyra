package config_test

import (
	"testing"
	"time"

	"github.com/Ciryanna/Veyra/internal/config"
)

func TestLoadFromEnvDefaultsAndP2Options(t *testing.T) {
	t.Setenv("VEYRA_ENV", "")
	t.Setenv("VEYRA_LISTEN", "")
	t.Setenv("VEYRA_DB", "")
	t.Setenv("VEYRA_ROLE", "")
	t.Setenv("VEYRA_EGRESS_URL", "")
	t.Setenv("VEYRA_EGRESS_KEY", "")
	t.Setenv("VEYRA_CB_THRESHOLD", "")
	t.Setenv("VEYRA_CB_COOLDOWN", "")
	t.Setenv("VEYRA_RETRY_MAX", "")
	t.Setenv("VEYRA_CRYPTO_KEY", "")

	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("默认配置加载失败: %v", err)
	}
	if cfg.CBThreshold != 5 || cfg.CBCooldown != 30*time.Second || cfg.RetryMax != 1 || cfg.CryptoKey != "" {
		t.Fatalf("默认 P2 配置不符: %+v", cfg)
	}

	t.Setenv("VEYRA_CB_THRESHOLD", "0")
	t.Setenv("VEYRA_CB_COOLDOWN", "15s")
	t.Setenv("VEYRA_RETRY_MAX", "3")
	t.Setenv("VEYRA_CRYPTO_KEY", "my-passphrase")
	cfg, err = config.LoadFromEnv()
	if err != nil {
		t.Fatalf("自定义 P2 配置加载失败: %v", err)
	}
	if cfg.CBThreshold != 0 || cfg.CBCooldown != 15*time.Second || cfg.RetryMax != 3 || cfg.CryptoKey != "my-passphrase" {
		t.Fatalf("自定义 P2 配置不符: %+v", cfg)
	}
}

func TestLoadFromEnvInvalidP2Options(t *testing.T) {
	cases := []struct {
		name string
		env  string
		val  string
	}{
		{"negative threshold", "VEYRA_CB_THRESHOLD", "-1"},
		{"non-int threshold", "VEYRA_CB_THRESHOLD", "abc"},
		{"zero cooldown", "VEYRA_CB_COOLDOWN", "0s"},
		{"bad cooldown", "VEYRA_CB_COOLDOWN", "notaduration"},
		{"retry > 3", "VEYRA_RETRY_MAX", "4"},
		{"retry < 0", "VEYRA_RETRY_MAX", "-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VEYRA_CB_THRESHOLD", "")
			t.Setenv("VEYRA_CB_COOLDOWN", "")
			t.Setenv("VEYRA_RETRY_MAX", "")
			t.Setenv(tc.env, tc.val)
			if _, err := config.LoadFromEnv(); err == nil {
				t.Fatalf("%s=%q 应当报错", tc.env, tc.val)
			}
		})
	}
}
