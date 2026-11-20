package sessions

import (
	"os"
	"strings"
	"testing"
)

// mkEntry 构造一个测试条目。
func mkEntry(id, parent, typ string) Entry {
	return Entry{Type: typ, ID: id, ParentID: parent}
}

// mkMsg 构造一个指定角色的 message 条目。
func mkMsg(id, parent, role string) Entry {
	return Entry{Type: "message", ID: id, ParentID: parent, Message: &EntryMessage{Role: role}}
}

// TestSliceEntriesLinearChain 线性文件（真实 pi 会话目前都是这种）退化为「从尾部
// 往前取 N 个可见条目」。
func TestSliceEntriesLinearChain(t *testing.T) {
	entries := []Entry{
		{Type: "session", ID: "sess"},
		mkMsg("e1", "", "user"),                                       // user（可见）
		mkMsg("e2", "e1", "toolResult"),                               // toolResult（不计量）
		mkEntry("e3", "e2", "model_change"),                           // 元数据（不计量）
		mkMsg("e4", "e3", "assistant"),                                // assistant（可见）
		mkMsg("e5", "e4", "user"),                                     // user（可见）
		{Type: "compaction", ID: "e6", ParentID: "e5", Summary: "压缩"}, // 可见
		mkMsg("e7", "e6", "assistant"),                                // assistant（可见）
	}
	slice := SliceEntries(entries, "", 3, false)
	if len(slice) != 3 || slice[0].ID != "e5" || slice[1].ID != "e6" || slice[2].ID != "e7" {
		t.Fatalf("slice = %+v", slice)
	}
	if !SliceHasMore(slice) {
		t.Fatal("slice older than root should have more")
	}
	full := SliceEntries(entries, "", 0, false)
	if len(full) != 7 || full[0].ID != "e1" || full[6].ID != "e7" {
		t.Fatalf("full slice = %+v", full)
	}
	if SliceHasMore(full) {
		t.Fatal("full slice should not have more")
	}
}

// TestSliceEntriesBranchedTree 合成一个带分叉的文件（当前真实样本里没有，API 按
// 树实现）：线性 1..6 后从 e3 分出 7、8。激活分支从叶子 e8 走父链应跳过 e4..e6。
func TestSliceEntriesBranchedTree(t *testing.T) {
	entries := []Entry{
		{Type: "session", ID: "sess"},
		mkMsg("e1", "", "user"),
		mkMsg("e2", "e1", "assistant"),
		mkMsg("e3", "e2", "user"),
		mkMsg("e4", "e3", "assistant"), // 旧分支尾部（被放弃）
		mkMsg("e5", "e4", "user"),
		mkMsg("e6", "e5", "assistant"),
		mkMsg("e7", "e3", "assistant"), // 新分支：父指向 e3
		mkMsg("e8", "e7", "assistant"),
	}
	// 不限长度：整条激活分支是 e1 e2 e3 e7 e8。
	slice := SliceEntries(entries, "", 0, false)
	got := make([]string, 0, len(slice))
	for _, e := range slice {
		got = append(got, e.ID)
	}
	want := []string{"e1", "e2", "e3", "e7", "e8"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("active branch = %v, want %v", got, want)
	}
	// 尾部 2 条可见：e7 e8。
	slice = SliceEntries(entries, "", 2, false)
	if len(slice) != 2 || slice[0].ID != "e7" || slice[1].ID != "e8" {
		t.Fatalf("tail slice = %+v", slice)
	}
	if !SliceHasMore(slice) {
		t.Fatal("branched tail should have more (parent e3)")
	}
	// 指定叶子 + excludeLeaf：翻页时从 e8 的父条目往前取。
	slice = SliceEntries(entries, "e8", 2, true)
	if len(slice) != 2 || slice[0].ID != "e3" || slice[1].ID != "e7" {
		t.Fatalf("excludeLeaf slice = %+v", slice)
	}
}

