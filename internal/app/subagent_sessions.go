// 本文件把两类子代理会话接进右侧「子代理」面板：
//   - pi 自己写在 ~/.pi/agent/sessions 下、带 parentSession 的 jsonl（子会话）
//   - WorkBuddy 写在 ~/.workbuddy/projects/<项目>/<主会话>/subagents/agent-*.jsonl
//
// 两者都只在后台/点击时读磁盘，UI 侧只拿值类型快照，不在渲染帧里做 IO。
package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"pigo/internal/sessions"
	pigoui "pigo/internal/ui"
)

// SubagentSessions 返回只读快照副本；渲染帧只读缓存，不直接扫磁盘。
func (p *PiSessionSource) SubagentSessions() []pigoui.SubagentSession {
	if p == nil {
		return nil
	}
	p.subagentMu.RLock()
	out := make([]pigoui.SubagentSession, len(p.subagentSnapshot))
	copy(out, p.subagentSnapshot)
	p.subagentMu.RUnlock()
	return out
}

// rebuildSubagentSnapshot 重建子代理会话快照，由本地会话刷新流程一并触发。
func (p *PiSessionSource) rebuildSubagentSnapshot() {
	out := p.buildSubagentSessions()
	p.subagentMu.Lock()
	p.subagentSnapshot = out
	p.subagentMu.Unlock()
}

// buildSubagentSessions 真正扫描磁盘；只在后台刷新流程里调用。
func (p *PiSessionSource) buildSubagentSessions() []pigoui.SubagentSession {
	out := make([]pigoui.SubagentSession, 0)
	if p != nil {
		byKey := make(map[string]sessions.Info)
		for _, info := range p.store.List() {
			byKey[info.ID] = info
			byKey[info.Path] = info
		}
		for _, info := range p.store.Children() {
			parentTitle := "未知父会话"
			var parentSidebarID string
			if parent, ok := byKey[info.ParentSession]; ok {
				parentTitle = localPiTitle(parent)
				// 父会话已被采用成 pigo 线程时折叠到 pigo 行，否则折叠到本地历史行。
				if p.backend != nil {
					if tid, ok := p.backend.PiSessionThread(parent.Path); ok {
						parentSidebarID = tid
					}
				}
				if parentSidebarID == "" {
					parentSidebarID = pigoui.LocalPiID(parent.Path)
				}
			}
			out = append(out, pigoui.SubagentSession{
				ID:              pigoui.LocalPiSubagentIDPrefix + info.ID,
				Title:           localPiTitle(info),
				ParentTitle:     parentTitle,
				Source:          "Pi 子代理",
				Path:            info.Path,
				ParentSidebarID: parentSidebarID,
				UpdatedAt:       info.Modified,
			})
		}
	}
	out = append(out, scanWorkBuddySubagents()...)
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

// SubagentMessages 读取一条子代理会话的只读转录。WorkBuddy 的 agent-*.jsonl
// 是事件流格式，需要单独的解析器；pi 自己的子会话沿用 LocalPiMessages。
func (p *PiSessionSource) SubagentMessages(path string) ([]pigoui.Message, error) {
	if strings.Contains(filepath.ToSlash(path), "/subagents/") &&
		strings.Contains(filepath.Base(path), "agent-") {
		return readWorkBuddyMessages(path)
	}
	if p == nil {
		return nil, os.ErrInvalid
	}
	return p.LocalPiMessages(path)
}

// workBuddySubagentsRoot 返回 ~/.workbuddy/projects；不存在时返回空串。
func workBuddySubagentsRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	root := filepath.Join(home, ".workbuddy", "projects")
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return ""
	}
	return root
}

// scanWorkBuddySubagents 扫描所有 WorkBuddy 项目的子代理会话文件。
func scanWorkBuddySubagents() []pigoui.SubagentSession {
	root := workBuddySubagentsRoot()
	if root == "" {
		return nil
	}
	projects, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	out := make([]pigoui.SubagentSession, 0)
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		projectDir := filepath.Join(root, project.Name())
		sessions, err := os.ReadDir(projectDir)
		if err != nil {
			continue
		}
		for _, sess := range sessions {
			if !sess.IsDir() {
				continue
			}
			subDir := filepath.Join(projectDir, sess.Name(), "subagents")
			entries, err := os.ReadDir(subDir)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") ||
					!strings.HasPrefix(entry.Name(), "agent-") {
					continue
				}
				path := filepath.Join(subDir, entry.Name())
				title, updated, ok := workBuddySubagentMeta(path)
				if !ok {
					continue
				}
				out = append(out, pigoui.SubagentSession{
					ID:          "wb-sub:" + project.Name() + ":" + entry.Name(),
					Title:       title,
					ParentTitle: shortSessionID(sess.Name()),
					// 与 pigo 会话 ID 不冲突，面板按当前会话过滤时不会误收录。
					ParentSidebarID: "wb-session:" + project.Name() + ":" + sess.Name(),
					Source:          "WorkBuddy",
					Path:            path,
					UpdatedAt:       updated,
				})
			}
		}
	}
	return out
}

func shortSessionID(id string) string {
	if len(id) > 12 {
		return id[:12] + "…"
	}
	return id
}

