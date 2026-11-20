package piagent

// 本文件是 Harness.Run 的实现：取用（或启动）`pi --mode rpc` 进程，先取状态拿到会话文件，
// 再写入 prompt，把 stdout 上的事件翻译成 harness 事件；轮后归还或回收进程。
// ctx 取消时先发 abort 请求；进程能回到空闲就留着，否则回收。

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

// abortGrace 是取消一轮时等 pi 回到空闲的时间，超时就放弃这个进程。
const abortGrace = 3 * time.Second

// errProcDead 表示进程已退出，等待中的请求不会再有应答。
var errProcDead = errors.New("piagent: 进程已退出")

// Run 执行一轮 Pi 交互。
func (h *Harness) Run(ctx context.Context, turn harness.Turn, emit func(harness.Event)) error {
	if turn.Prompt == "" && len(turn.Images) == 0 {
		return fmt.Errorf("piagent: prompt is required")
	}
	images, err := imagePayloads(turn.Images)
	if err != nil {
		_ = harness.Emit(emit, harness.Event{Type: harness.EventError, Err: err.Error()})
		return err
	}

	// 复用的驻留进程可能已经在空闲期间退出：丢掉它，换一个新进程重来一次。
	for attempt := 0; ; attempt++ {
		err := h.runOnce(ctx, turn, images, emit)
		if errors.Is(err, errProcDead) && attempt == 0 {
			continue
		}
		return err
	}
}

// runOnce 取用（或启动）一个会话并跑完一轮，轮后按结果归还或回收进程。
func (h *Harness) runOnce(ctx context.Context, turn harness.Turn, images []imagePayload, emit func(harness.Event)) error {
	// 内嵌扩展装不上就没有门禁，不能让工具调用绕过审批，直接报错。
	if h.extensionErr != nil {
		err := fmt.Errorf("piagent: 安装内嵌扩展失败: %w", h.extensionErr)
		_ = harness.Emit(emit, harness.Event{Type: harness.EventError, Err: err.Error()})
		return err
	}
	// 驻留进程跨轮复用，扩展每次 tool_call 重读门禁文件，这里按本轮模式覆写。
	if err := h.prepareGate(turn); err != nil {
		_ = harness.Emit(emit, harness.Event{Type: harness.EventError, Err: err.Error()})
		return err
	}

	s, reused, err := h.acquire(turn)
	if err != nil {
		_ = harness.Emit(emit, harness.Event{Type: harness.EventError, Err: err.Error()})
		return err
	}
	keep := false
	defer func() { h.release(s, keep) }()
	return h.runTurn(ctx, s, turn, images, emit, reused, &keep)
}

// runTurn 在会话上跑一轮。reused 表示进程是复用的，需要先对齐模型与思考档位。
func (h *Harness) runTurn(ctx context.Context, s *session, turn harness.Turn, images []imagePayload, emit func(harness.Event), reused bool, keep *bool) error {
	sink := s.attach()
	defer s.detach(sink)

	// 按会话记录 agent 进程 PID，供「终止运行中的命令」定位命令子进程树。
	h.roots.Set(turn.ThreadID, s.pid)
	defer h.roots.Clear(turn.ThreadID, s.pid)

	run := &activeRun{turnID: turn.ID, sessionID: turn.SessionID, client: s.client, threadID: turn.ThreadID}
	h.registerRun(run)
	defer h.unregisterRun(run)

	state := newStreamState()
	// 驻留的进程留给下一轮，必须等 pi 报告没有后续工作（agent_settled）才算结束。
	state.strictSettle = s.pooled

	if reused {
		if err := h.refresh(ctx, s, turn); err != nil {
			switch {
			case ctx.Err() != nil:
				*keep = h.cancelTurn(s)
				return ctx.Err()
			case errors.Is(err, wire.ErrDisconnected) || errors.Is(err, wire.ErrClientClosed):
				// 复用的进程在空闲期间退出了：不报错，交给 Run 换新进程重来。
				return errProcDead
			}
			_ = harness.Emit(emit, harness.Event{Type: harness.EventError, Err: err.Error()})
			return err
		}
	}

	// 先取状态：应答里的 sessionFile 是下一轮恢复会话用的 id，
	// model.contextWindow 是本轮实际使用模型的上下文窗口上限。
	resp, err := s.client.Call(ctx, wire.Command{wire.FType: wire.CmdGetState})
	switch {
	case err == nil && resp != nil && resp.Success:
		if sessionID := sessionIDFromState(resp.Data); sessionID != "" {
			s.setSessionID(sessionID)
			run.sessionID = sessionID
			_ = harness.Emit(emit, harness.Event{Type: harness.EventSession, SessionID: sessionID})
		}
		if window := contextWindowFromState(resp.Data); window > 0 {
			state.contextWindow = window
		}
	case err == nil:
		// get_state 被 pi 拒绝时不挡这一轮：拿不到会话 id 只影响下一轮的恢复。
	case ctx.Err() != nil:
		*keep = h.cancelTurn(s)
		return ctx.Err()
	case errors.Is(err, wire.ErrDisconnected) || errors.Is(err, wire.ErrClientClosed):
		if reused {
			// 复用的进程在空闲期间退出了：丢掉它，让调用方重来一次。
			return errProcDead
		}
		return h.exitedError(s, state, emit)
	}

	if err := s.client.Send(promptCommand(turn.Prompt, images)); err != nil {
		if reused {
			return errProcDead
		}
		return fmt.Errorf("piagent: write prompt: %w", err)
	}
	// prompt 帧已经写进进程管道，先上报送达信号：pi 的 RPC 写入成功只说明帧进了管道，
	// 不代表 pi 已经处理（弱保证）。写成功后本轮不会再重试，所以每轮只报这一次。
	_ = harness.Emit(emit, harness.Event{Type: harness.EventTurnAccepted})

	for {
		select {
		case f, open := <-sink:
			if !open {
				return h.exitedError(s, state, emit)
			}
			ev, ok := decodeEvent(f)
			if !ok {
				continue
			}
			if f.Type == wire.EvExtensionUIRequest {
				// 门禁应答可能阻塞在用户审批上，这里同步等待，与 codex 的审批管道一致。
				h.handleExtensionUI(ctx, turn, s.client, ev)
				continue
			}
			if state.translate(ev, emit) {
				*keep = true
				return nil
			}
		case <-s.dead:
			return h.exitedError(s, state, emit)
		case <-ctx.Done():
			*keep = h.cancelTurn(s)
			return ctx.Err()
		}
	}
}

