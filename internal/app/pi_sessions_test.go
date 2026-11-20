package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pigo/internal/remote/wire"
	pigoui "pigo/internal/ui"
)

// TestPiSessionSourceScanAndRead 验证本地 pi 会话能被扫描进快照、能从 jsonl 读回消息。
func TestPiSessionSourceScanAndRead(t *testing.T) {
	agentDir := t.TempDir()
	sessionDir := filepath.Join(agentDir, "sessions", "--tmp--demo--")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessionDir, "2026-01-01T00-00-00-000Z_demo.jsonl")
	data := strings.Join([]string{
		`{"type":"session","version":3,"id":"demo","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}`,
		`{"type":"message","id":"u1","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"测试问题"}]}}`,
		`{坏行}`,
	}, "\n")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	src := NewPiSessionSource(nil, agentDir)
	src.refreshFull()
	items := src.LocalPiSessions()
	if len(items) != 1 {
		t.Fatalf("got %d sessions, want 1: %+v", len(items), items)
	}
	if items[0].ID != pigoui.LocalPiID(path) || items[0].Title != "测试问题" {
		t.Errorf("snapshot item = %+v", items[0])
	}
	msgs, err := src.LocalPiMessages(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Text != "测试问题" {
		t.Errorf("messages = %+v", msgs)
	}
}

// TestPiAdoptionFidelity 验证采用（OpenLocalPi 的读取半程）保留结构：
// thinking → thinking 消息、toolCall+toolResult 配对 → 带 ToolName 的 tool 消息、
// compaction → context_compacted 边界消息，正文不再被 8000 rune 截断。
func TestPiAdoptionFidelity(t *testing.T) {
	agentDir := t.TempDir()
	sessionDir := filepath.Join(agentDir, "sessions", "--tmp--demo--")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessionDir, "2026-01-01T00-00-00-000Z_demo.jsonl")
	longUser := strings.Repeat("问", 9000)
	longResult := strings.Repeat("果", 70000)
	data := strings.Join([]string{
		`{"type":"session","version":3,"id":"demo","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"` + longUser + `"}}`,
		`{"type":"message","id":"a1","parentId":"u1","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"内部推理"},{"type":"toolCall","id":"call-1","name":"bash","arguments":{"command":"ls"}},{"type":"text","text":"回答"}]}}`,
		`{"type":"message","id":"r1","parentId":"a1","timestamp":"2026-01-01T00:00:03Z","message":{"role":"toolResult","toolCallId":"call-1","toolName":"bash","content":"` + longResult + `"}}`,
		`{"type":"compaction","id":"c1","parentId":"r1","timestamp":"2026-01-01T00:00:04Z","summary":"压缩摘要"}`,
		`{"type":"message","id":"u2","parentId":"c1","timestamp":"2026-01-01T00:00:05Z","message":{"role":"user","content":"继续"}}`,
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	src := NewPiSessionSource(nil, agentDir)
	src.refreshFull()
	wireMsgs, err := src.structuralPiHistory(path)
	if err != nil {
		t.Fatal(err)
	}
	// u1 / think / tool / text / compaction / u2 = 6 条；坏行与元数据不进列表。
	if len(wireMsgs) != 6 {
		t.Fatalf("wire messages = %d, want 6: %+v", len(wireMsgs), wireMsgs)
	}
	get := func(id string) *wire.ThreadMessage {
		for i := range wireMsgs {
			if wireMsgs[i].ID == id {
				return &wireMsgs[i]
			}
		}
		return nil
	}
	u1 := get("u1")
	if u1 == nil || len([]rune(u1.Text)) != 9000 || u1.Role != "user" {
		t.Fatalf("u1 = %+v", u1)
	}
	think := get("a1-think-1")
	if think == nil || think.Role != "assistant" || think.Kind == nil || *think.Kind != "thinking" || think.Text != "内部推理" {
		t.Fatalf("think = %+v", think)
	}
	tool := get("a1-tool-1")
	if tool == nil || tool.Role != "tool" || tool.Kind == nil || *tool.Kind != "tool" ||
		tool.ToolName == nil || *tool.ToolName != "bash" ||
		tool.ToolInput == nil || *tool.ToolInput != `{"command":"ls"}` ||
		tool.ToolStatus == nil || *tool.ToolStatus != "completed" || tool.Text == "" {
		t.Fatalf("tool = %+v", tool)
	}
	if got := len([]rune(tool.Text)); got != 64<<10 {
		t.Fatalf("tool result runes = %d, want %d", got, 64<<10)
	}
	text := get("a1-text-1")
	if text == nil || text.Role != "assistant" || text.Text != "回答" || text.Kind != nil {
		t.Fatalf("text = %+v", text)
	}
	comp := get("c1")
	if comp == nil || comp.Role != "system" || comp.Kind == nil || *comp.Kind != "context_compacted" || comp.Text != "压缩摘要" {
		t.Fatalf("compaction = %+v", comp)
	}
	// 回合计数：u1 开第 1 回合，u2 开第 2 回合。
	if u1.TurnIndex != 1 || get("u2").TurnIndex != 2 {
		t.Fatalf("turn indexes wrong: %+v", wireMsgs)
	}

	// LocalPiMessages（子代理面板路径）同样保留结构，思考在 UI 侧为 reasoning。
	uiMsgs, err := src.LocalPiMessages(path)
	if err != nil {
		t.Fatal(err)
	}
	var sawReasoning, sawTool bool
	for _, m := range uiMsgs {
		if m.ID == "a1-think-1" {
			sawReasoning = m.Role == "reasoning" && m.Text == "内部推理"
		}
		if m.ID == "a1-tool-1" {
			sawTool = m.Role == "tool" && m.ToolName == "bash"
		}
	}
	if !sawReasoning || !sawTool {
		t.Fatalf("LocalPiMessages lost structure: %+v", uiMsgs)
	}
}
