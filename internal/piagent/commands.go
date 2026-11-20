package piagent

// 本文件实现 harness 可选扩展（internal/harness/session_commands.go）：绕过「一轮对话」，
// 直接对驻留（或临时拉起）的 pi 进程发送会话级 RPC 命令——手动压缩、分叉、克隆、分支树、
// 会话统计与命令清单。这些命令只覆盖 pi RPC 协议里真实存在的命令（rpc-types.d.ts 的 33 个）；
// pi-web 包装层的 fork_branch / navigate_tree / abort_compaction 不是 pi --mode rpc 的命令，
// 直连 pi 的本包发不了，对应能力由 fork（分叉点切换）与 switch_session（回到指定会话）承担。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

var (
	_ harness.ContextCompactor = (*Harness)(nil)
	_ harness.SessionForker    = (*Harness)(nil)
	_ harness.BranchLister     = (*Harness)(nil)
	_ harness.SessionQuery     = (*Harness)(nil)
)

// errSessionBusy 表示该线程的驻留进程正在跑一轮，不能并发执行会话级命令。
var errSessionBusy = errors.New("piagent: 会话正在运行，请等当前轮次结束后再试")

// commandSession 为一条会话级命令取用 pi 进程：线程上有空闲、会话文件匹配的驻留进程就复用，
// 否则按 --session 起一个一次性进程。返回的 release 必须调用：驻留进程回到空闲，
// 一次性进程关闭回收。sessionID 为空的会话没有可恢复的内容，直接报错。
func (h *Harness) commandSession(ctx context.Context, cmd harness.SessionCommand) (*session, func(), error) {
	if cmd.SessionID == "" {
		return nil, nil, errors.New("piagent: 会话还没有内容")
	}
	h.mu.Lock()
	cur := h.sessions[cmd.ThreadID]
	var sess *session
	if cur != nil && !cur.isDead() {
		if cur.isBusy() {
			// 驻留进程正在跑一轮：同一会话文件不允许第二个进程并发写，直接拒绝。
			h.mu.Unlock()
			return nil, nil, errSessionBusy
		}
		if sid, _, _ := cur.sessionState(); sid == cmd.SessionID {
			cur.markBusy()
			sess = cur
		}
	}
	h.mu.Unlock()
	if sess != nil {
		return sess, func() { sess.markIdle() }, nil
	}

	turn := harness.Turn{ThreadID: cmd.ThreadID, SessionID: cmd.SessionID, WorkDir: cmd.WorkDir}
	s, err := h.startEphemeral(turn, h.planLaunch(turn))
	if err != nil {
		return nil, nil, err
	}
	return s, func() { _ = s.client.Close() }, nil
}

// =====================================================================
// 手动压缩
// =====================================================================

// compactCommand 构造 compact 请求（pi RPC：customInstructions 可选）。
func compactCommand(customInstructions string) wire.Command {
	cmd := wire.Command{wire.FType: wire.CmdCompact}
	if customInstructions != "" {
		cmd[wire.FCustomInstructions] = customInstructions
	}
	return cmd
}

// Compact 手动压缩指定会话的上下文。压缩期间 pi 发出的 compaction_start/compaction_end
// 事件没有轮次挂接、按丢弃处理；压缩结果以应答数据为准，由上层落到时间线。
func (h *Harness) Compact(ctx context.Context, cmd harness.SessionCommand) (harness.CompactionResult, error) {
	s, release, err := h.commandSession(ctx, cmd)
	if err != nil {
		return harness.CompactionResult{}, err
	}
	defer release()
	f, err := h.callOK(ctx, s, compactCommand(cmd.CustomInstructions))
	if err != nil {
		return harness.CompactionResult{}, err
	}
	return parseCompactionResult(f.Data)
}