// TestEntriesToMessagesFidelity 验证结构化保真：thinking、工具调用与结果、
// compaction 边界都要活着，正文不再被 8000 rune 截断。
func TestEntriesToMessagesFidelity(t *testing.T) {
	longUser := strings.Repeat("长", 9000)
	longResult := strings.Repeat("输出", 70000) // 210k runes，远超 64k 上限
	entries := []Entry{
		{Type: "session", ID: "sess"},
		{Type: "message", ID: "u1", Message: &EntryMessage{Role: "user", Blocks: []Block{{Kind: "text", Text: longUser}}}},
		{Type: "message", ID: "a1", ParentID: "u1", Message: &EntryMessage{Role: "assistant", Blocks: []Block{
			{Kind: "thinking", Thinking: "内部推理"},
			{Kind: "toolCall", ToolCallID: "call-1", ToolName: "bash", Arguments: `{"command":"ls"}`},
			{Kind: "text", Text: "回答正文"},
		}}},
		{Type: "message", ID: "r1", ParentID: "a1", Timestamp: "2026-01-01T01:00:00Z", Message: &EntryMessage{
			Role: "toolResult", ToolCallID: "call-1", ToolName: "bash",
			Blocks: []Block{{Kind: "text", Text: longResult}},
		}},
		{Type: "compaction", ID: "c1", ParentID: "r1", Summary: "压缩摘要"},
		{Type: "message", ID: "u2", ParentID: "c1", Message: &EntryMessage{Role: "user", Blocks: []Block{{Kind: "text", Text: "继续"}}}},
		{Type: "model_change", ID: "m1", ParentID: "u2"},
		{Type: "message", ID: "a2", ParentID: "u2", Message: &EntryMessage{Role: "system", Blocks: []Block{{Kind: "text", Text: "preamble"}}}},
	}
	msgs := EntriesToMessages(entries)

	var user, think, tool, text, compaction *Message
	for i := range msgs {
		m := &msgs[i]
		switch {
		case m.ID == "u1":
			user = m
		case m.ID == "a1-think-1":
			think = m
		case m.ID == "a1-tool-1":
			tool = m
		case m.ID == "a1-text-1":
			text = m
		case m.ID == "c1":
			compaction = m
		}
	}
	if user == nil || len([]rune(user.Text)) != 9000 {
		t.Fatalf("user text truncated: got %d runes", func() int {
			if user == nil {
				return 0
			}
			return len([]rune(user.Text))
		}())
	}
	if think == nil || think.Kind != "thinking" || think.Text != "内部推理" || think.Role != "assistant" {
		t.Fatalf("thinking message = %+v", think)
	}
	if tool == nil || tool.Role != "tool" || tool.ToolName != "bash" || tool.ToolInput != `{"command":"ls"}` {
		t.Fatalf("tool message = %+v", tool)
	}
	// 工具结果配对进调用行：64k 上限，错误状态与完成时间带上。
	if got := len([]rune(tool.Text)); got != toolResultLimit {
		t.Fatalf("tool result runes = %d, want %d", got, toolResultLimit)
	}
	if tool.ToolCompletedAt == "" {
		t.Fatalf("tool completedAt missing: %+v", tool)
	}
	if text == nil || text.Text != "回答正文" || text.Kind != "" {
		t.Fatalf("assistant text = %+v", text)
	}
	if compaction == nil || compaction.Kind != "compaction" || compaction.Text != "压缩摘要" {
		t.Fatalf("compaction message = %+v", compaction)
	}
	for _, m := range msgs {
		if m.ID == "a2" || m.ID == "m1" || m.ID == "r1" {
			t.Fatalf("metadata/system entry leaked into messages: %+v", m)
		}
	}
	// 回合计数：u1 开第 1 回合，u2 开第 2 回合。
	if user.TurnIndex != 1 || text.TurnIndex != 1 || compaction.TurnIndex != 1 {
		t.Fatalf("turn indexes = %+v", msgs)
	}
	if msgs[len(msgs)-1].ID != "u2" || msgs[len(msgs)-1].TurnIndex != 2 {
		t.Fatalf("last message = %+v", msgs[len(msgs)-1])
	}
}

// TestEntriesToMessagesUnpairedResult 分页边界把配对的调用切在上一页时，结果
// 条目单独落一条 tool 消息，不丢内容。
func TestEntriesToMessagesUnpairedResult(t *testing.T) {
	entries := []Entry{
		{Type: "message", ID: "r1", Message: &EntryMessage{
			Role: "toolResult", ToolCallID: "call-1", ToolName: "read",
			Blocks: []Block{{Kind: "text", Text: "文件内容"}},
		}},
	}
	msgs := EntriesToMessages(entries)
	if len(msgs) != 1 || msgs[0].Role != "tool" || msgs[0].ToolName != "read" || msgs[0].Text != "文件内容" {
		t.Fatalf("msgs = %+v", msgs)
	}
}

// TestReadMessagesCapChange 兼容路径的截断口径：工具结果 64k，用户/助手不截断。
func TestReadMessagesCapChange(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/s.jsonl"
	data := strings.Join([]string{
		`{"type":"session","id":"s","timestamp":"2026-01-01T00:00:00Z","cwd":"/tmp"}`,
		`{"type":"message","id":"u1","parentId":null,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"` + strings.Repeat("问", 9000) + `"}}`,
		`{"type":"message","id":"t1","parentId":"u1","timestamp":"2026-01-01T00:00:02Z","message":{"role":"toolResult","toolName":"bash","content":"` + strings.Repeat("果", 70000) + `"}}`,
		`{"type":"message","id":"a1","parentId":"t1","timestamp":"2026-01-01T00:00:03Z","message":{"role":"assistant","content":"` + strings.Repeat("答", 9000) + `"}}`,
		"",
	}, "\n")
	if err := writeFile(path, data); err != nil {
		t.Fatal(err)
	}
	msgs, err := ReadMessages(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("msgs = %d", len(msgs))
	}
	if len([]rune(msgs[0].Text)) != 9000 {
		t.Fatalf("user text truncated to %d", len([]rune(msgs[0].Text)))
	}
	if got := len([]rune(msgs[1].Text)); got != toolResultLimit {
		t.Fatalf("tool text runes = %d, want %d", got, toolResultLimit)
	}
	if len([]rune(msgs[2].Text)) != 9000 {
		t.Fatalf("assistant text truncated to %d", len([]rune(msgs[2].Text)))
	}
}

func writeFile(path, data string) error {
	return os.WriteFile(path, []byte(data), 0o600)
}
