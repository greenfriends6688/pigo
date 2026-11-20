// 本文件包含 MemoryBackend 的 pi 会话级命令：手动压缩上下文、按消息/条目分叉、克隆会话、
// 分支树导航与「回到最新」。这些命令只在 provider 的 harness 实现了 internal/harness 里
// 对应可选接口时可用（pi RPC 后端），未实现时返回明确的中文错误。
package remote

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"pigo/internal/harness"
	"pigo/internal/remote/wire"
	"pigo/internal/store"
)

// compactTurnTimeout 是手动压缩的等待上限：压缩是一次完整的大模型调用，长会话可能超过一分钟。
const compactTurnTimeout = 10 * time.Minute

// commandTurnTimeout 是分叉/克隆/分支树等轻量 RPC 命令的等待上限。
const commandTurnTimeout = 60 * time.Second

// forkMessagesTimeout 是 get_fork_messages（用户消息定位）的等待上限。
const forkMessagesTimeout = 30 * time.Second

var (
	// ErrThreadBusy 复用 ErrSplitRunning 的语义：有轮次在跑时不允许压缩/分叉。
	// 这里单列一个错误，让 UI 文案能区分「分割」与「压缩」。
	ErrCommandRunning = errors.New("这一轮还在进行，等它结束再操作")
	errNoSession      = errors.New("会话还没有内容，不需要此操作")
)

// sessionCommandForThread 为指定线程构造 harness.SessionCommand 并返回其 harness。
// 线程不存在、轮次在跑或会话还没有内容时报错；调用方决定把错误包装成什么文案。
func (b *MemoryBackend) sessionCommandForThread(threadID string) (harness.SessionCommand, harness.Harness, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	td, ok := b.threads[threadID]
	if !ok {
		return harness.SessionCommand{}, nil, store.ErrNotFound
	}
	if td.runTurnID != "" {
		return harness.SessionCommand{}, nil, ErrCommandRunning
	}
	h := b.threadHarnessLocked(td.summary.Provider)
	if h == nil {
		return harness.SessionCommand{}, nil, errors.New("provider 未就绪")
	}
	workDir := td.workDir
	if workDir == "" {
		workDir = b.projectWorkDirLocked(td)
	}
	return harness.SessionCommand{
		ThreadID:  threadID,
		SessionID: td.sessionID,
		WorkDir:   workDir,
	}, h, nil
}

// =====================================================================
// 手动压缩
// =====================================================================

// CompactThread 手动压缩指定会话的上下文：pi 后端走 RPC `compact` 命令，原生引擎
// （实现不了压缩命令的）返回明确错误，不会把字面文本发给模型。压缩在后台执行，
// 完成后时间线追加一条「已压缩上下文」边界消息；失败时以系统提示条目上报。
func (b *MemoryBackend) CompactThread(ctx context.Context, threadID, customInstructions string) error {
	cmd, h, err := b.sessionCommandForThread(threadID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.ErrNotFound
		}
		return err
	}
	if _, ok := h.(harness.ContextCompactor); !ok {
		return errors.New("当前引擎不支持手动压缩")
	}
	if cmd.SessionID == "" {
		return errNoSession
	}

	b.mu.Lock()
	td, ok := b.threads[threadID]
	if !ok || td.runTurnID != "" {
		b.mu.Unlock()
		if !ok {
			return store.ErrNotFound
		}
		return ErrCommandRunning
	}
	// 压缩期间线程显示「运行中」，避免同时投递新消息打断压缩（pi 会拒绝压缩期间的 prompt）。
	td.summary.IsRunning = true
	td.summary.LastActivityText = optionalString("正在压缩上下文…")
	b.mu.Unlock()
	b.hub.Publish(threadID, nil, nil, b.currentSummary(threadID))

	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		// 以后端根 ctx 为父：CompactThread 立即返回，调用方 ctx 会随之取消，不能作父；
		// 后端关闭时压缩随 b.ctx 收敛。
		parent := context.Background()
		if b.ctx != nil {
			parent = b.ctx
		}
		runCtx, cancel := context.WithTimeout(parent, compactTurnTimeout)
		defer cancel()

		compactor := h.(harness.ContextCompactor)
		result, err := compactor.Compact(runCtx, harness.SessionCommand{
			ThreadID:           cmd.ThreadID,
			SessionID:          cmd.SessionID,
			WorkDir:            cmd.WorkDir,
			CustomInstructions: customInstructions,
		})

		b.mu.Lock()
		if cur, ok := b.threads[threadID]; ok {
			cur.summary.IsRunning = false
			cur.summary.LastActivityText = nil
			cur.summary.UpdatedAt = b.nowLocked().Format(time.RFC3339Nano)
			if cur.runTurnID == "" {
				cur.setIdleLocked()
			}
		}
		b.mu.Unlock()

		if err != nil {
			if runCtx.Err() == nil {
				_ = b.AppendNotice(threadID, "压缩失败："+err.Error())
			}
		} else {
			// 压缩是独立边界：沿用轮内压缩同一套「已压缩上下文」边界消息与渲染。
			_ = b.appendSystemMessage(threadID, contextCompactedKind,
				contextCompactedText(result.TokensBefore, result.EstimatedTokensAfter))
		}
		b.hub.Publish(threadID, nil, nil, b.currentSummary(threadID))
		b.hub.Flush(threadID)
	}()
	return nil
}