// parseCompactionResult 解析 compact 应答（pi CompactionResult 的子集）。
func parseCompactionResult(raw json.RawMessage) (harness.CompactionResult, error) {
	var data struct {
		Summary              string `json:"summary"`
		TokensBefore         *int64 `json:"tokensBefore"`
		EstimatedTokensAfter *int64 `json:"estimatedTokensAfter"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return harness.CompactionResult{}, fmt.Errorf("piagent: 解析压缩结果: %w", err)
	}
	out := harness.CompactionResult{Summary: data.Summary}
	if data.TokensBefore != nil {
		out.TokensBefore = *data.TokensBefore
	}
	if data.EstimatedTokensAfter != nil {
		out.EstimatedTokensAfter = *data.EstimatedTokensAfter
	}
	return out, nil
}

// =====================================================================
// 分叉 / 克隆 / 会话切换
// =====================================================================

// forkCommand 构造 fork 请求。pi 的 fork 从指定条目分叉（默认不含该条目）并就地切换到新会话。
func forkCommand(entryID string) wire.Command {
	return wire.Command{wire.FType: wire.CmdFork, wire.FEntryId: entryID}
}

// cloneCommand 构造 clone 请求：复制当前分支（叶子处）并就地切换。
func cloneCommand() wire.Command {
	return wire.Command{wire.FType: wire.CmdClone}
}

// switchSessionCommand 构造 switch_session 请求：把当前进程切回指定会话文件。
func switchSessionCommand(sessionID string) wire.Command {
	return wire.Command{wire.FType: wire.CmdSwitchSession, wire.FSessionPath: sessionID}
}

// forkMessages 构造 get_fork_messages 请求：返回可用于分叉定位的用户消息（entryId + 文本）。
func forkMessagesCommand() wire.Command {
	return wire.Command{wire.FType: wire.CmdGetForkMessages}
}

// ForkMessages 返回该会话可用于分叉的用户消息列表（按会话内出现顺序）。
func (h *Harness) ForkMessages(ctx context.Context, cmd harness.SessionCommand) ([]harness.ForkMessage, error) {
	s, release, err := h.commandSession(ctx, cmd)
	if err != nil {
		return nil, err
	}
	defer release()
	f, err := h.callOK(ctx, s, forkMessagesCommand())
	if err != nil {
		return nil, err
	}
	return parseForkMessages(f.Data)
}

func parseForkMessages(raw json.RawMessage) ([]harness.ForkMessage, error) {
	var data struct {
		Messages []struct {
			EntryID string `json:"entryId"`
			Text    string `json:"text"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("piagent: 解析分叉消息: %w", err)
	}
	out := make([]harness.ForkMessage, 0, len(data.Messages))
	for _, m := range data.Messages {
		if m.EntryID == "" {
			continue
		}
		out = append(out, harness.ForkMessage{EntryID: m.EntryID, Text: m.Text})
	}
	return out, nil
}

// ForkAt 从指定条目分叉并就地切换。pi 复制出一个新会话文件并 rebind 当前进程，
// 原会话文件保持不变；切换后的会话文件以 get_state 回报为准。
func (h *Harness) ForkAt(ctx context.Context, cmd harness.SessionCommand) (harness.SessionSwitch, error) {
	return h.forkLike(ctx, cmd, forkCommand(cmd.EntryID))
}

// CloneAt 克隆当前分支并就地切换。
func (h *Harness) CloneAt(ctx context.Context, cmd harness.SessionCommand) (harness.SessionSwitch, error) {
	return h.forkLike(ctx, cmd, cloneCommand())
}

// SwitchSession 把当前进程切回指定会话文件（分支导航「回到最新」用）。
func (h *Harness) SwitchSession(ctx context.Context, cmd harness.SessionCommand) (harness.SessionSwitch, error) {
	if cmd.SessionID == "" {
		return harness.SessionSwitch{}, errors.New("piagent: 会话还没有内容")
	}
	s, release, err := h.commandSession(ctx, cmd)
	if err != nil {
		return harness.SessionSwitch{}, err
	}
	defer release()
	previous := cmd.SessionID
	if sid, _, _ := s.sessionState(); sid != "" {
		previous = sid
	}
	if _, err := h.callOK(ctx, s, switchSessionCommand(cmd.SessionID)); err != nil {
		return harness.SessionSwitch{}, err
	}
	sid, err := h.stateSessionID(ctx, s)
	if err != nil {
		return harness.SessionSwitch{}, err
	}
	return harness.SessionSwitch{PreviousSessionID: previous, SessionID: sid}, nil
}

