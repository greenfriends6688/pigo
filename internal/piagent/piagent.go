// Package piagent 是 pi `--mode rpc` 的纯 Go 引擎适配器：直接说 pi 的 JSONL RPC
// 协议，把协议事件翻译成 harness 的 turn 事件；门禁与 MCP 扩展随包内嵌，启动时
// 以绝对路径经 -e 交给 pi，审批由本包直接应答。
//
// 与 internal/providers/pi（TS 引擎）并列存在，由 config.Providers.Pi.Engine 切换：
// 默认走本包，显式配成 "ts" 才走老实现。两者实现同一组 harness 接口。
package piagent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

var (
	_ harness.Harness            = (*Harness)(nil)
	_ harness.Steerer            = (*Harness)(nil)
	_ harness.TurnStopper        = (*Harness)(nil)
	_ harness.DeliveryConfirmer  = (*Harness)(nil)
	_ harness.ProcessRooter      = (*Harness)(nil)
	_ interface{ CloseIdle() }   = (*Harness)(nil)
	_ interface{ Close() error } = (*Harness)(nil)
	_ harness.HostToolsReporter  = (*Harness)(nil)
)

// DefaultBinary 是 Pi CLI 的默认可执行文件名。
const DefaultBinary = "pi"

// defaultMaxResident 是 Options.MaxResident 的默认值：一个 pi 进程是一个 Node 运行时，
// 常驻内存可观，不能让每个线程都留一个。
const defaultMaxResident = 4

// Options 包含纯 Go 引擎的配置项。
type Options struct {
	Binary    string
	ExtraArgs []string
	// Env 追加到子进程环境，排在 turn.Env 之前（后者同名变量优先）。
	Env []string
	// EnvFunc 在每次启动 pi 进程时重算动态追加的环境变量（如自定义 provider 的
	// API Key），排在 Env 之后、turn.Env 之前。结果进复用键：值变化后下一轮换新进程。
	EnvFunc func() []string
	// BuiltinMCP 是 mcode 自己的 MCP 服务，ExternalMCP 按工作目录返回用户外部接入的服务。
	// 有服务时额外加载内嵌的 MCP 桥扩展，内置工具直接注册，外部工具走两级网关按需暴露。
	BuiltinMCP  harness.BuiltinMCP
	ExternalMCP func(workDir, threadID string) []harness.MCPEndpoint
	// Skills 返回该工作目录下需要显式加载的技能路径，以及是否走「完整清单」模式
	// （true 时先加 --no-skills 关掉 pi 自己的发现，再由 --skill 逐条加载）。
	Skills func(workDir string) ([]string, bool)
	// IdleTTL 大于 0 时，带 ThreadID 的轮次结束后 pi 进程按线程驻留这么久，下一轮复用；
	// 为 0 时每轮一个进程，当轮结束即退出。
	IdleTTL time.Duration
	// MaxResident 是同时驻留（空闲）的进程数上限；0 取 defaultMaxResident。
	MaxResident int
	// LogPath 非空时把子进程 stderr 另存一份到该文件，便于排查启动失败。
	LogPath string
}

// Harness 实现了基于 pi RPC 模式的 harness.Harness 接口。
type Harness struct {
	opts Options
	pool *wire.Pool

	// mu 保护 sessions、runs 与 closed。
	mu       sync.Mutex
	sessions map[string]*session
	runs     map[*activeRun]struct{}
	closed   bool

	// roots 按会话记录正在运行的 agent 进程 PID，供 ProcessRootPIDs 使用。
	roots harness.ProcessRoots

	// gatePath 是本 harness 固定的门禁运行模式文件，扩展每次 tool_call 重读；
	// gateErr 记录创建失败的原因，Close 时删除文件。
	gatePath string
	gateErr  error

	// 门禁与 MCP 桥扩展的绝对路径，随包内嵌、启动时写到临时目录。
	gateExt, bridgeExt string
	extensionErr       error
}

// activeRun 是一轮正在执行的 pi 进程，供 Steer 与 ForceStopTurn 定位。
type activeRun struct {
	turnID    string
	sessionID string
	client    *wire.Client
	threadID  string
}