// tryCompactCommand 判断线程的 provider 是否实现了压缩命令：是则启动后台压缩并返回 true
// （错误以时间线提示条目上报），否则返回 false 让 /compact 维持原有投递路径。
func (b *MemoryBackend) tryCompactCommand(threadID string) bool {
	_, h, err := b.sessionCommandForThread(threadID)
	if err != nil {
		if errors.Is(err, ErrCommandRunning) {
			_ = b.AppendNotice(threadID, "这一轮还在进行，等它结束再压缩")
			return true
		}
		return false
	}
	if _, ok := h.(harness.ContextCompactor); !ok {
		return false
	}
	if err := b.CompactThread(context.Background(), threadID, ""); err != nil {
		_ = b.AppendNotice(threadID, "压缩失败："+err.Error())
	}
	return true
}

// currentSummary 取线程当前的推送摘要；线程不存在时返回零值摘要。
func (b *MemoryBackend) currentSummary(threadID string) wire.ThreadSummary {
	b.mu.Lock()
	defer b.mu.Unlock()
	if td, ok := b.threads[threadID]; ok {
		return b.summaryForPublishLocked(td)
	}
	return wire.ThreadSummary{}
}

// =====================================================================
// 按消息 / 条目分叉
// =====================================================================

// entryIDForMessage 把宿主时间线的消息 id 映射成 pi 的条目 id：get_fork_messages 返回的
// 用户消息与时间线里的用户消息按出现顺序一一对应，用「pi 文本以时间线文本结尾」校验
// （发给 pi 的 prompt 带人设前缀与指导词，时间线原文在尾部）；校验不过时退回按位置对齐。
func (b *MemoryBackend) entryIDForMessage(ctx context.Context, cmd harness.SessionCommand, forker harness.SessionForker, threadID, messageID string) (string, error) {
	b.mu.Lock()
	td, ok := b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return "", store.ErrNotFound
	}
	if err := b.ensureMessagesLocked(td, threadID); err != nil {
		b.mu.Unlock()
		return "", err
	}
	b.ensureMessagesLoadedLocked(td)
	idx := -1
	userCount := 0
	for _, m := range td.messages {
		if m.Role != "user" {
			continue
		}
		if m.ID == messageID {
			idx = userCount
			break
		}
		userCount++
	}
	targetText := ""
	if idx >= 0 {
		for _, m := range td.messages {
			if m.ID == messageID {
				targetText = strings.TrimSpace(m.Text)
				break
			}
		}
	}
	b.mu.Unlock()
	if idx < 0 {
		return "", fmt.Errorf("message %s not found in thread %s", messageID, threadID)
	}

	mctx, cancel := context.WithTimeout(ctx, forkMessagesTimeout)
	defer cancel()
	msgs, err := forker.ForkMessages(mctx, cmd)
	if err != nil {
		return "", err
	}
	if idx >= len(msgs) {
		return "", errors.New("该消息在 pi 会话里找不到对应的分叉点")
	}
	cand := msgs[idx]
	if targetText != "" && strings.HasSuffix(strings.TrimSpace(cand.Text), targetText) {
		return cand.EntryID, nil
	}
	// 位置对齐失败时按文本后缀在整个列表里找一次，找不到仍然用位置对齐的结果
	// （compact 历史轮、handoff 注入都会让数量对不齐，位置是最后的兜底）。
	for _, m := range msgs {
		if targetText != "" && strings.HasSuffix(strings.TrimSpace(m.Text), targetText) {
			return m.EntryID, nil
		}
	}
	return cand.EntryID, nil
}