// forkLike 发出 fork/clone 命令并确认切换成功。
func (h *Harness) forkLike(ctx context.Context, cmd harness.SessionCommand, request wire.Command) (harness.SessionSwitch, error) {
	s, release, err := h.commandSession(ctx, cmd)
	if err != nil {
		return harness.SessionSwitch{}, err
	}
	defer release()
	previous := cmd.SessionID
	if sid, _, _ := s.sessionState(); sid != "" {
		previous = sid
	}
	f, err := h.callOK(ctx, s, request)
	if err != nil {
		return harness.SessionSwitch{}, err
	}
	var data struct {
		Cancelled bool `json:"cancelled"`
	}
	_ = json.Unmarshal(f.Data, &data)
	if data.Cancelled {
		return harness.SessionSwitch{}, errors.New("piagent: 分叉被扩展回调取消")
	}
	sid, err := h.stateSessionID(ctx, s)
	if err != nil {
		return harness.SessionSwitch{}, err
	}
	return harness.SessionSwitch{PreviousSessionID: previous, SessionID: sid}, nil
}

// stateSessionID 发 get_state 取当前生效的会话文件；分叉/克隆/切换之后 pi 进程的会话已经
// 被替换，上层必须按这个值更新线程的会话 id，否则下一轮会恢复回旧会话。
func (h *Harness) stateSessionID(ctx context.Context, s *session) (string, error) {
	f, err := h.callOK(ctx, s, wire.Command{wire.FType: wire.CmdGetState})
	if err != nil {
		return "", err
	}
	sid := sessionIDFromState(f.Data)
	if sid == "" {
		return "", errors.New("piagent: get_state 未回报会话文件")
	}
	s.setSessionID(sid)
	return sid, nil
}

// =====================================================================
// 分支树
// =====================================================================

// getTreeCommand 构造 get_tree 请求。
func getTreeCommand() wire.Command {
	return wire.Command{wire.FType: wire.CmdGetTree}
}

// BranchTree 返回会话的分支树（节点只保留导航字段，不保留消息正文）。
func (h *Harness) BranchTree(ctx context.Context, cmd harness.SessionCommand) (*harness.BranchTree, error) {
	s, release, err := h.commandSession(ctx, cmd)
	if err != nil {
		return nil, err
	}
	defer release()
	f, err := h.callOK(ctx, s, getTreeCommand())
	if err != nil {
		return nil, err
	}
	return parseBranchTree(f.Data)
}

// rawTreeNode 是 get_tree 应答里节点的直通形状（entry 可能带完整消息，这里只取导航字段）。
type rawTreeNode struct {
	Entry struct {
		ID      string          `json:"id"`
		Type    string          `json:"type"`
		Message json.RawMessage `json:"message"`
	} `json:"entry"`
	Label    string        `json:"label"`
	Children []rawTreeNode `json:"children"`
}