// workBuddyEntry 是 WorkBuddy agent jsonl 里各事件共用的字段子集。
type workBuddyEntry struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Role      string `json:"role"`
	Timestamp int64  `json:"timestamp"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	RawContent []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"rawContent"`
	CallID    string `json:"callId"`
	Arguments string `json:"arguments"`
	Status    string `json:"status"`
	Name      string `json:"name"`
	Output    struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"output"`
	ProviderData struct {
		Agent                string `json:"agent"`
		ArgumentsDisplayText string `json:"argumentsDisplayText"`
		IsSubAgent           bool   `json:"isSubAgent"`
		ToolResult           struct {
			Content string `json:"content"`
		} `json:"toolResult"`
	} `json:"providerData"`
}

func (e workBuddyEntry) text() string {
	var b strings.Builder
	for _, c := range e.Content {
		if c.Text != "" {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

func (e workBuddyEntry) reasoningText() string {
	var b strings.Builder
	for _, c := range e.RawContent {
		if c.Text != "" {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

// workBuddySubagentMeta 取文件首个用户消息做标题，agent 名做前缀，mtime 做时间。
func workBuddySubagentMeta(path string) (title string, updated time.Time, ok bool) {
	st, err := os.Stat(path)
	if err != nil {
		return "", time.Time{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return "", time.Time{}, false
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	agent := ""
	first := ""
	lines := 0
	for scanner.Scan() {
		lines++
		var e workBuddyEntry
		if json.Unmarshal(bytes.TrimSpace(scanner.Bytes()), &e) != nil {
			continue
		}
		if e.ProviderData.Agent != "" {
			agent = e.ProviderData.Agent
		}
		if e.Type == "message" && e.Role == "user" && first == "" {
			first = firstLine(e.text())
		}
		// agent 名通常出现在用户消息之后的首个工具事件；多扫几行拿到它，
		// 但要设上限，避免为大文件把整段事件流读一遍。
		if first != "" && (agent != "" || lines >= 64) {
			break
		}
	}
	if first == "" {
		first = "未命名子代理会话"
	}
	if agent != "" {
		first = agent + " · " + first
	}
	return first, st.ModTime(), true
}

// readWorkBuddyMessages 把 WorkBuddy 的事件流解析成只读转录。
// reasoning 与 function_call/result 都作为独立消息展示，保留子代理的“过程”。
func readWorkBuddyMessages(path string) ([]pigoui.Message, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	out := make([]pigoui.Message, 0, 64)
	// 工具调用与结果在 WorkBuddy 的事件流里是两条事件；主时间线把它们合成
	// 一条带 ToolName/ToolInput/输出的消息，这里按 callId 配对后再入列。
	byCall := make(map[string]int, 16)
	turn := 0
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var e workBuddyEntry
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		var role, body, toolName, toolInput, toolStatus, toolCompletedAt string
		switch e.Type {
		case "message":
			body = e.text()
			switch e.Role {
			case "user":
				role, turn = "user", turn+1
			case "assistant":
				role = "assistant"
			default:
				continue
			}
		case "reasoning":
			body = e.reasoningText()
			role = "reasoning"
		case "function_call":
			role, toolName, toolStatus = "tool", e.Name, "running"
			toolInput = strings.TrimSpace(e.Arguments)
			if toolInput == "" || toolInput == "{}" || toolInput == "[]" {
				// 有些事件只给一份人类可读的入参摘要，JSON 入参是空的。
				toolInput = strings.TrimSpace(e.ProviderData.ArgumentsDisplayText)
			}
		case "function_call_result":
			role, toolName, toolStatus = "tool", e.Name, "completed"
			body = e.Output.Text
			if strings.TrimSpace(body) == "" {
				body = e.ProviderData.ToolResult.Content
			}
			status := strings.ToLower(strings.TrimSpace(e.Status))
			if strings.Contains(status, "fail") || strings.Contains(status, "error") {
				toolStatus = "failed"
			}
			if e.Timestamp > 0 {
				toolCompletedAt = time.UnixMilli(e.Timestamp).Format(time.RFC3339)
			}
			if idx, ok := byCall[e.CallID]; ok && e.CallID != "" {
				out[idx].Text = strings.TrimSpace(body)
				out[idx].ToolStatus = toolStatus
				out[idx].ToolCompletedAt = toolCompletedAt
				continue
			}
		default:
			continue
		}
		body = strings.TrimSpace(body)
		// 工具调用本身没有输出文本，但要入列等待结果配对。
		if body == "" && role != "tool" {
			continue
		}
		if len(body) > 8000 {
			body = body[:8000] + "\n…（已截断，原文见 jsonl）"
		}
		created := ""
		if e.Timestamp > 0 {
			created = time.UnixMilli(e.Timestamp).Format(time.RFC3339)
		}
		msg := pigoui.Message{
			ID:              e.ID,
			Role:            role,
			Text:            body,
			CreatedAt:       created,
			TurnIndex:       turn,
			ToolName:        toolName,
			ToolInput:       toolInput,
			ToolStatus:      toolStatus,
			ToolCompletedAt: toolCompletedAt,
		}
		if role == "tool" && e.CallID != "" {
			byCall[e.CallID] = len(out)
		}
		out = append(out, msg)
	}
	if err := scanner.Err(); err != nil {
		return out, err
	}
	return out, nil
}
