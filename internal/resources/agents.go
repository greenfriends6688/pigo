package resources

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Agent 是一条 subagent profile：可以是从磁盘读取的文件，也可以是 pi 自带的 profile。
// 内置项的 Enabled 由设置文件的 disabledBuiltIns 决定，Display/Prompt/Tools 来自 SDK。
type Agent struct {
	Name, Description, Model, Path, Source string
	Builtin                                bool
	Display                                string
	Prompt                                 string
	Tools                                  []string
	Enabled                                bool
}

// Agents 列出全局目录及项目两个 agent 目录里的 subagent profile。
// disabled 来自 agents/settings.json 的 disabledBuiltIns，决定内置 profile 的开关状态。
func Agents(agentDir, cwd string, disabled []string) []Agent {
	dirs := []struct{ dir, source string }{
		{filepath.Join(cwd, ".pi", "agents"), "project"},
		{filepath.Join(cwd, ".agents", "agents"), "project-user"},
		{filepath.Join(agentDir, "agents"), "global"},
	}
	seen := map[string]bool{}
	var out []Agent
	for _, d := range dirs {
		entries, err := os.ReadDir(d.dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			path := filepath.Join(d.dir, e.Name())
			meta, _ := readFrontmatter(path)
			name := meta["name"]
			if name == "" {
				name = strings.TrimSuffix(e.Name(), ".md")
			}
			if seen[strings.ToLower(name)] {
				continue
			}
			seen[strings.ToLower(name)] = true
			out = append(out, Agent{Name: name, Description: meta["description"], Model: meta["model"],
				Path: path, Source: d.source, Enabled: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	// pi 自带的 profile 放在最前；同名文件会像 pi 的解析规则那样直接取代内置项。
	off := map[string]bool{}
	for _, name := range disabled {
		off[strings.ToLower(strings.TrimSpace(name))] = true
	}
	builtins := make([]Agent, 0, len(BuiltinAgents))
	for _, b := range BuiltinAgents {
		if seen[strings.ToLower(b.Name)] {
			continue
		}
		builtins = append(builtins, Agent{
			Name: b.Name, Display: b.Display, Description: b.Description, Source: "内置",
			Builtin: true, Prompt: b.Prompt, Tools: b.Tools, Enabled: !off[strings.ToLower(b.Name)],
		})
	}
	return append(builtins, out...)
}

// ReadAgent 读取 agent 文件，并限制长度，避免大文件卡住界面。
func ReadAgent(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	const cap = 1 << 20
	if len(data) > cap {
		data = data[:cap]
	}
	return string(data), nil
}

// SaveAgent 写入 agent profile，必要时创建其目录。
func SaveAgent(path, content string) error {
	if !strings.HasSuffix(path, ".md") {
		return fmt.Errorf("resources: agent profile 必须是 .md 文件")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o600)
}

// DeleteAgent 删除 profile 文件。
func DeleteAgent(path string) error { return os.Remove(path) }

// readFrontmatter 只读取文件开头一段，取出 --- 之间的键值。
func readFrontmatter(path string) (map[string]string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	buf := make([]byte, 64<<10)
	n, _ := f.Read(buf)
	head, _, ok := splitFrontmatter(string(buf[:n]))
	if !ok {
		return map[string]string{}, true
	}
	meta := map[string]string{}
	for _, line := range strings.Split(head, "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		meta[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	return meta, true
}

// splitFrontmatter 返回开头 --- 之间的头部以及其后的正文。
func splitFrontmatter(text string) (head, body string, ok bool) {
	if !strings.HasPrefix(text, "---") {
		return "", text, false
	}
	rest := text[3:]
	rest = strings.TrimPrefix(rest, "\r")
	rest = strings.TrimPrefix(rest, "\n")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", text, false
	}
	head = strings.TrimSuffix(rest[:end], "\r")
	body = rest[end+len("\n---"):]
	body = strings.TrimPrefix(body, "\r")
	body = strings.TrimPrefix(body, "\n")
	return head, body, true
}
