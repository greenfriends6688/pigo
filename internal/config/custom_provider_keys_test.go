package config

import (
	"strings"
	"testing"
)

func TestCustomProviderEnvKeyName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"deepseek", "DEEPSEEK_API_KEY"},
		{"DeepSeek", "DEEPSEEK_API_KEY"},
		{"open-router", "OPEN_ROUTER_API_KEY"},
		{"  my-provider  ", "MY_PROVIDER_API_KEY"},
		{"deep-seek-pro", "DEEP_SEEK_PRO_API_KEY"},
		{"", ""},
		{"   ", ""},
	}
	for _, c := range cases {
		if got := CustomProviderEnvKeyName(c.in); got != c.want {
			t.Errorf("CustomProviderEnvKeyName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestModelsConfigSetCustomProviderKey(t *testing.T) {
	var m ModelsConfig
	// nil map 上 set：正常 upsert。
	m.SetCustomProviderKey("deepseek", "sk-1")
	if got := m.CustomProviderKey("deepseek"); got != "sk-1" {
		t.Fatalf("key = %q, want sk-1", got)
	}
	// 同 provider 覆盖。
	m.SetCustomProviderKey("deepseek", "sk-2")
	if got := m.CustomProviderKey("deepseek"); got != "sk-2" {
		t.Fatalf("key = %q, want sk-2", got)
	}
	// 第二个 provider。
	m.SetCustomProviderKey("open-router", "sk-3")
	if len(m.CustomProviderKeys) != 2 {
		t.Fatalf("len = %d, want 2", len(m.CustomProviderKeys))
	}
	// 空 key 删除条目。
	m.SetCustomProviderKey("open-router", "")
	if _, ok := m.CustomProviderKeys["open-router"]; ok {
		t.Fatal("open-router entry should be deleted")
	}
	// 空 provider 忽略。
	m.SetCustomProviderKey("  ", "sk-4")
	if _, ok := m.CustomProviderKeys[""]; ok {
		t.Fatal("empty provider should be ignored")
	}
	// 全空时置回 nil。
	m.SetCustomProviderKey("deepseek", "  ")
	if m.CustomProviderKeys != nil {
		t.Fatal("map should be nil when empty")
	}
}

func TestModelsConfigCustomProviderKeyEnv(t *testing.T) {
	m := ModelsConfig{CustomProviderKeys: map[string]string{
		"deepseek":    "sk-ds",
		"open-router": "sk-or",
		"empty":       "  ",
	}}
	// 无宿主冲突：按 provider 排序输出，确定性。
	env := m.CustomProviderKeyEnv(nil)
	want := []string{"DEEPSEEK_API_KEY=sk-ds", "OPEN_ROUTER_API_KEY=sk-or"}
	if len(env) != len(want) {
		t.Fatalf("env = %v, want %v", env, want)
	}
	for i := range want {
		if env[i] != want[i] {
			t.Fatalf("env[%d] = %q, want %q", i, env[i], want[i])
		}
	}
	// 宿主已有同名变量时跳过。
	env = m.CustomProviderKeyEnv(func(name string) (string, bool) {
		return "", name == "DEEPSEEK_API_KEY"
	})
	if len(env) != 1 || env[0] != "OPEN_ROUTER_API_KEY=sk-or" {
		t.Fatalf("env = %v, want only OPEN_ROUTER_API_KEY", env)
	}
	// 空 map 返回 nil。
	if got := (ModelsConfig{}).CustomProviderKeyEnv(nil); got != nil {
		t.Fatalf("empty map env = %v, want nil", got)
	}
}

func TestNormalizeCustomProviderKeys(t *testing.T) {
	cfg := Config{Models: ModelsConfig{CustomProviderKeys: map[string]string{
		"  deepseek ": " sk-1 ",
		"blank":       "   ",
		"   ":         "sk-2",
	}}}
	cfg = Normalize(cfg)
	keys := cfg.Models.CustomProviderKeys
	if len(keys) != 1 {
		t.Fatalf("keys = %v, want only deepseek", keys)
	}
	if keys["deepseek"] != "sk-1" {
		t.Fatalf("deepseek key = %q, want sk-1", keys["deepseek"])
	}

	// nil map 保持 nil，不生成空对象。
	cfg = Normalize(Config{})
	if cfg.Models.CustomProviderKeys != nil {
		t.Fatalf("nil map should stay nil, got %v", cfg.Models.CustomProviderKeys)
	}
}

// TestCustomProviderKeyDiskRoundTrip 走一遍真实的落盘路径：Update 写入 key 与自定义
// pin，重新 Load 后 key、pin 与导出的环境变量都还在。
func TestCustomProviderKeyDiskRoundTrip(t *testing.T) {
	dir := t.TempDir()
	err := Update(dir, func(cfg *Config) error {
		cfg.Models.SetCustomProviderKey("deepseek", "sk-disk")
		if !cfg.Models.AddModelPin(ModelPin{Provider: "deepseek", ModelID: "deepseek-chat", Custom: true, DisplayName: "DeepSeek Chat"}) {
			t.Fatal("AddModelPin should succeed")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got := cfg.Models.CustomProviderKey("deepseek"); got != "sk-disk" {
		t.Fatalf("key = %q, want sk-disk", got)
	}
	if !cfg.Models.HasModelPin("deepseek", "deepseek-chat") {
		t.Fatal("custom pin should survive the round trip")
	}
	env := cfg.Models.CustomProviderKeyEnv(func(string) (string, bool) { return "", false })
	if len(env) != 1 || env[0] != "DEEPSEEK_API_KEY=sk-disk" {
		t.Fatalf("env = %v, want DEEPSEEK_API_KEY=sk-disk", env)
	}
	if name := CustomProviderEnvKeyName("deepseek"); !strings.HasPrefix(env[0], name+"=") {
		t.Fatalf("env name = %q, want prefix %s", env[0], name)
	}
}
