package piagent

// 本文件负责随包分发 pi 的两个 TypeScript 扩展：门禁（mcode-gate.ts）与 MCP 桥（mcp_bridge.ts）。
// 源码在编译期由 go:embed 嵌进二进制，启动 pi 前写到临时目录，再以绝对路径通过 -e 传给它；
// 这样打包后不依赖开发机上的任何路径，也不依赖 internal/providers/pi 的目录布局。

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"pigo/internal/harness"
)

//go:embed assets/mcode-gate.ts
var gateExtensionSource string

//go:embed assets/mcp_bridge.ts
var mcpBridgeSource string

// 扩展读取的环境变量。宿主设置页统一生成 PIGO_ 前缀，内嵌的扩展按 MCODE_ 前缀
// 读取，因此两边都写（见 withEnvAliases）。
const (
	gateEnvVar        = "PIGO_PI_GATE"
	mcpServersEnv     = "PIGO_MCP_SERVERS"
	visionModelEnv    = "PIGO_PI_VISION_MODEL"
	gateAliasEnvVar   = "MCODE_PI_GATE"
	mcpAliasEnvVar    = "MCODE_MCP_SERVERS"
	visionAliasEnvVar = "MCODE_PI_VISION_MODEL"
)

// envAliases 是宿主前缀到扩展前缀的映射。
var envAliases = map[string]string{
	gateEnvVar:     gateAliasEnvVar,
	mcpServersEnv:  mcpAliasEnvVar,
	visionModelEnv: visionAliasEnvVar,
}

// withEnvAliases 在每个 PIGO_ 项后面紧跟一条同值的 MCODE_ 项。
// 两条同时存在，旧扩展（读 MCODE_）与新宿主（写 PIGO_）都能拿到配置。
func withEnvAliases(env []string) []string {
	out := make([]string, 0, len(env)*2)
	for _, kv := range env {
		out = append(out, kv)
		for from, to := range envAliases {
			if strings.HasPrefix(kv, from+"=") {
				out = append(out, to+"="+strings.TrimPrefix(kv, from+"="))
			}
		}
	}
	return out
}

// installedExtensions 是进程内共享的扩展安装结果：一个临时目录，两个 .ts 文件。
// 用 sync.Once 保证并发启动多个 harness 时只写一次。
var installedExtensions struct {
	once   sync.Once
	dir    string
	gate   string
	bridge string
	err    error
}

// extensionPaths 返回门禁与 MCP 桥扩展的绝对路径。路径取自系统临时目录并做
// filepath.Abs，保证子进程无论以哪个工作目录启动都能通过 -e 找到文件。
func extensionPaths() (gate, bridge string, err error) {
	installedExtensions.once.Do(func() {
		dir, e := os.MkdirTemp("", "pigo-pi-extensions-")
		if e != nil {
			installedExtensions.err = e
			return
		}
		if abs, e := filepath.Abs(dir); e == nil {
			dir = abs
		}
		installedExtensions.dir = dir
		installedExtensions.gate = filepath.Join(dir, "mcode-gate.ts")
		if e := os.WriteFile(installedExtensions.gate, []byte(gateExtensionSource), 0o644); e != nil {
			installedExtensions.err = e
			return
		}
		installedExtensions.bridge = filepath.Join(dir, "mcode-mcp-bridge.ts")
		if e := os.WriteFile(installedExtensions.bridge, []byte(mcpBridgeSource), 0o644); e != nil {
			installedExtensions.err = e
			return
		}
	})
	return installedExtensions.gate, installedExtensions.bridge, installedExtensions.err
}

// gateState 是门禁扩展每轮读取的运行模式注入内容。
type gateState struct {
	RuntimeMode     string `json:"runtimeMode"`
	InteractionMode string `json:"interactionMode"`
	FinalReport     bool   `json:"finalReport"`
}

