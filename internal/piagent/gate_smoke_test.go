package piagent

// 真实门禁冒烟测试：设置 PIGO_GATE_SMOKE=1 启用。它走与 Harness.Run 相同的启动路径，
// 用 -e 把随包内嵌的门禁扩展交给本机 pi，然后只发 get_state（不触发模型，不产生费用），
// 从子进程命令行确认 -e 与扩展绝对路径确实传到了 pi，并校验门禁文件按本轮模式写好。

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

func TestSmokeGateExtension(t *testing.T) {
	if os.Getenv("PIGO_GATE_SMOKE") != "1" {
		t.Skip("set PIGO_GATE_SMOKE=1 to run the real gate smoke test")
	}
	pi := wire.DiscoverPi()
	if pi == "" {
		t.Skip("pi not found on PATH or through the login shell")
	}

	gate, bridge, err := extensionPaths()
	if err != nil {
		t.Fatalf("安装内嵌扩展失败: %v", err)
	}
	for _, path := range []string{gate, bridge} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("检查扩展 %s: %v", path, err)
		}
		if !filepath.IsAbs(path) {
			t.Fatalf("扩展路径不是绝对路径: %s", path)
		}
		t.Logf("内嵌扩展: %s (%d 字节)", path, info.Size())
	}

	h := New(Options{Binary: pi})
	defer func() { _ = h.Close() }()
	turn := harness.Turn{
		ID:      "gate-smoke",
		Mode:    harness.ModeReadOnly,
		WorkDir: t.TempDir(),
	}
	if err := h.prepareGate(turn); err != nil {
		t.Fatalf("写入门禁文件: %v", err)
	}

	// 与真实一轮相同的参数与环境变量计算路径。
	spec := h.planLaunch(turn)
	if !containsArg(spec.args, "-e", gate) {
		t.Fatalf("启动参数里没有 -e %s: %v", gate, spec.args)
	}
	if !containsEnv(spec.env, gateEnvVar, h.gatePath) || !containsEnv(spec.env, gateAliasEnvVar, h.gatePath) {
		t.Fatalf("启动环境里没有门禁文件路径: %v", spec.env)
	}
	content, err := os.ReadFile(h.gatePath)
	if err != nil {
		t.Fatalf("读取门禁文件: %v", err)
	}
	if !strings.Contains(string(content), `"runtimeMode":"readonly"`) {
		t.Fatalf("门禁文件没有写入 readonly 模式: %s", content)
	}
	t.Logf("启动参数: %v", spec.args)

	// 注入 MCP 服务后，桥扩展作为第二个 -e 追加，PIGO_/MCODE_ 两个变量都会写入。
	h.opts.BuiltinMCP = harness.BuiltinMCP{URL: "http://127.0.0.1:1/mcp", Token: "probe"}
	mcpSpec := h.planLaunch(turn)
	if !containsArg(mcpSpec.args, "-e", bridge) {
		t.Fatalf("MCP 桥扩展没有作为第二个 -e 加载: %v", mcpSpec.args)
	}
	if !envContains(mcpSpec.env, mcpServersEnv, `"name":"mcode"`) ||
		!envContains(mcpSpec.env, mcpAliasEnvVar, `"name":"mcode"`) {
		t.Fatalf("MCP 服务清单没有写入启动环境: %v", mcpSpec.env)
	}
	t.Logf("MCP 桥启动参数: %v", mcpSpec.args)

	// transport 会把实际交给 exec.Command 的 argv 记到日志里，用它核对 -e 参数。
	logPath := filepath.Join(t.TempDir(), "pi.log")
	h.opts.LogPath = logPath
	transport, err := wire.NewStdioTransport(h.wireOptions(turn, spec))
	if err != nil {
		t.Fatalf("spawn 带 gate 的 pi: %v", err)
	}
	defer func() { _ = transport.Close() }()
	pid := wire.PID(transport)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client := wire.NewClient(transport, nil, nil)
	defer func() { _ = client.Close() }()
	frame, err := client.Call(ctx, wire.Command{wire.FType: wire.CmdGetState})
	if err != nil {
		t.Fatalf("get_state: %v (stderr: %s)", err, transport.StderrTail())
	}
	if frame == nil || !frame.Success {
		t.Fatalf("get_state 失败: %+v (stderr: %s)", frame, transport.StderrTail())
	}
	t.Logf("带 gate 的 pi 启动成功，get_state success=%v pid=%d", frame.Success, pid)

	// 核对 transport 记录的真实启动 argv：必须出现 -e 与门禁扩展的绝对路径。
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("读取启动日志: %v", err)
	}
	spawnLine := ""
	for _, line := range strings.Split(string(logData), "\n") {
		if strings.HasPrefix(line, "[") && strings.Contains(line, " spawn ") {
			spawnLine = line
			break
		}
	}
	if !strings.Contains(spawnLine, "-e") || !strings.Contains(spawnLine, gate) {
		t.Fatalf("启动日志里没有 -e %s: %s", gate, spawnLine)
	}
	// transport 记录的就是交给 exec.Command 的原始 argv，等价于子进程命令行；
	// 不调用外部 ps，避免在受限环境里因为 fork 权限让冒烟测试挂住。
	t.Logf("子进程启动 argv 确认: %s", strings.SplitN(spawnLine, " PATH=", 2)[0])
}

// containsArg 判断参数序列里是否出现一对 "-e" 与 path。
func containsArg(args []string, flag, path string) bool {
	for i, arg := range args {
		if arg == flag && i+1 < len(args) && args[i+1] == path {
			return true
		}
	}
	return false
}

func containsEnv(env []string, key, value string) bool {
	for _, kv := range env {
		if kv == key+"="+value {
			return true
		}
	}
	return false
}

func envContains(env []string, key, substr string) bool {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) && strings.Contains(kv, substr) {
			return true
		}
	}
	return false
}
