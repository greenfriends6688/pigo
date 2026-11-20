package piagent

// 本文件管理按线程驻留的 pi 进程：取用（复用或新起）、轮内事件投递、轮后归还。
// 驻留由 wire.Pool 负责（空闲超时与 LRU 上限），这里只维护「当前这一轮把事件收到哪里」
// 以及进程当前生效的模型/思考档位。

import (
	"fmt"
	"sync"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

// sinkBuffer 是当轮事件通道的缓冲：Run 阻塞在审批上时，读取协程还能再收这么多行。
const sinkBuffer = 256

// session 是一个按线程驻留的 pi 子进程。
type session struct {
	threadID string
	spec     launchSpec
	pooled   bool

	handle    *wire.SessionHandle
	client    *wire.Client
	transport wire.Transport
	pid       int

	// dead 在进程断开后关闭；轮次循环据此立刻结束。
	dead     chan struct{}
	deadOnce sync.Once

	// mu 保护以下字段。
	mu        sync.Mutex
	busy      bool
	sink      chan wire.Frame
	quit      chan struct{}
	sessionID string
	model     string
	effort    string
}

// newSession 创建一个尚未绑定进程的会话。
func newSession(threadID string, spec launchSpec, pooled bool) *session {
	return &session{
		threadID: threadID,
		spec:     spec,
		pooled:   pooled,
		model:    spec.model,
		dead:     make(chan struct{}),
	}
}

// bind 记录 pooled 取用到的进程句柄。
func (s *session) bind(handle *wire.SessionHandle) {
	s.handle = handle
	s.client = handle.Client
	s.transport = handle.Transport
	s.pid = wire.PID(handle.Transport)
}

// bindEphemeral 记录一个用完即关的进程。
func (s *session) bindEphemeral(t wire.Transport) {
	s.transport = t
	s.pid = wire.PID(t)
}

// deliver 把一条协议帧交给当轮；没有轮次挂接时丢弃（空闲进程的自发输出这一版不接）。
func (s *session) deliver(f wire.Frame) {
	s.mu.Lock()
	ch, quit := s.sink, s.quit
	s.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- f:
	case <-quit:
	}
}

// attach 把当轮登记为事件接收方；调用方用 detach 注销。
func (s *session) attach() chan wire.Frame {
	ch := make(chan wire.Frame, sinkBuffer)
	quit := make(chan struct{})
	s.mu.Lock()
	s.sink, s.quit = ch, quit
	s.mu.Unlock()
	return ch
}

// detach 注销当轮的事件接收方，之后到达的事件被丢弃。
func (s *session) detach(ch chan wire.Frame) {
	s.mu.Lock()
	if s.sink == ch {
		s.sink = nil
		close(s.quit)
		s.quit = nil
	}
	s.mu.Unlock()
}

// markDead 在进程断开后调用，只生效一次。
func (s *session) markDead() {
	s.deadOnce.Do(func() { close(s.dead) })
}

// isDead 报告进程是否已经断开。
func (s *session) isDead() bool {
	select {
	case <-s.dead:
		return true
	default:
		return false
	}
}

// isBusy 报告该会话是否正被某一轮占用。
func (s *session) isBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy
}

// markBusy 标记会话已被本轮占用。
func (s *session) markBusy() {
	s.mu.Lock()
	s.busy = true
	s.mu.Unlock()
}

// markIdle 标记会话空闲，等待下一次复用或空闲回收。
func (s *session) markIdle() {
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
}

// setSessionID 记录 pi 最近一次回报的会话文件，复用判断以它为准。
func (s *session) setSessionID(id string) {
	s.mu.Lock()
	s.sessionID = id
	s.mu.Unlock()
}

// sessionState 返回当前会话文件与生效中的模型/档位。
func (s *session) sessionState() (sessionID, model, effort string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID, s.model, s.effort
}

// setModelEffort 记录 set_model / set_thinking_level 之后生效的值。
func (s *session) setModelEffort(model, effort string) {
	s.mu.Lock()
	if model != "" {
		s.model = model
	}
	s.effort = effort
	s.mu.Unlock()
}

// acquire 取出本轮使用的会话：线程上有空闲且启动参数、会话文件都对得上的驻留进程就复用，
// 否则新起一个。同一线程上一轮还没收尾时，本轮用独立的临时进程，不动驻留的那个。
func (h *Harness) acquire(turn harness.Turn) (*session, bool, error) {
	spec := h.planLaunch(turn)
	pooled := h.opts.IdleTTL > 0 && turn.ThreadID != "" && !turn.Transient
	if !pooled {
		s, err := h.startEphemeral(turn, spec)
		return s, false, err
	}

	h.mu.Lock()
	cur := h.sessions[turn.ThreadID]
	if cur != nil {
		sessionID, _, _ := cur.sessionState()
		switch {
		case cur.isBusy():
			// 同一线程上一轮还没收尾：这一轮用独立进程，不动池里的那个。
			h.mu.Unlock()
			s, err := h.startEphemeral(turn, spec)
			return s, false, err
		case !cur.isDead() && cur.spec.key == spec.key && sessionID == turn.SessionID:
			cur.markBusy()
			h.mu.Unlock()
			return cur, true, nil
		default:
			delete(h.sessions, turn.ThreadID)
		}
	}
	h.mu.Unlock()

	if cur != nil {
		h.pool.Drop(turn.ThreadID)
	}

	s := newSession(turn.ThreadID, spec, true)
	handle, err := h.pool.Acquire(
		turn.ThreadID,
		h.wireOptions(turn, spec),
		s.deliver,
		func(error) { s.markDead(); h.forget(s) },
	)
	if err != nil {
		return nil, false, err
	}
	s.bind(handle)
	s.markBusy()

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		h.pool.Drop(turn.ThreadID)
		return nil, false, fmt.Errorf("piagent: harness 已关闭")
	}
	h.sessions[turn.ThreadID] = s
	h.mu.Unlock()
	return s, false, nil
}

// startEphemeral 起一个不驻留、当轮结束即回收的进程。
func (h *Harness) startEphemeral(turn harness.Turn, spec launchSpec) (*session, error) {
	s := newSession(turn.ThreadID, spec, false)
	t, err := wire.NewStdioTransport(h.wireOptions(turn, spec))
	if err != nil {
		return nil, err
	}
	s.bindEphemeral(t)
	s.client = wire.NewClient(t, s.deliver, func(error) { s.markDead(); h.forget(s) })
	s.markBusy()
	return s, nil
}

// release 在一轮结束后处理会话：keep 为真且归池管理就留下并开始空闲计时，否则回收。
func (h *Harness) release(s *session, keep bool) {
	if keep {
		h.mu.Lock()
		closed := h.closed
		h.mu.Unlock()
		if !closed && s.pooled {
			s.markIdle()
			h.pool.Release(s.threadID)
			return
		}
	}
	h.drop(s)
}

// drop 关闭会话并把它从驻留表里摘掉。
func (h *Harness) drop(s *session) {
	h.forget(s)
	if s.pooled {
		h.pool.Drop(s.threadID)
		return
	}
	if s.client != nil {
		_ = s.client.Close()
	}
}

// forget 在会话断开或回收后把它从驻留表里摘掉。
func (h *Harness) forget(s *session) {
	h.mu.Lock()
	if h.sessions[s.threadID] == s {
		delete(h.sessions, s.threadID)
	}
	h.mu.Unlock()
}