// BranchThreadAt 从指定时间线消息处切换分支（「从此处编辑」）：pi 从该消息对应的条目
// 分叉出新会话文件并就地切换，本线程的模型上下文从该消息之前开始，时间线显示不变。
func (b *MemoryBackend) BranchThreadAt(ctx context.Context, threadID, messageID string) error {
	cmd, h, err := b.sessionCommandForThread(threadID)
	if err != nil {
		return mapCommandErr(err)
	}
	forker, ok := h.(harness.SessionForker)
	if !ok {
		return errors.New("当前引擎不支持分支操作")
	}
	if cmd.SessionID == "" {
		return errNoSession
	}
	entryID, err := b.entryIDForMessage(ctx, cmd, forker, threadID, messageID)
	if err != nil {
		return err
	}
	return b.branchThreadAtEntry(ctx, threadID, cmd, forker, entryID)
}

// BranchThreadAtEntry 从 pi 条目 id 直接切换分支（分支导航的分支点点击）。
func (b *MemoryBackend) BranchThreadAtEntry(ctx context.Context, threadID, entryID string) error {
	cmd, h, err := b.sessionCommandForThread(threadID)
	if err != nil {
		return mapCommandErr(err)
	}
	forker, ok := h.(harness.SessionForker)
	if !ok {
		return errors.New("当前引擎不支持分支操作")
	}
	if cmd.SessionID == "" {
		return errNoSession
	}
	return b.branchThreadAtEntry(ctx, threadID, cmd, forker, entryID)
}

// branchThreadAtEntry 执行 fork 并把线程会话切换到分叉出的新会话文件。
func (b *MemoryBackend) branchThreadAtEntry(ctx context.Context, threadID string, cmd harness.SessionCommand, forker harness.SessionForker, entryID string) error {
	cctx, cancel := context.WithTimeout(ctx, commandTurnTimeout)
	defer cancel()
	cmd.EntryID = entryID
	sw, err := forker.ForkAt(cctx, cmd)
	if err != nil {
		return err
	}
	if sw.SessionID == "" || sw.SessionID == cmd.SessionID {
		return errors.New("分叉未产生新会话")
	}

	b.mu.Lock()
	td, ok := b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return store.ErrNotFound
	}
	td.piPrevSessions = append(td.piPrevSessions, sw.PreviousSessionID)
	td.sessionID = sw.SessionID
	td.needsHandoff = false
	b.mu.Unlock()
	b.persistThreadSession(threadID, sw.SessionID)
	return b.AppendNotice(threadID, "已切换到该消息处的分支：此前的历史不再发给模型")
}

// ForkThreadAt 从指定时间线消息处分叉出一个独立新会话：pi 分叉出新会话文件后，
// 原线程保持原会话文件不变，新线程直接恢复分叉出的会话（模型上下文即分叉点之前的历史）。
// 返回新会话 ID。
func (b *MemoryBackend) ForkThreadAt(ctx context.Context, threadID, messageID string) (string, error) {
	cmd, h, err := b.sessionCommandForThread(threadID)
	if err != nil {
		return "", mapCommandErr(err)
	}
	forker, ok := h.(harness.SessionForker)
	if !ok {
		return "", errors.New("当前引擎不支持分叉操作")
	}
	if cmd.SessionID == "" {
		return "", errNoSession
	}
	entryID, err := b.entryIDForMessage(ctx, cmd, forker, threadID, messageID)
	if err != nil {
		return "", err
	}
	return b.forkThreadToNew(ctx, threadID, cmd, forker, entryID)
}

// CloneThread 克隆会话：复制当前分支为独立新会话并切换，原线程保持原会话文件不变。
// 返回新会话 ID。
func (b *MemoryBackend) CloneThread(ctx context.Context, threadID string) (string, error) {
	cmd, h, err := b.sessionCommandForThread(threadID)
	if err != nil {
		return "", mapCommandErr(err)
	}
	forker, ok := h.(harness.SessionForker)
	if !ok {
		return "", errors.New("当前引擎不支持克隆操作")
	}
	if cmd.SessionID == "" {
		return "", errNoSession
	}
	return b.forkThreadToNewWith(ctx, threadID, cmd, forker, func(cctx context.Context) (harness.SessionSwitch, error) {
		return forker.CloneAt(cctx, cmd)
	}, "已克隆")
}

