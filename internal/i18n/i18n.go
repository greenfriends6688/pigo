// Package i18n 提供 pigo 的轻量三语文案表：英文、简体中文、繁体中文。
//
// 文案在构建时由 scripts/gen_catalog.py 从 locales/*.yaml 生成到 catalog_gen.go，
// 随包加载进内存；启动时选定语种，之后 T/Tf 只读内存里的 map，渲染函数可以放心调用。
// 零外部依赖：只用标准库。
package i18n

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Source 是文案的源语言，也是缺失翻译时的回退语言。
const Source = "en"

var (
	mu      sync.RWMutex
	current = Source
	// reloadOnce 保证在拿到最终数据目录后只重新读取一次语言偏好。
	reloadOnce sync.Once
)

func init() {
	// 启动时加载一次：优先用户保存的语言，其次系统语言，最后回退英文。
	if pref, ok := readPreference(); ok && supported(pref) {
		current = pref
		return
	}
	current = matchLocale(systemLocale())
}

// Languages 返回全部受支持的语种，顺序与语言切换控件一致。
func Languages() []string { return []string{"en", "zh-Hans", "zh-Hant"} }

// supported 报告 tag 是否是受支持的语种。
func supported(tag string) bool {
	for _, lang := range Languages() {
		if tag == lang {
			return true
		}
	}
	return false
}

// Language 返回当前界面语种。
func Language() string {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

// SetLanguage 切换界面语种；未支持的 tag 会被回退成源语言。
func SetLanguage(tag string) {
	mu.Lock()
	defer mu.Unlock()
	if supported(tag) {
		current = tag
		return
	}
	current = matchLocale(tag)
}

// Reload 在拿到最终数据目录后重新读取一次语言偏好。
// 由 BuildAppMenu 在菜单装好前调用一次，照顾通过 -data 指定数据目录的场景。
func Reload() {
	reloadOnce.Do(func() {
		if pref, ok := readPreference(); ok && supported(pref) {
			SetLanguage(pref)
		}
	})
}

// T 返回 key 在当前语种下的文案：当前语种缺失时回退源语言，都没有时返回 key 本身，
// 这样漏翻的文案在界面上一眼可见，不会被静默吞掉。
func T(key string) string {
	lang := Language()
	mu.RLock()
	defer mu.RUnlock()
	if text, ok := catalogs[lang][key]; ok {
		return text
	}
	if lang != Source {
		if text, ok := catalogs[Source][key]; ok {
			return text
		}
	}
	return key
}

// Tf 在 T 的基础上用 fmt.Sprintf 替换占位符。占位符沿用 Go 的 fmt 写法
// （%s、%d、%.0f%% 等），因此数字格式与调用处保持一致，无需引入额外格式化库。
func Tf(key string, args ...any) string { return fmt.Sprintf(T(key), args...) }

// matchLocale 把系统 locale 映射到受支持的语种。
// zh-TW/HK/MO 与含 hant 的标签用繁体，其余 zh 标签用简体；其余语种回退英文。
func matchLocale(locale string) string {
	tag := strings.ToLower(strings.TrimSpace(locale))
	tag = strings.ReplaceAll(tag, "_", "-")
	tag = strings.Trim(tag, "-")
	if tag == "" {
		return Source
	}
	if tag == "zh" || strings.HasPrefix(tag, "zh-") {
		if strings.Contains(tag, "hant") || strings.Contains(tag, "-tw") || strings.Contains(tag, "-hk") || strings.Contains(tag, "-mo") {
			return "zh-Hant"
		}
		return "zh-Hans"
	}
	if strings.HasPrefix(tag, "en") {
		return Source
	}
	return Source
}

// systemLocale 读取系统语言。macOS 上以「系统设置 → 语言与地区」的首选语言
// （AppleLanguages）为准——GUI 进程的 LANG/LC_* 环境变量在中文系统下常仍是
// en_US（launchd 的 POSIX locale），env 优先会把整个界面解析成英文；
// 只有拿不到 AppleLanguages 时才退回环境变量。只在启动时调用，不出现在渲染路径上。
func systemLocale() string {
	if runtime.GOOS == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		out, err := exec.CommandContext(ctx, "defaults", "read", "-g", "AppleLanguages").Output()
		cancel()
		if err == nil {
			line := strings.TrimSpace(string(out))
			if start := strings.IndexByte(line, '"'); start >= 0 {
				line = line[start+1:]
				if end := strings.IndexByte(line, '"'); end >= 0 {
					return line[:end]
				}
			}
		}
	}
	for _, name := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			if i := strings.IndexByte(v, '.'); i >= 0 {
				v = v[:i]
			}
			return v
		}
	}
	return ""
}
