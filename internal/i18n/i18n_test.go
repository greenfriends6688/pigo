package i18n

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// loadLocaleKeys 读取扁平 YAML 的 key 集合；注释与空行跳过，值用 json 解码以校验引号合法。
func loadLocaleKeys(t *testing.T, path string) map[string]bool {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("打开语言包失败 %s: %v", path, err)
	}
	defer f.Close()
	keys := make(map[string]bool)
	scanner := bufio.NewScanner(f)
	for line := 1; scanner.Scan(); line++ {
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		colon := strings.Index(text, ":")
		if colon < 0 {
			t.Fatalf("%s:%d: 缺少冒号: %q", path, line, text)
		}
		key := strings.TrimSpace(text[:colon])
		value := strings.TrimSpace(text[colon+1:])
		if key == "" || !strings.HasPrefix(value, `"`) {
			t.Fatalf("%s:%d: 非法条目: %q", path, line, text)
		}
		var decoded string
		if err := json.Unmarshal([]byte(value), &decoded); err != nil {
			t.Fatalf("%s:%d: 值不是合法 JSON 字符串: %v", path, line, err)
		}
		if keys[key] {
			t.Fatalf("%s:%d: 重复的 key %q", path, line, key)
		}
		keys[key] = true
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("读取语言包失败 %s: %v", path, err)
	}
	return keys
}

// TestLocaleKeysAligned 是三语文案的静态守护：en / zh-Hans / zh-Hant 的 key 集合必须完全一致。
func TestLocaleKeysAligned(t *testing.T) {
	localesDir := filepath.Join("..", "..", "locales")
	base := loadLocaleKeys(t, filepath.Join(localesDir, "en.yaml"))
	for _, lang := range []string{"zh-Hans", "zh-Hant"} {
		other := loadLocaleKeys(t, filepath.Join(localesDir, lang+".yaml"))
		var missing, extra []string
		for key := range base {
			if !other[key] {
				missing = append(missing, key)
			}
		}
		for key := range other {
			if !base[key] {
				extra = append(extra, key)
			}
		}
		sort.Strings(missing)
		sort.Strings(extra)
		if len(missing) > 0 {
			t.Errorf("%s 缺少 %d 个 key: %v", lang, len(missing), missing)
		}
		if len(extra) > 0 {
			t.Errorf("%s 多出 %d 个 key: %v", lang, len(extra), extra)
		}
	}
	t.Logf("三语 key 对齐，共 %d 条", len(base))
}