// forkThreadToNew 分叉出新会话文件并创建独立新线程接管它。
func (b *MemoryBackend) forkThreadToNew(ctx context.Context, threadID string, cmd harness.SessionCommand, forker harness.SessionForker, entryID string) (string, error) {
	return b.forkThreadToNewWith(ctx, threadID, cmd, forker, func(cctx context.Context) (harness.SessionSwitch, error) {
		c := cmd
		c.EntryID = entryID
		return forker.ForkAt(cctx, c)
	}, "已分叉")
}

// forkThreadToNewWith 调用 fork/clone 拿到新会话文件，然后创建一条新线程恢复它；
// 原线程会话保持不变。新线程沿用源线程的供应商与模型设置，时间线以一条来源提示起步。
func (b *MemoryBackend) forkThreadToNewWith(ctx context.Context, threadID string, cmd harness.SessionCommand, forker harness.SessionForker, run func(context.Context) (harness.SessionSwitch, error), actionWord string) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, commandTurnTimeout)
	defer cancel()
	sw, err := run(cctx)
	if err != nil {
		return "", err
	}
	if sw.SessionID == "" || sw.SessionID == cmd.SessionID {
		return "", errors.New("分叉未产生新会话")
	}

	nowTime := time.Now()
	now := nowTime.UTC().Format(time.RFC3339Nano)
	b.mu.Lock()
	orig, ok := b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return "", store.ErrNotFound
	}
	if err := b.ensureMessagesLocked(orig, threadID); err != nil {
		b.mu.Unlock()
		return "", err
	}

	newThreadID := newUUID()
	origTitle := orig.summary.Title
	newSummary := orig.summary
	newSummary.ID = newThreadID
	newSummary.Title = actionWord + "：" + origTitle
	newSummary.IsRunning = false
	newSummary.IsArchived = false
	newSummary.IsPinned = false
	newSummary.IsDormant = false
	newSummary.HasUnread = false
	newSummary.Attention = "normal"
	newSummary.Section = "recent"
	newSummary.UpdatedAt = now
	newSummary.LastErrorText = ""
	newSummary.ForkedFromThreadID = optionalString(threadID)
	newSummary.ForkedFromMessageID = nil
	// Swarm 系列的编排继承不适用：分叉会话独立工作。
	newSummary.SwarmEnabled = false

	// 新线程的模型上下文在 pi 分叉会话里，时间线只放一条来源提示。
	kind := "info"
	notice := wire.ThreadMessage{
		ID:        newUUID(),
		Role:      "system",
		Text:      fmt.Sprintf("已%s「%s」：模型上下文包含分叉点之前的对话历史。", actionWord, origTitle),
		CreatedAt: now,
		TurnIndex: 0,
		Kind:      &kind,
	}

	var minSort int64
	hasExisting := false
	for _, t := range b.threads {
		if t.summary.ProjectID == newSummary.ProjectID && (!hasExisting || t.sortOrder < minSort) {
			minSort = t.sortOrder
			hasExisting = true
		}
	}
	var sortOrder int64
	if hasExisting {
		sortOrder = minSort - 1
	}
	newSummary.OrderKey = formatOrderKey(sortOrder)

	b.threads[newThreadID] = &memoryThread{
		summary:       newSummary,
		createdAt:     nowTime,
		sortOrder:     sortOrder,
		queueRevision: 1,
		messages:      []wire.ThreadMessage{notice},
		sessionID:     sw.SessionID,
		persisted:     make(map[string]bool),
		pending:       make(map[string]*pendingRequest),
		alwaysAllow:   make(map[string]bool),
	}
	if proj, ok := b.projects[newSummary.ProjectID]; ok {
		proj.ThreadCount++
		b.projects[newSummary.ProjectID] = proj
	}
	s := b.store
	b.mu.Unlock()

	if s != nil {
		pCtx, pCancel := persistCtx()
		if err := s.CreateThread(pCtx, threadToStore(newSummary, "", sortOrder, "")); err != nil {
			pCancel()
			b.mu.Lock()
			delete(b.threads, newThreadID)
			if proj, ok := b.projects[newSummary.ProjectID]; ok {
				proj.ThreadCount--
				b.projects[newSummary.ProjectID] = proj
			}
			b.mu.Unlock()
			return "", fmt.Errorf("store create forked thread: %w", err)
		}
		pCancel()
		b.persistMessages(newThreadID, []wire.ThreadMessage{notice})
	}
	return newThreadID, nil
}

