package models

// 读写 pi 自己的 ~/.pi/agent/models.json 与 settings.json。
// 设置页的主从模型面板直接改 pi 的配置文件（保存前备份），
// 与 pigo 自己的 config.json 无关。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AgentDir 返回 pi 的配置目录，跟随 PI_CODING_AGENT_DIR。
func AgentDir() string {
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".pi", "agent")
}

func configPath(name string) string {
	dir := AgentDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, name)
}

// ModelsPath 返回 models.json 的路径。
func ModelsPath() string { return configPath("models.json") }

// SettingsPath 返回 settings.json 的路径。
func SettingsPath() string { return configPath("settings.json") }

// ReadModels 读取 pi 的模型配置；文件不存在时返回空结构，不会报错。
func ReadModels() (map[string]any, error) { return readJSON(ModelsPath()) }

// ReadSettings 读取 pi 的通用设置；文件不存在时返回空结构。
func ReadSettings() (map[string]any, error) { return readJSON(SettingsPath()) }

func readJSON(path string) (map[string]any, error) {
	if path == "" {
		return map[string]any{}, fmt.Errorf("models: 无法解析 pi 配置目录")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	root := map[string]any{}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	return root, nil
}

// WriteModels 原子写入 models.json，保存前把旧文件备份成带时间戳的 .bak。
func WriteModels(root map[string]any) error { return writeJSON(ModelsPath(), root) }

// WriteSettings 原子写入 settings.json，保存前备份。
func WriteSettings(root map[string]any) error { return writeJSON(SettingsPath(), root) }

func writeJSON(path string, root map[string]any) error {
	if path == "" {
		return fmt.Errorf("models: 无法解析 pi 配置目录")
	}
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if old, err := os.ReadFile(path); err == nil && len(old) > 0 {
		backup := fmt.Sprintf("%s.bak.%s", path, time.Now().Format("20060102-150405"))
		_ = os.WriteFile(backup, old, 0o600)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".models-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