// promptCommand 构造 prompt 请求。message 以 / 开头时在前面补一个空格，
// 避免被 pi RPC 当作扩展命令、技能或模板执行。
func promptCommand(message string, images []imagePayload) wire.Command {
	if strings.HasPrefix(message, "/") {
		message = " " + message
	}
	cmd := wire.Command{wire.FType: wire.CmdPrompt, wire.FMessage: message}
	if len(images) > 0 {
		cmd[wire.FImages] = images
	}
	return cmd
}

// refresh 让复用的进程跟上这一轮：按需切换模型与思考档位，不重启进程。
func (h *Harness) refresh(ctx context.Context, s *session, turn harness.Turn) error {
	_, curModel, curEffort := s.sessionState()

	modelChanged := modelClass(turn.Model) == "qualified" && turn.Model != curModel
	if modelChanged {
		provider, modelID, _ := splitModelRef(turn.Model)
		if _, err := h.callOK(ctx, s, wire.Command{
			wire.FType:     wire.CmdSetModel,
			wire.FProvider: provider,
			wire.FModelId:  modelID,
		}); err != nil {
			return err
		}
		s.setModelEffort(turn.Model, turn.Effort)
	}
	// 换模型之后 pi 可能把思考档位钳到新模型支持的范围，所以换了模型就重新设一次。
	if turn.Effort != "" && (modelChanged || turn.Effort != curEffort) {
		if _, err := h.callOK(ctx, s, wire.Command{
			wire.FType:  wire.CmdSetThinkingLevel,
			wire.FLevel: turn.Effort,
		}); err != nil {
			return err
		}
		s.setModelEffort(turn.Model, turn.Effort)
	}
	return nil
}

// callOK 发一条带 id 的请求并检查 success；failure 应答转成带 error 文本的错误。
func (h *Harness) callOK(ctx context.Context, s *session, cmd wire.Command) (*wire.Frame, error) {
	f, err := s.client.Call(ctx, cmd)
	if err != nil {
		return nil, err
	}
	if f != nil && !f.Success {
		return f, fmt.Errorf("piagent: %s: %s", cmd[wire.FType], firstNonEmpty(f.Error, "request failed"))
	}
	return f, nil
}

// cancelTurn 在 ctx 取消后让 pi 收尾，返回进程之后还能不能留着。
// 驻留进程发带 id 的 abort 并等 pi 回到空闲；一次性进程只发 abort，随后由 release 回收。
func (h *Harness) cancelTurn(s *session) (keep bool) {
	if !s.pooled {
		_ = s.client.Send(wire.Command{wire.FType: wire.CmdAbort})
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), abortGrace)
	defer cancel()
	_, err := h.callOK(ctx, s, wire.Command{wire.FType: wire.CmdAbort})
	return err == nil
}

// exitedError 处理进程在当轮 settle 之前就退出：报告错误并回收。
func (h *Harness) exitedError(s *session, state *streamState, emit func(harness.Event)) error {
	if state.sawDone {
		return nil
	}
	errMessage := firstNonEmpty(state.turnErr, strings.TrimSpace(s.transport.StderrTail()))
	if errMessage == "" && s.transport.Err() != nil {
		errMessage = s.transport.Err().Error()
	}
	if errMessage == "" {
		errMessage = "pi exited before the turn settled"
	}
	_ = harness.Emit(emit, harness.Event{Type: harness.EventError, Err: errMessage})
	return fmt.Errorf("piagent: 进程在当轮结束前退出: %s", errMessage)
}