// runtimeModeName 把 harness 权限模式映射为门禁扩展认识的取值
// （readonly / supervised / auto / fullAccess）。
func runtimeModeName(mode harness.PermissionMode) string {
	switch mode {
	case harness.ModeReadOnly:
		return "readonly"
	case harness.ModeAutoAcceptEdits, harness.ModeAuto:
		return "auto"
	case harness.ModeFullAccess:
		return "fullAccess"
	default:
		return "supervised"
	}
}

// gateContent 生成本轮的门禁文件内容：交互模式为空时按 build 处理。
func gateContent(turn harness.Turn) ([]byte, error) {
	interaction := turn.InteractionMode
	if interaction == "" {
		interaction = "build"
	}
	data, err := json.Marshal(gateState{
		RuntimeMode:     runtimeModeName(turn.Mode),
		InteractionMode: interaction,
		FinalReport:     false,
	})
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// newGateFile 为 harness 准备一份固定的门禁文件。驻留进程跨轮复用，扩展每次
// tool_call 都会重读这个文件，所以路径固定、内容按轮覆写。
func newGateFile() (string, error) {
	f, err := os.CreateTemp("", "pigo-pi-gate-*.json")
	if err != nil {
		return "", err
	}
	path := f.Name()
	_ = f.Close()
	return path, nil
}

// prepareGate 把本轮的运行模式写进门禁文件。
func (h *Harness) prepareGate(turn harness.Turn) error {
	if h.gatePath == "" {
		if h.gateErr != nil {
			return h.gateErr
		}
		return fmt.Errorf("piagent: 门禁文件未初始化")
	}
	content, err := gateContent(turn)
	if err != nil {
		return err
	}
	return os.WriteFile(h.gatePath, content, 0o600)
}

// mcpServerEntry 是桥读取的一条服务描述：{name, url, headers}。
type mcpServerEntry struct {
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

const (
	// 桥按服务名 "mcode" 把内置工具注册成 mcp__mcode__<tool>；门禁与只读判定也认这个
	// 前缀（internal/agent/gate、internal/mcp/readonly），所以这里必须用 "mcode"。
	builtinMCPServerName  = "mcode"
	approvalMCPServerName = "mcode_approval"
)

// mcpServerList 组装本轮注入的服务清单：内置 mcode 服务在前，外部端点在后。
func mcpServerList(turn harness.Turn, builtin harness.BuiltinMCP, external []harness.MCPEndpoint) []mcpServerEntry {
	var servers []mcpServerEntry
	if url, token, workdirHeader := builtin.Endpoint(turn); url != "" {
		headers := map[string]string{"Authorization": "Bearer " + token}
		if workdirHeader {
			headers["X-Mcode-Workdir"] = turn.WorkDir
		}
		servers = append(servers, mcpServerEntry{Name: builtinMCPServerName, URL: url, Headers: headers})
	}
	for _, ep := range external {
		if ep.Name == builtinMCPServerName || ep.Name == approvalMCPServerName {
			continue
		}
		headers := map[string]string{}
		if ep.Token != "" {
			headers["Authorization"] = "Bearer " + ep.Token
		}
		servers = append(servers, mcpServerEntry{Name: ep.Name, URL: ep.URL, Headers: headers})
	}
	return servers
}

// mcpServersEnvValue 返回 PIGO_MCP_SERVERS 的取值；没有任何服务时 ok 为 false。
func mcpServersEnvValue(turn harness.Turn, builtin harness.BuiltinMCP, external func(workDir, threadID string) []harness.MCPEndpoint) (string, bool) {
	var endpoints []harness.MCPEndpoint
	if external != nil {
		endpoints = external(turn.WorkDir, turn.ThreadID)
	}
	servers := mcpServerList(turn, builtin, endpoints)
	if len(servers) == 0 {
		return "", false
	}
	data, err := json.Marshal(servers)
	if err != nil {
		return "", false
	}
	return string(data), true
}