// persistThreadSession 把线程的 provider 会话 id 写穿到 store。
func (b *MemoryBackend) persistThreadSession(threadID, sessionID string) {
	if b.store != nil {
		pCtx, pCancel := persistCtx()
		if err := b.store.UpdateThreadSession(pCtx, threadID, sessionID); err != nil {
			log.Printf("store update thread session %s error: %v", threadID, err)
		}
		pCancel()
	}
}

// mapCommandErr 把线程定位类错误转成可展示的中文文案。
func mapCommandErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return err
	case errors.Is(err, ErrCommandRunning), errors.Is(err, ErrSplitRunning):
		return ErrCommandRunning
	default:
		return err
	}
}

// =====================================================================
// 分支树与「回到最新」
// =====================================================================

// ThreadBranchTree 返回 pi 会话的分支树（分支点导航用）；非 pi 后端返回明确错误。
func (b *MemoryBackend) ThreadBranchTree(ctx context.Context, threadID string) (*harness.BranchTree, error) {
	cmd, h, err := b.sessionCommandForThread(threadID)
	if err != nil {
		return nil, mapCommandErr(err)
	}
	lister, ok := h.(harness.BranchLister)
	if !ok {
		return nil, errors.New("当前引擎不支持分支导航")
	}
	if cmd.SessionID == "" {
		return nil, errNoSession
	}
	cctx, cancel := context.WithTimeout(ctx, commandTurnTimeout)
	defer cancel()
	return lister.BranchTree(cctx, cmd)
}

// BranchNavLatestAvailable 报告线程是否有可「回到最新」的历史会话文件。
func (b *MemoryBackend) BranchNavLatestAvailable(threadID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	td, ok := b.threads[threadID]
	return ok && len(td.piPrevSessions) > 0
}

// BackToLatestSession 把线程切回分叉前的最新会话文件（分支导航「回到最新」）。
func (b *MemoryBackend) BackToLatestSession(ctx context.Context, threadID string) error {
	cmd, h, err := b.sessionCommandForThread(threadID)
	if err != nil {
		return mapCommandErr(err)
	}
	forker, ok := h.(harness.SessionForker)
	if !ok {
		return errors.New("当前引擎不支持分支导航")
	}
	b.mu.Lock()
	td, ok := b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return store.ErrNotFound
	}
	if len(td.piPrevSessions) == 0 {
		b.mu.Unlock()
		return errors.New("没有可返回的分支")
	}
	target := td.piPrevSessions[len(td.piPrevSessions)-1]
	b.mu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, commandTurnTimeout)
	defer cancel()
	// commandSession 按 target 找不到匹配的驻留进程时会用 --session target 起临时进程，
	// 切换失败不影响线程状态；成功后才更新线程会话。
	back := cmd
	back.SessionID = target
	sw, err := forker.SwitchSession(cctx, back)
	if err != nil {
		return err
	}

	b.mu.Lock()
	td, ok = b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return store.ErrNotFound
	}
	if n := len(td.piPrevSessions); n > 0 {
		td.piPrevSessions = td.piPrevSessions[:n-1]
	}
	td.sessionID = sw.SessionID
	td.needsHandoff = false
	b.mu.Unlock()
	b.persistThreadSession(threadID, sw.SessionID)
	return b.AppendNotice(threadID, "已回到最新分支")
}

// =====================================================================
// pi 斜杠命令并入补全
// =====================================================================

// piCommandTimeout 是 get_commands（pi 侧斜杠命令清单）的等待上限。
const piCommandTimeout = 5 * time.Second

// piSlashCommandsFor 返回 pi 侧注册的斜杠命令；调用失败（无驻留进程、pi 未启动等）时
// 返回 nil，命令补全回退到本地目录，不打断用户输入。
func (b *MemoryBackend) piSlashCommandsFor(ctx context.Context, threadID string) []wire.RemoteCommand {
	cmd, h, err := b.sessionCommandForThread(threadID)
	if err != nil || cmd.SessionID == "" {
		return nil
	}
	querier, ok := h.(harness.SessionQuery)
	if !ok {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, piCommandTimeout)
	defer cancel()
	infos, err := querier.SlashCommands(cctx, cmd)
	if err != nil {
		return nil
	}
	out := make([]wire.RemoteCommand, 0, len(infos))
	for _, info := range infos {
		out = append(out, wire.RemoteCommand{
			Name:      info.Name,
			Detail:    info.Description,
			IsBuiltIn: false,
			Kind:      "command",
		})
	}
	return out
}
