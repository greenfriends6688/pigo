package pigoui

import (
	"context"
	"strings"
	"sync"
	"time"
)

// 模型测试：用最小输入验证某个固定模型能否真正应答。
// 仓库里没有「用指定模型发一次测试」的专用 API，这里复用现有 Client 能力：
// 建一个临时会话并指定被测的 provider/model，发一条极短 prompt，等第一条助手消息，
// 最后删掉测试会话。整套流程在后台 goroutine 完成，UI 只读结果快照。

// modelProbePrompt 是测试用的极短 prompt：不发送任何真实业务消息。
const modelProbePrompt = "hi"

// modelProbeTimeout 是单次模型测试的等待上限；超时按失败处理并清理测试会话。
const modelProbeTimeout = 60 * time.Second

// modelsProbeResult 是一次测试对外展示的结果。
type modelsProbeResult struct {
	OK      bool
	Latency time.Duration // 由发起方统计的完整耗时
	Message string        // 中文成功/失败原因，失败时尽量带具体原因
}

// modelsProbeState 保存各模型的测试状态。
// 后台 goroutine 只通过锁写这里，渲染路径通过 snapshot 只读，绝不反过来操作 UI 控件。
type modelsProbeState struct {
	mu      sync.Mutex
	running map[string]bool
	results map[string]modelsProbeResult
	seq     map[string]uint64 // 防止上一次测试的迟到结果覆盖新一次
}

func newModelsProbeState() *modelsProbeState {
	return &modelsProbeState{
		running: make(map[string]bool),
		results: make(map[string]modelsProbeResult),
		seq:     make(map[string]uint64),
	}
}

// snapshot 返回指定模型是否正在测试、最近一次结果与是否有结果。
func (p *modelsProbeState) snapshot(key string) (bool, modelsProbeResult, bool) {
	if p == nil {
		return false, modelsProbeResult{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	res, ok := p.results[key]
	return p.running[key], res, ok
}

// begin 标记一次测试开始，返回本次序号；已有测试在跑时返回 false。
func (p *modelsProbeState) begin(key string) (uint64, bool) {
	if p == nil {
		return 0, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running[key] {
		return 0, false
	}
	p.running[key] = true
	p.seq[key]++
	delete(p.results, key)
	return p.seq[key], true
}

// finish 提交一次测试结果；只有序号仍匹配（没有被新测试取代）时才写入。
func (p *modelsProbeState) finish(key string, seq uint64, res modelsProbeResult) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.seq[key] != seq {
		return
	}
	p.running[key] = false
	p.results[key] = res
}

// startModelProbe 在后台测试指定模型。测试会话、发送、等待与清理都在 goroutine 里，
// 这里只改内存状态并请求重绘，不阻塞 UI 线程。
func startModelProbe(st *SettingsState, pin ModelPin, client Client) {
	if st == nil || client == nil {
		return
	}
	ps := modelsPageStateOf(st)
	if ps.probe == nil {
		ps.probe = newModelsProbeState()
	}
	key := pin.Key()
	seq, ok := ps.probe.begin(key)
	if !ok {
		return
	}
	st.invalidate()

	st.mu.Lock()
	chat := st.chat
	st.mu.Unlock()

	go func() {
		start := time.Now()
		res := runModelProbe(context.Background(), client, chat, pin)
		res.Latency = time.Since(start)
		ps.probe.finish(key, seq, res)
		st.invalidate()
	}()
}

// runModelProbe 真正执行测试：返回带耗时的结果。context 由调用方控制超时。
func runModelProbe(parent context.Context, client Client, chat *chatState, pin ModelPin) modelsProbeResult {
	ctx, cancel := context.WithTimeout(parent, modelProbeTimeout)
	defer cancel()

	if chat == nil {
		return modelsProbeResult{Message: "无法测试：设置页未连接会话服务"}
	}
	projectID := modelProbeProjectID(chat)
	if projectID == "" {
		return modelsProbeResult{Message: "无法测试：没有可用于临时会话的项目"}
	}

	// 指定被测模型建临时会话：不碰用户当前会话，也不改任何默认模型配置。
	threadID, err := client.CreateThreadWithOptions(ctx, projectID, NewThreadOptions{
		Provider:    pin.Provider,
		Model:       pin.ModelID,
		Provisional: true,
	})
	if err != nil {
		return modelsProbeResult{Message: "创建测试会话失败：" + err.Error()}
	}
	// 无论成功失败都清理；超时或取消时先中断回合，再删除测试会话。
	// 清理用独立 context，避免被测试超时连累。
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if ctx.Err() != nil {
			_, _ = client.Interrupt(cleanupCtx, threadID)
		}
		_ = client.DeleteThread(threadID)
	}()

	// 只读模式兜底：测试消息不应触发任何文件写入。个别 provider 不支持时忽略。
	_ = client.SetThreadRuntimeMode(threadID, "readonly")

	if _, err := client.Send(ctx, threadID, modelProbePrompt); err != nil {
		return modelsProbeResult{Message: "发送测试消息失败：" + err.Error()}
	}

	type probeOutcome struct {
		ok     bool
		reason string
	}
	outcome := make(chan probeOutcome, 1)
	var once sync.Once
	finish := func(o probeOutcome) {
		once.Do(func() { outcome <- o })
	}
	stop := client.Watch(threadID, func(u ThreadUpdate) {
		if strings.EqualFold(strings.TrimSpace(u.Thread.LastStatus), "failed") {
			finish(probeOutcome{reason: "模型返回失败状态"})
			return
		}
		for _, m := range u.Messages {
			if m.ErrKind != "" {
				finish(probeOutcome{reason: "模型返回错误：" + m.ErrKind})
				return
			}
			// 推理过程不算应答，必须拿到真正的助手正文才算模型可用。
			if m.Role == "assistant" && !isReasoningMessage(m) && strings.TrimSpace(m.Text) != "" {
				finish(probeOutcome{ok: true})
				return
			}
		}
	}, func([]Approval) {})
	if stop != nil {
		defer stop()
	}

	select {
	case o := <-outcome:
		if o.ok {
			return modelsProbeResult{OK: true, Message: "测试成功"}
		}
		return modelsProbeResult{Message: o.reason}
	case <-ctx.Done():
		return modelsProbeResult{Message: "测试超时（60 秒），模型未在限定时间内应答"}
	}
}

// modelProbeProjectID 选一个用于创建测试会话的项目：优先内置「对话」项目，
// 没有时退回第一个有路径的项目。仅供测试使用，不写回任何配置。
func modelProbeProjectID(chat *chatState) string {
	if chat == nil {
		return ""
	}
	if id := chat.chatsProjectID(); id != "" {
		return id
	}
	chat.mu.Lock()
	defer chat.mu.Unlock()
	for _, p := range chat.projects {
		if strings.TrimSpace(p.Path) != "" {
			return p.ID
		}
	}
	return ""
}
