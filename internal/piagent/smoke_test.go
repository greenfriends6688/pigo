package piagent

// 真实冒烟测试：本机装了 pi 时才跑。设置 PIGO_PI_SMOKE=1 启用，CI 上没有 pi 时自动跳过。
// 它真的 spawn 一个 `pi --mode rpc` 子进程，发 get_state，并断言拿到 success 应答与
// 会话文件——传输层、JSONL 分帧、应答路由和 pi 的启动参数都会被覆盖。

import (
	"context"
	"os"
	"testing"
	"time"

	"pigo/internal/piagent/wire"
)

func TestSmokePiGetState(t *testing.T) {
	if os.Getenv("PIGO_PI_SMOKE") != "1" {
		t.Skip("set PIGO_PI_SMOKE=1 to run the real pi smoke test")
	}
	pi := wire.DiscoverPi()
	if pi == "" {
		t.Skip("pi not found on PATH or through the login shell")
	}

	agentDir := t.TempDir()
	workDir := t.TempDir()
	transport, err := wire.NewStdioTransport(wire.Options{
		PiPath:   pi,
		Cwd:      workDir,
		AgentDir: agentDir,
	})
	if err != nil {
		t.Fatalf("spawn pi: %v", err)
	}
	client := wire.NewClient(transport, nil, nil)
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	frame, err := client.Call(ctx, wire.Command{wire.FType: wire.CmdGetState})
	if err != nil {
		t.Fatalf("get_state: %v (stderr: %s)", err, transport.StderrTail())
	}
	if frame == nil || !frame.Success {
		t.Fatalf("get_state failed: %+v (stderr: %s)", frame, transport.StderrTail())
	}
	sessionID := sessionIDFromState(frame.Data)
	if sessionID == "" {
		t.Fatalf("get_state response has no sessionFile/sessionId: %s", string(frame.Data))
	}
	t.Logf("pi=%s pid=%d", pi, wire.PID(transport))
	t.Logf("get_state success=%v session=%s", frame.Success, sessionID)
	if window := contextWindowFromState(frame.Data); window > 0 {
		t.Logf("model contextWindow=%d", window)
	}
}
