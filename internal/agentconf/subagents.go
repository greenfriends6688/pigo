package agentconf

// 本文件读写 pi 的子代理设置：<agentDir>/agents/settings.json。
// 路径规则与 internal/providers/pi/config.go 一致：PI_CODING_AGENT_DIR 优先。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AgentDir 返回 pi 的 agent 配置目录：PI_CODING_AGENT_DIR 优先，否则 <home>/.pi/agent。
// env 为 nil 时读进程环境；home 与 env["HOME"] 都为空时用 os.UserHomeDir。
func AgentDir(env map[string]string, home string) string {
	if directory := strings.TrimSpace(piAgentEnvValue(env, "PI_CODING_AGENT_DIR")); directory != "" {
		return directory
	}
	base := strings.TrimSpace(home)
	if base == "" {
		base = strings.TrimSpace(piAgentEnvValue(env, "HOME"))
	}
	if base == "" {
		if resolved, err := os.UserHomeDir(); err == nil {
			base = resolved
		}
	}
	return filepath.Join(base, ".pi", "agent")
}

// piAgentEnvValue 读环境变量：env 为 nil 时读进程环境，非 nil 时只查这张表。
func piAgentEnvValue(env map[string]string, key string) string {
	if env == nil {
		return os.Getenv(key)
	}
	return env[key]
}

// SubagentSettingsPath 返回 pi 的子代理设置文件路径。
func SubagentSettingsPath(env map[string]string, home string) string {
	return filepath.Join(AgentDir(env, home), "agents", "settings.json")
}

// SubagentSettings 是设置页需要的三个字段，Path 为实际读写的文件路径。
type SubagentSettings struct {
	// BuiltInEnabled 是 pi 的内置子代理总开关；文件缺失时按 true 处理。
	BuiltInEnabled bool
	// MaxConcurrent 是并发上限，范围 1–32；文件缺失或非法时按 10 处理。
	MaxConcurrent int
	// DisabledBuiltIns 是被单独关掉的内置 profile 名字。
	DisabledBuiltIns []string
	Path             string
}

// ReadSubagentSettings 读取 agents/settings.json。文件缺失、为空或无法解析时返回默认值，
// 不把错误抛给渲染层；写盘函数才会向上返回真正的 IO 错误。
func ReadSubagentSettings(env map[string]string, home string) SubagentSettings {
	path := SubagentSettingsPath(env, home)
	out := SubagentSettings{BuiltInEnabled: true, MaxConcurrent: 10, Path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return out
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil || raw == nil {
		return out
	}
	if v, ok := raw["builtInEnabled"].(bool); ok {
		out.BuiltInEnabled = v
	}
	if v, ok := raw["maxConcurrent"].(float64); ok && v >= 1 && v <= 32 && v == float64(int(v)) {
		out.MaxConcurrent = int(v)
	}
	if list, ok := raw["disabledBuiltIns"].([]any); ok {
		for _, v := range list {
			if name, ok := v.(string); ok && strings.TrimSpace(name) != "" {
				out.DisabledBuiltIns = append(out.DisabledBuiltIns, name)
			}
		}
	}
	return out
}

// UpdateSubagentSettings 把一次改动合并进 agents/settings.json。
// 先读入已有对象（保留 version、未知字段），只由 mutate 修改它关心的键，再以 0600 写回。
// 文件存在但不是 JSON 对象时直接报错，避免覆盖用户配置。
func UpdateSubagentSettings(env map[string]string, home string, mutate func(map[string]any)) error {
	path := SubagentSettingsPath(env, home)
	raw := map[string]any{"version": 1, "builtInEnabled": true}
	if data, err := os.ReadFile(path); err == nil {
		if len(strings.TrimSpace(string(data))) > 0 {
			var existing map[string]any
			if err := json.Unmarshal(data, &existing); err != nil {
				return fmt.Errorf("agentconf: 解析 %s: %w", path, err)
			}
			for k, v := range existing {
				raw[k] = v
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("agentconf: 读取 %s: %w", path, err)
	}
	if mutate != nil {
		mutate(raw)
	}
	if _, ok := raw["version"]; !ok {
		raw["version"] = 1
	}
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("agentconf: 创建 %s: %w", filepath.Dir(path), err)
	}
	return os.WriteFile(path, data, 0o600)
}

// SetSubagentBuiltInEnabled 写内置子代理总开关 builtInEnabled。
func SetSubagentBuiltInEnabled(env map[string]string, home string, enabled bool) error {
	return UpdateSubagentSettings(env, home, func(raw map[string]any) { raw["builtInEnabled"] = enabled })
}

// SetSubagentMaxConcurrent 写并发上限，限制在 1–32。
func SetSubagentMaxConcurrent(env map[string]string, home string, value int) error {
	if value < 1 {
		value = 1
	}
	if value > 32 {
		value = 32
	}
	return UpdateSubagentSettings(env, home, func(raw map[string]any) { raw["maxConcurrent"] = value })
}

// SetBuiltinDisabled 开关某个 pi 自带 profile：写 disabledBuiltIns，其他名字保持原样。
// 关闭时追加名字，开启时按忽略大小写移除，避免重复项。
func SetBuiltinDisabled(env map[string]string, home string, name string, disabled bool) error {
	return UpdateSubagentSettings(env, home, func(raw map[string]any) {
		keep := make([]any, 0, 4)
		if list, ok := raw["disabledBuiltIns"].([]any); ok {
			for _, v := range list {
				if existing, ok := v.(string); ok && strings.EqualFold(existing, name) {
					continue
				}
				keep = append(keep, v)
			}
		}
		if disabled {
			keep = append(keep, name)
		}
		raw["disabledBuiltIns"] = keep
	})
}
