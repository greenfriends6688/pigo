package piagent

// 真实冒烟测试：对本机安装的 pi 逐条验证本轮新接的 RPC 命令（fork/clone/
// switch_session/get_tree/get_fork_messages/get_commands/get_session_stats/
// set_session_name/compact），确认 pi 真的认识这些命令——协议假设错了这里会当场爆。
// 设置 PIGO_PI_SMOKE=1 启用。会话文件是手工写好的最小合法 jsonl（带一条用户消息，
// 让 fork 有可分叉的条目）；临时 agentDir 没有凭据，需要模型调用的 compact 会以
// provider 错误失败，那同样是「命令被识别」的证据。
//
// 实测教训（2026-11-21）：get_tree 的 leafId 不能当 fork 的 entry ID（会返回
// "Invalid entry ID for forking"）——fork 必须落在 get_fork_messages 回报的
// 用户消息条目上，UI 走的正是这条路。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigo/internal/piagent/wire"
)

// writeSmokeSession 在 agentDir 下写一个最小合法会话：header + model_change +
// thinking_level_change + 一条用户消息（即真实会话的条目形状）。
func writeSmokeSession(t *testing.T, agentDir, cwd string) string {
	t.Helper()
	dir := filepath.Join(agentDir, "sessions", sessionsDirName(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	header := `{"type":"session","version":3,"id":"01a1fb38-0000-4000-8000-000000000001","timestamp":"2026-11-21T00:00:00.000Z","cwd":"` + cwd + `"}`
	modelChange := `{"type":"model_change","id":"5a2fc7f3","parentId":null,"timestamp":"2026-11-21T00:00:00.100Z","provider":"new-provider","modelId":"deepseek-v4.1-flash"}`
	thinking := `{"type":"thinking_level_change","id":"d26a580f","parentId":"5a2fc7f3","timestamp":"2026-11-21T00:00:00.100Z","thinkingLevel":"high"}`
	userMsg := `{"type":"message","id":"3b6178a6","parentId":"d26a580f","timestamp":"2026-11-21T00:00:00.200Z","message":{"role":"user","content":[{"type":"text","text":"pigo 冒烟测试的种子消息"}],"timestamp":1763673600000}}`
	path := filepath.Join(dir, "2026-11-21T00-00-00-000Z_01a1fb38-0000-4000-8000-000000000001.jsonl")
	content := strings.Join([]string{header, modelChange, thinking, userMsg}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// sessionsDirName 复刻 pi 的 cwd 编码（sessions.DirName 在另一包，本地最小实现）。
func sessionsDirName(cwd string) string {
	s := cwd
	if len(s) > 0 && (s[0] == '/' || s[0] == '\\') {
		s = s[1:]
	}
	s = strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(s)
	return "--" + s + "--"
}

func TestSmokePiCommandSurface(t *testing.T) {
	if os.Getenv("PIGO_PI_SMOKE") != "1" {
		t.Skip("set PIGO_PI_SMOKE=1 to run the real pi command surface smoke test")
	}
	pi := wire.DiscoverPi()
	if pi == "" {
		t.Skip("pi not found on PATH or through the login shell")
	}

	agentDir, workDir := t.TempDir(), t.TempDir()
	sessionPath := writeSmokeSession(t, agentDir, workDir)

	transport, err := wire.NewStdioTransport(wire.Options{
		PiPath:      pi,
		Cwd:         workDir,
		AgentDir:    agentDir,
		SessionPath: sessionPath,
	})
	if err != nil {
		t.Fatalf("spawn pi: %v", err)
	}
	client := wire.NewClient(transport, nil, nil)
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// call 发命令并要求拿到应答帧（Success=false 的帧也会返回，错误看 frame.Error）。
	call := func(name string, cmd wire.Command) *wire.Frame {
		t.Helper()
		frame, err := client.Call(ctx, cmd)
		if err != nil {
			t.Fatalf("%s: %v (stderr: %s)", name, err, transport.StderrTail())
		}
		if frame == nil {
			t.Fatalf("%s: 空应答帧 (stderr: %s)", name, transport.StderrTail())
		}
		return frame
	}
	// recognized 断言：即使业务失败，pi 也必须认识这条命令（不能是 unknown command）。
	recognized := func(name string, frame *wire.Frame) {
		t.Helper()
		low := strings.ToLower(frame.Error)
		for _, marker := range []string{"unknown", "unrecognized", "invalid command", "no such command"} {
			if strings.Contains(low, marker) {
				t.Fatalf("%s: pi 不认识该命令: %s", name, frame.Error)
			}
		}
	}

	// 1. get_state：确认恢复的就是手工会话。
	frame := call("get_state", wire.Command{wire.FType: wire.CmdGetState})
	if !frame.Success {
		t.Fatalf("get_state failed: %s (stderr: %s)", frame.Error, transport.StderrTail())
	}
	original := sessionIDFromState(frame.Data)
	if original == "" {
		t.Fatalf("get_state 无会话文件: %s", string(frame.Data))
	}
	t.Logf("get_state ok, session=%s", filepath.Base(original))

	// 2. get_commands：斜杠命令目录。
	frame = call("get_commands", getCommandsCommand())
	recognized("get_commands", frame)
	t.Logf("get_commands success=%v", frame.Success)

	// 3. get_fork_messages：种子用户消息必须出现在分叉候选里。
	frame = call("get_fork_messages", forkMessagesCommand())
	recognized("get_fork_messages", frame)
	if !frame.Success {
		t.Fatalf("get_fork_messages failed: %s", frame.Error)
	}
	msgs, err := parseForkMessages(frame.Data)
	if err != nil {
		t.Fatalf("解析 get_fork_messages: %v", err)
	}
	if len(msgs) == 0 {
		t.Fatalf("get_fork_messages 为空，种子用户消息未被识别: %s", string(frame.Data))
	}
	forkEntryID := msgs[len(msgs)-1].EntryID
	t.Logf("get_fork_messages ok, %d 条, 最新 entry=%s", len(msgs), forkEntryID)

	// 4. get_tree：分支树。
	frame = call("get_tree", getTreeCommand())
	recognized("get_tree", frame)
	if !frame.Success {
		t.Fatalf("get_tree failed: %s", frame.Error)
	}
	if _, err := parseBranchTree(frame.Data); err != nil {
		t.Fatalf("解析 get_tree: %v", err)
	}
	t.Log("get_tree ok")

	// 5. bash：`!` 直跑命令不走模型，还会把当前会话落盘（clone 的前置条件）。
	frame = call("bash", wire.Command{wire.FType: wire.CmdBash, "command": "true"})
	recognized("bash", frame)
	if !frame.Success {
		t.Fatalf("bash failed: %s", frame.Error)
	}
	t.Log("bash ok")

	// 6. clone：复制当前分支成第三个文件并切换。
	// 已知协议细节：clone 要求会话已保存过（刚 fork 出的新文件上 clone 会报
	// "This session has not been saved yet"），所以先 bash 落盘再 clone。
	frame = call("clone", cloneCommand())
	recognized("clone", frame)
	if !frame.Success {
		t.Fatalf("clone failed: %s", frame.Error)
	}
	frame = call("get_state after clone", wire.Command{wire.FType: wire.CmdGetState})
	cloned := sessionIDFromState(frame.Data)
	if cloned == "" || cloned == original {
		t.Fatalf("clone 后会话未切换: original=%s now=%s", original, cloned)
	}
	t.Logf("clone ok, new session=%s", filepath.Base(cloned))

	// 7. switch_session：切回最初会话。
	frame = call("switch_session", switchSessionCommand(original))
	recognized("switch_session", frame)
	if !frame.Success {
		t.Fatalf("switch_session failed: %s", frame.Error)
	}
	frame = call("get_state after switch", wire.Command{wire.FType: wire.CmdGetState})
	if sid := sessionIDFromState(frame.Data); sid != original {
		t.Fatalf("switch_session 未回到原会话: want=%s now=%s", original, sid)
	}
	t.Log("switch_session ok")

	// 8. fork(用户消息条目)：分叉出新会话文件并就地切换。
	frame = call("fork", forkCommand(forkEntryID))
	recognized("fork", frame)
	if !frame.Success {
		t.Fatalf("fork failed: %s", frame.Error)
	}
	frame = call("get_state after fork", wire.Command{wire.FType: wire.CmdGetState})
	forked := sessionIDFromState(frame.Data)
	if forked == "" || forked == original {
		t.Fatalf("fork 后会话未切换: original=%s now=%s", original, forked)
	}
	t.Logf("fork ok, new session=%s", filepath.Base(forked))

	// 9. set_session_name：改名。
	frame = call("set_session_name", setSessionNameCommand("pigo 冒烟"))
	recognized("set_session_name", frame)
	if !frame.Success {
		t.Fatalf("set_session_name failed: %s", frame.Error)
	}

	// 10. get_session_stats：统计。
	frame = call("get_session_stats", getSessionStatsCommand())
	recognized("get_session_stats", frame)
	t.Logf("get_session_stats success=%v", frame.Success)

	// 11. compact：需要模型调用；临时 agentDir 没有凭据，预期业务失败，
	// 但绝不能是「不认识命令」——那就是协议假设错了。
	frame = call("compact", compactCommand(""))
	recognized("compact", frame)
	if frame.Success {
		result, err := parseCompactionResult(frame.Data)
		if err != nil {
			t.Fatalf("解析 compact 结果: %v (%s)", err, string(frame.Data))
		}
		t.Logf("compact ok: summary=%dB before=%d after=%d",
			len(result.Summary), result.TokensBefore, result.EstimatedTokensAfter)
	} else {
		t.Logf("compact 被识别但按预期失败（无凭据）: %s", frame.Error)
	}
}
