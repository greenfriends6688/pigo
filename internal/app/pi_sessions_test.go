package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
