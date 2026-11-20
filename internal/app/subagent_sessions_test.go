package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadWorkBuddyMessages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent-test.jsonl")
	content := strings.Join([]string{
		`{"type":"session-meta","id":"m0","sessionId":"agent-test"}`,
		`{"type":"message","id":"m1","timestamp":1700000000000,"role":"user","content":[{"type":"input_text","text":"盘点这个仓库"}]}`,
		`{"type":"reasoning","id":"m2","timestamp":1700000001000,"rawContent":[{"type":"reasoning_text","text":"先看目录结构"}]}`,
		`{"type":"function_call","id":"m3","timestamp":1700000002000,"name":"Bash","providerData":{"agent":"Explore","argumentsDisplayText":"ls -la"},"arguments":"{}"}`,
		`{"type":"function_call_result","id":"m4","timestamp":1700000003000,"name":"Bash","output":{"type":"text","text":"total 8"}}`,
		`{"type":"message","id":"m5","timestamp":1700000004000,"role":"assistant","content":[{"type":"output_text","text":"看完了，共两个文件。"}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	msgs, err := readWorkBuddyMessages(path)
	if err != nil {
		t.Fatalf("readWorkBuddyMessages: %v", err)
	}
	if len(msgs) != 5 {
		t.Fatalf("want 5 messages, got %d: %+v", len(msgs), msgs)
	}
	wantRoles := []string{"user", "reasoning", "tool", "tool", "assistant"}
	for i, role := range wantRoles {
		if msgs[i].Role != role {
			t.Errorf("msg %d role = %q, want %q", i, msgs[i].Role, role)
		}
	}
	if !strings.Contains(msgs[2].Text, "Bash") || !strings.Contains(msgs[2].Text, "ls -la") {
		t.Errorf("function_call text = %q", msgs[2].Text)
	}
	if msgs[4].Text != "看完了，共两个文件。" {
		t.Errorf("assistant text = %q", msgs[4].Text)
	}

	title, updated, ok := workBuddySubagentMeta(path)
	if !ok {
		t.Fatal("workBuddySubagentMeta failed")
	}
	if !strings.Contains(title, "Explore") || !strings.Contains(title, "盘点这个仓库") {
		t.Errorf("title = %q", title)
	}
	if updated.IsZero() {
		t.Error("updated is zero")
	}
}