// New 创建一个新的纯 Go pi 引擎实例。
func New(opts Options) *Harness {
	maxResident := opts.MaxResident
	if maxResident <= 0 {
		maxResident = defaultMaxResident
	}
	gatePath, gateErr := newGateFile()
	gateExt, bridgeExt, extensionErr := extensionPaths()
	return &Harness{
		opts:         opts,
		pool:         wire.NewPool(maxResident, opts.IdleTTL),
		sessions:     make(map[string]*session),
		runs:         make(map[*activeRun]struct{}),
		gatePath:     gatePath,
		gateErr:      gateErr,
		gateExt:      gateExt,
		bridgeExt:    bridgeExt,
		extensionErr: extensionErr,
	}
}

// Kind 返回后端的种类标识；与 TS 引擎保持一致，上层按 "pi" 路由会话与目录。
func (h *Harness) Kind() harness.Kind { return harness.Kind("pi") }

// ConfirmsApprovalDelivery 返回 true：每次审批应答写回 pi stdin 之后都会调用
// DeliveryAcker.AckDelivery。
func (h *Harness) ConfirmsApprovalDelivery() bool { return true }

// HostToolsAvailable 返回 true：纯 Go 引擎已随包加载 mcode 的 MCP 桥接扩展，
// 上层可以追问 automation_report_result 等回执工具，与 TS 引擎保持一致。
func (h *Harness) HostToolsAvailable() bool { return true }

// ProcessRootPIDs 返回指定会话当前运行的 agent 进程 PID，未在运行时返回 nil。
func (h *Harness) ProcessRootPIDs(threadID string) []int { return h.roots.PIDs(threadID) }

// Close 终止所有驻留的 pi 进程并等它们退出，可重复调用。
func (h *Harness) Close() error {
	h.mu.Lock()
	h.closed = true
	h.sessions = make(map[string]*session)
	h.mu.Unlock()
	err := h.pool.Close()
	if h.gatePath != "" {
		_ = os.Remove(h.gatePath)
	}
	return err
}

// CloseIdle 只释放空闲驻留的 pi 进程，正在执行的轮次不受影响。
// 供「替换 harness」这类场景使用（显式关闭仍走 Close）。
func (h *Harness) CloseIdle() {
	h.mu.Lock()
	h.closed = true
	idle := make([]string, 0, len(h.sessions))
	for threadID, s := range h.sessions {
		if s.isBusy() {
			continue
		}
		idle = append(idle, threadID)
		delete(h.sessions, threadID)
	}
	h.mu.Unlock()
	for _, threadID := range idle {
		h.pool.Drop(threadID)
	}
}

// Steer 向指定会话正在执行的轮次注入指引：以 steer 请求写入其 stdin。
// 找不到对应会话的活动进程时返回 harness.ErrNotRunning。
func (h *Harness) Steer(ctx context.Context, sessionID string, text string) error {
	if sessionID == "" {
		return harness.ErrNotRunning
	}
	run := h.findRun(func(r *activeRun) bool { return r.sessionID == sessionID })
	if run == nil {
		return harness.ErrNotRunning
	}
	if err := run.client.Send(wire.Command{
		wire.FType:    wire.CmdSteer,
		wire.FMessage: steerMessage(text),
	}); err != nil {
		return fmt.Errorf("piagent: steer: %w", err)
	}
	return nil
}

// ForceStopTurn 强停指定轮次的 pi 进程，不影响同一 Harness 的其他会话。
func (h *Harness) ForceStopTurn(turnID string) {
	run := h.findRun(func(r *activeRun) bool { return r.turnID == turnID })
	if run == nil {
		return
	}
	_ = run.client.Close()
}

// registerRun 记录当轮的活动进程。
func (h *Harness) registerRun(run *activeRun) {
	h.mu.Lock()
	h.runs[run] = struct{}{}
	h.mu.Unlock()
}

// unregisterRun 移除当轮的活动进程。
func (h *Harness) unregisterRun(run *activeRun) {
	h.mu.Lock()
	delete(h.runs, run)
	h.mu.Unlock()
}

// findRun 返回第一个匹配的活动进程。
func (h *Harness) findRun(match func(*activeRun) bool) *activeRun {
	h.mu.Lock()
	defer h.mu.Unlock()
	for run := range h.runs {
		if match(run) {
			return run
		}
	}
	return nil
}

// steerMessage 在消息以 / 开头时补一个前导空格，避免被 pi 当成扩展命令、技能或模板执行。
func steerMessage(message string) string {
	if strings.HasPrefix(message, "/") {
		return " " + message
	}
	return message
}
