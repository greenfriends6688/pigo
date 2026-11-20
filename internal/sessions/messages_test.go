package sessions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadMessagesSkipsBrokenLinesAndKeepsOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	data := strings.Join([]string{
		`{"type":"session","id":"s1","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}`,
		`{"type":"message","id":"u1","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"你好"}]}}`,
		`{not json}`,
		`{"type":"message","id":"a1","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"内部推理"},{"type":"text","text":"回答"}]}}`,
		`{"type":"message","id":"t1","timestamp":"2026-01-01T00:00:03Z","message":{"role":"toolResult","content":"工具结果"}}`,
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	msgs, err := ReadMessages(path, &warnings)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("got %d messages, want 3: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != "user" || msgs[0].Text != "你好" || msgs[0].TurnIndex != 1 {
		t.Errorf("first message = %+v", msgs[0])
	}
	if msgs[1].Role != "assistant" || strings.Contains(msgs[1].Text, "内部推理") || msgs[1].Text != "回答" {
		t.Errorf("assistant message = %+v", msgs[1])
	}
	if msgs[2].Role != "tool" || msgs[2].Text != "工具结果" {
		t.Errorf("tool message = %+v", msgs[2])
	}
	if len(warnings) != 1 {
		t.Errorf("got %d warnings, want 1: %v", len(warnings), warnings)
	}
}