func parseBranchTree(raw json.RawMessage) (*harness.BranchTree, error) {
	var data struct {
		Tree   []rawTreeNode `json:"tree"`
		LeafID string        `json:"leafId"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("piagent: 解析分支树: %w", err)
	}
	out := &harness.BranchTree{LeafID: data.LeafID}
	for _, n := range data.Tree {
		out.Roots = append(out.Roots, branchNodeFromRaw(n))
	}
	return out, nil
}

// branchPreviewLimit 限制分支树节点预览的 rune 数，导航用途足够。
const branchPreviewLimit = 60

func branchNodeFromRaw(n rawTreeNode) *harness.BranchNode {
	node := &harness.BranchNode{ID: n.Entry.ID, Label: n.Label}
	if n.Entry.Message != nil {
		role, preview := messagePreview(n.Entry.Message)
		node.Role, node.Preview = role, preview
	}
	for _, c := range n.Children {
		node.Children = append(node.Children, branchNodeFromRaw(c))
	}
	return node
}

// messagePreview 从 get_tree 条目的 message 字段取角色与正文预览：content 可能是字符串
// 或内容块数组（只认 text 块），截断到 branchPreviewLimit 个 rune。
func messagePreview(raw json.RawMessage) (role, preview string) {
	var msg struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		return "", ""
	}
	role = msg.Role
	var text string
	if err := json.Unmarshal(msg.Content, &text); err == nil {
		return role, truncateRunesPreview(text)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(msg.Content, &blocks); err == nil {
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				text = b.Text
				break
			}
		}
	}
	return role, truncateRunesPreview(text)
}

func truncateRunesPreview(text string) string {
	runes := []rune(text)
	if len(runes) <= branchPreviewLimit {
		return text
	}
	return string(runes[:branchPreviewLimit]) + "…"
}

// =====================================================================
// 会话统计 / 命名 / 命令清单
// =====================================================================

// getSessionStatsCommand 构造 get_session_stats 请求。
func getSessionStatsCommand() wire.Command {
	return wire.Command{wire.FType: wire.CmdGetSessionStats}
}

// setSessionNameCommand 构造 set_session_name 请求。
func setSessionNameCommand(name string) wire.Command {
	return wire.Command{wire.FType: wire.CmdSetSessionName, wire.FName: name}
}

// getCommandsCommand 构造 get_commands 请求。
func getCommandsCommand() wire.Command {
	return wire.Command{wire.FType: wire.CmdGetCommands}
}

// SessionStats 返回 pi 会话的统计数字。
func (h *Harness) SessionStats(ctx context.Context, cmd harness.SessionCommand) (*harness.SessionStats, error) {
	s, release, err := h.commandSession(ctx, cmd)
	if err != nil {
		return nil, err
	}
	defer release()
	f, err := h.callOK(ctx, s, getSessionStatsCommand())
	if err != nil {
		return nil, err
	}
	return parseSessionStats(f.Data)
}

func parseSessionStats(raw json.RawMessage) (*harness.SessionStats, error) {
	var data struct {
		SessionID         string `json:"sessionId"`
		UserMessages      int64  `json:"userMessages"`
		AssistantMessages int64  `json:"assistantMessages"`
		ToolCalls         int64  `json:"toolCalls"`
		TotalMessages     int64  `json:"totalMessages"`
		Tokens            struct {
			Input  int64 `json:"input"`
			Output int64 `json:"output"`
			Total  int64 `json:"total"`
		} `json:"tokens"`
		Cost float64 `json:"cost"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("piagent: 解析会话统计: %w", err)
	}
	return &harness.SessionStats{
		SessionID:         data.SessionID,
		UserMessages:      data.UserMessages,
		AssistantMessages: data.AssistantMessages,
		ToolCalls:         data.ToolCalls,
		TotalMessages:     data.TotalMessages,
		InputTokens:       data.Tokens.Input,
		OutputTokens:      data.Tokens.Output,
		TotalTokens:       data.Tokens.Total,
		CostUSD:           data.Cost,
	}, nil
}

// SetSessionName 设置 pi 侧的会话名（与宿主的线程标题相互独立）。
func (h *Harness) SetSessionName(ctx context.Context, cmd harness.SessionCommand) error {
	if cmd.Name == "" {
		return errors.New("piagent: 会话名不能为空")
	}
	s, release, err := h.commandSession(ctx, cmd)
	if err != nil {
		return err
	}
	defer release()
	_, err = h.callOK(ctx, s, setSessionNameCommand(cmd.Name))
	return err
}

// SlashCommands 返回 pi 侧注册的斜杠命令（扩展命令、提示模板、技能）。
func (h *Harness) SlashCommands(ctx context.Context, cmd harness.SessionCommand) ([]harness.SlashCommandInfo, error) {
	s, release, err := h.commandSession(ctx, cmd)
	if err != nil {
		return nil, err
	}
	defer release()
	f, err := h.callOK(ctx, s, getCommandsCommand())
	if err != nil {
		return nil, err
	}
	return parseSlashCommands(f.Data)
}

func parseSlashCommands(raw json.RawMessage) ([]harness.SlashCommandInfo, error) {
	var data struct {
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Source      string `json:"source"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("piagent: 解析命令清单: %w", err)
	}
	out := make([]harness.SlashCommandInfo, 0, len(data.Commands))
	for _, c := range data.Commands {
		if c.Name == "" {
			continue
		}
		out = append(out, harness.SlashCommandInfo{Name: c.Name, Description: c.Description, Source: c.Source})
	}
	return out, nil
}
