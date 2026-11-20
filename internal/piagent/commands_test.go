package piagent

// 会话级命令的载荷构造与应答解析测试：不 spawn pi 进程，只覆盖 piagent 发出的请求形状
// 与 parse* 系列对 rpc-types.d.ts 应答形状的兼容性。

import (
	"encoding/json"
	"strings"
	"testing"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

func TestCompactCommandPayload(t *testing.T) {
	bare := compactCommand("")
	if bare[wire.FType] != wire.CmdCompact {
		t.Fatalf("compact command type = %v, want %q", bare[wire.FType], wire.CmdCompact)
	}
	if _, ok := bare[wire.FCustomInstructions]; ok {
		t.Fatalf("bare compact should not carry customInstructions: %v", bare)
	}
	withNote := compactCommand("保留代码上下文")
	if withNote[wire.FCustomInstructions] != "保留代码上下文" {
		t.Fatalf("customInstructions = %v", withNote[wire.FCustomInstructions])
	}
}

func TestForkCloneSwitchPayloads(t *testing.T) {
	if got := forkCommand("entry-1")[wire.FEntryId]; got != "entry-1" {
		t.Fatalf("fork entryId = %v", got)
	}
	if got := forkCommand("entry-1")[wire.FType]; got != wire.CmdFork {
		t.Fatalf("fork type = %v", got)
	}
	if got := cloneCommand()[wire.FType]; got != wire.CmdClone {
		t.Fatalf("clone type = %v", got)
	}
	if _, ok := cloneCommand()[wire.FEntryId]; ok {
		t.Fatalf("pi RPC clone takes no leafId param: %v", cloneCommand())
	}
	sw := switchSessionCommand("/tmp/s.jsonl")
	if sw[wire.FType] != wire.CmdSwitchSession || sw[wire.FSessionPath] != "/tmp/s.jsonl" {
		t.Fatalf("switch_session payload = %v", sw)
	}
}

func TestQueryCommandPayloads(t *testing.T) {
	if got := getTreeCommand()[wire.FType]; got != wire.CmdGetTree {
		t.Fatalf("get_tree type = %v", got)
	}
	if got := getSessionStatsCommand()[wire.FType]; got != wire.CmdGetSessionStats {
		t.Fatalf("get_session_stats type = %v", got)
	}
	if got := getCommandsCommand()[wire.FType]; got != wire.CmdGetCommands {
		t.Fatalf("get_commands type = %v", got)
	}
	if got := forkMessagesCommand()[wire.FType]; got != wire.CmdGetForkMessages {
		t.Fatalf("get_fork_messages type = %v", got)
	}
	rename := setSessionNameCommand("修复登录")
	if rename[wire.FType] != wire.CmdSetSessionName || rename[wire.FName] != "修复登录" {
		t.Fatalf("set_session_name payload = %v", rename)
	}
}

func TestParseCompactionResult(t *testing.T) {
	raw := json.RawMessage(`{"summary":"摘要","firstKeptEntryId":"e1","tokensBefore":120000,"estimatedTokensAfter":12000}`)
	out, err := parseCompactionResult(raw)
	if err != nil {
		t.Fatalf("parseCompactionResult: %v", err)
	}
	if out.Summary != "摘要" || out.TokensBefore != 120000 || out.EstimatedTokensAfter != 12000 {
		t.Fatalf("unexpected result: %+v", out)
	}
	// estimatedTokensAfter 是可选字段：缺失时保持 0。
	if _, err := parseCompactionResult(json.RawMessage(`{"tokensBefore":5}`)); err != nil {
		t.Fatalf("parse without estimatedTokensAfter: %v", err)
	}
}

func TestParseForkMessages(t *testing.T) {
	raw := json.RawMessage(`{"messages":[{"entryId":"m1","text":"第一条"},{"entryId":"m2","text":"第二条"}]}`)
	out, err := parseForkMessages(raw)
	if err != nil {
		t.Fatalf("parseForkMessages: %v", err)
	}
	if len(out) != 2 || out[0].EntryID != "m1" || out[0].Text != "第一条" || out[1].EntryID != "m2" {
		t.Fatalf("unexpected messages: %+v", out)
	}
	// entryId 为空的条目会被过滤。
	out, err = parseForkMessages(json.RawMessage(`{"messages":[{"text":"no id"},{"entryId":"m3","text":""}]}`))
	if err != nil || len(out) != 1 || out[0].EntryID != "m3" {
		t.Fatalf("empty entryId filtering failed: %+v err=%v", out, err)
	}
}

const branchTreeSample = `{
  "tree": [
    {"entry": {"id": "root", "parentId": null, "type": "message", "message": {"role": "user", "content": "第一问"}},
     "children": [
       {"entry": {"id": "a1", "parentId": "root", "type": "message", "message": {"role": "assistant", "content": [{"type": "text", "text": "回答一"}]}},
        "children": [
          {"entry": {"id": "u2", "parentId": "a1", "type": "message", "message": {"role": "user", "content": "第二问"}}, "children": []}
        ]},
       {"entry": {"id": "b1", "parentId": "root", "type": "message", "message": {"role": "assistant", "content": [{"type": "text", "text": "回答二"}]}}, "children": []}
     ]}
  ],
  "leafId": "u2"
}`

func TestParseBranchTree(t *testing.T) {
	tree, err := parseBranchTree(json.RawMessage(branchTreeSample))
	if err != nil {
		t.Fatalf("parseBranchTree: %v", err)
	}
	if tree.LeafID != "u2" || len(tree.Roots) != 1 {
		t.Fatalf("unexpected tree: %+v", tree)
	}
	root := tree.Roots[0]
	if root.ID != "root" || root.Role != "user" || !strings.HasPrefix(root.Preview, "第一问") {
		t.Fatalf("root node unexpected: %+v", root)
	}
	// 数组型 content 只取第一个 text 块。
	if len(root.Children) != 2 || root.Children[0].Preview != "回答一" || root.Children[1].Preview != "回答二" {
		t.Fatalf("children unexpected: %+v", root.Children)
	}
	// 长预览截断。
	long := strings.Repeat("长", branchPreviewLimit+10)
	tree, err = parseBranchTree(json.RawMessage(`{"tree":[{"entry":{"id":"x","type":"message","message":{"role":"user","content":` + quoteJSON(long) + `}},"children":[]}],"leafId":"x"}`))
	if err != nil {
		t.Fatalf("parse long preview: %v", err)
	}
	if got := []rune(tree.Roots[0].Preview); len(got) != branchPreviewLimit+1 || !strings.HasSuffix(tree.Roots[0].Preview, "…") {
		t.Fatalf("preview not truncated: %d runes %q", len(got), tree.Roots[0].Preview)
	}
}

func quoteJSON(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func TestParseSessionStats(t *testing.T) {
	raw := json.RawMessage(`{"sessionId":"s1","userMessages":3,"assistantMessages":4,"toolCalls":7,"totalMessages":14,"tokens":{"input":100,"output":50,"total":150},"cost":0.25}`)
	out, err := parseSessionStats(raw)
	if err != nil {
		t.Fatalf("parseSessionStats: %v", err)
	}
	if out.SessionID != "s1" || out.UserMessages != 3 || out.ToolCalls != 7 || out.TotalTokens != 150 || out.CostUSD != 0.25 {
		t.Fatalf("unexpected stats: %+v", out)
	}
}

func TestParseSlashCommands(t *testing.T) {
	raw := json.RawMessage(`{"commands":[{"name":"mycmd","description":"扩展命令","source":"extension"},{"name":"skill:review","description":"","source":"skill"},{"name":"","description":"无名字"}]}`)
	out, err := parseSlashCommands(raw)
	if err != nil {
		t.Fatalf("parseSlashCommands: %v", err)
	}
	if len(out) != 2 || out[0].Name != "mycmd" || out[0].Source != "extension" || out[1].Name != "skill:review" {
		t.Fatalf("unexpected commands: %+v", out)
	}
}

// commandSession 的守卫逻辑：会话为空时直接拒绝，不起进程。
func TestCommandSessionRequiresSessionID(t *testing.T) {
	h := New(Options{})
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.commandSession(t.Context(), harness.SessionCommand{ThreadID: "t1"}); err == nil || !strings.Contains(err.Error(), "会话还没有内容") {
		t.Fatalf("expected empty-session error, got %v", err)
	}
}

// ts 引擎的固定错误另见 internal/providers/pi；这里锁住纯 Go 引擎的接口实现面。
func TestHarnessImplementsSessionInterfaces(t *testing.T) {
	var h any = New(Options{})
	t.Cleanup(func() { _ = h.(*Harness).Close() })
	for _, ok := range []bool{
		func() bool { _, ok := h.(harness.ContextCompactor); return ok }(),
		func() bool { _, ok := h.(harness.SessionForker); return ok }(),
		func() bool { _, ok := h.(harness.BranchLister); return ok }(),
		func() bool { _, ok := h.(harness.SessionQuery); return ok }(),
	} {
		if !ok {
			t.Fatalf("piagent Harness missing a session-command interface")
		}
	}
}
