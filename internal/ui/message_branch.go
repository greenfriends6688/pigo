package pigoui

import (
	"context"
	"strings"
	"unicode/utf8"

	"pigo/internal/config"
)

// branchHistoryDigestLimit 是降级分支时带入的历史摘要上限（rune）：只在前端不支持复制历史时使用。
const branchHistoryDigestLimit = 2400

// branchFromHere 从消息之前另起分支：锚定到该消息之前最近的助手最终答复，
// 把这段历史复制到新会话，原会话保持不变、不做截断。用户提问与助手消息都适用；
// 该消息本身不进入新会话，便于在新会话里重新编辑或重新生成。
// 锚点存在但后端不支持复制历史时，退化为新建会话并把此前对话摘要作为首条上下文发送，
// 具体见 branchOrCreateThread。
func (s *chatState) branchFromHere(m Message) {
	anchor := s.editAnchorID(m.ID)
	s.forkFromMessageWithHistory(anchor, s.branchHistoryDigest(m.ID, false))
}

// branchFromMessage 从助手最终答复处分出新会话，复制到该答复为止的历史（含答复本身）。
// 用于操作栏与右键菜单里「从这条回复分支」的既有语义。
func (s *chatState) branchFromMessage(m Message) {
	if m.Role != "assistant" || !m.IsFinal {
		s.branchFromHere(m)
		return
	}
	s.forkFromMessageWithHistory(m.ID, s.branchHistoryDigest(m.ID, true))
}

// branchHistoryDigest 把目标消息之前的用户提问与助手最终答复压成一段纯文本摘要。
// includeTarget 为真时把目标消息本身也算进去（助手分支的降级路径要保留这条答复）。
// 只在用户点击分支时调用，不在渲染路径里执行。
func (s *chatState) branchHistoryDigest(targetID string, includeTarget bool) string {
	s.mu.Lock()
	msgs := append([]Message(nil), s.messages...)
	s.mu.Unlock()

	var b strings.Builder
	for _, m := range msgs {
		isTarget := m.ID == targetID
		if isTarget && !includeTarget {
			break
		}
		if m.Role != "user" && !(m.Role == "assistant" && m.IsFinal) {
			if isTarget && includeTarget {
				break
			}
			continue
		}
		text := strings.TrimSpace(m.Text)
		if text == "" {
			if isTarget && includeTarget {
				break
			}
			continue
		}
		role := "用户"
		if m.Role == "assistant" {
			role = "助手"
		}
		text = truncateRunes(text, 400)
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(role)
		b.WriteString("：")
		b.WriteString(text)
		if utf8.RuneCountInString(b.String()) >= branchHistoryDigestLimit {
			break
		}
		if isTarget && includeTarget {
			break
		}
	}
	return truncateRunes(strings.TrimSpace(b.String()), branchHistoryDigestLimit)
}

// branchContextText 给降级路径带入的历史摘要加上明确说明，避免被误读成用户新指令。
func branchContextText(digest string) string {
	digest = strings.TrimSpace(digest)
	if digest == "" {
		return ""
	}
	return "[从此处另起分支] 以下为此前对话摘要，请在此基础上继续：\n\n" + digest
}

// selectedThreadIsPi 判断当前选中会话是否为 pi 后端：只有 pi 会话才有真正的上下文分支命令
// （就地切换分支、按分叉点分叉新会话、克隆）。其他引擎沿用「复制历史摘要」的降级分支。
func selectedThreadIsPi(s *chatState) bool {
	if s == nil || s.client == nil {
		return false
	}
	tid := selectedThreadIDSnapshot(s)
	if tid == "" {
		return false
	}
	return s.threadProvider(tid) == config.ProviderPi
}

// branchAtMessageInPlace 从该消息处切换分支（仅 pi 会话）：后端从该消息对应的 pi 条目分叉出
// 新会话文件并就地切换，本会话继续，模型上下文从该消息之前开始；时间线显示不变，
// 后端会追加一条系统提示说明上下文边界。
func (s *chatState) branchAtMessageInPlace(m Message) {
	s.mu.Lock()
	tid := s.selectedThreadID
	busy := s.sending || s.sentDraft != nil
	s.mu.Unlock()
	if tid == "" {
		s.setToast("分支失败：未选中会话")
		return
	}
	if busy {
		s.setToast("请等待消息发送完成后重试")
		return
	}
	if !s.beginMessageBranch(m.ID) {
		return
	}
	s.setToast("正在切换分支…")
	go func() {
		defer s.endMessageBranch(m.ID)
		if err := s.client.BranchThreadAt(context.Background(), tid, m.ID); err != nil {
			s.setToast("分支失败：" + err.Error())
			return
		}
		s.setToast("已切换到该消息处的分支")
	}()
}

// forkAtMessageNewThread 从该消息处分叉出独立新会话（仅 pi 会话）：新会话直接恢复 pi 分叉出的
// 会话文件（模型上下文即分叉点之前的历史），原会话保持不变。
func (s *chatState) forkAtMessageNewThread(m Message) {
	s.mu.Lock()
	tid := s.selectedThreadID
	seq := s.watchSeq
	busy := s.sending || s.sentDraft != nil
	var projectID string
	for _, th := range s.threads {
		if th.ID == tid {
			projectID = th.ProjectID
			break
		}
	}
	s.mu.Unlock()
	if tid == "" {
		s.setToast("分叉失败：未选中会话")
		return
	}
	if busy {
		s.setToast("请等待消息发送完成后重试")
		return
	}
	if !s.beginMessageBranch(m.ID) {
		return
	}
	s.setToast("正在分叉新会话…")
	go func() {
		defer s.endMessageBranch(m.ID)
		ctx := context.Background()
		newThreadID, err := s.client.ForkThreadAt(ctx, tid, m.ID)
		if err != nil {
			s.setToast("分叉失败：" + err.Error())
			return
		}
		s.reloadProjectThreads(projectID)
		s.updateWorkspace(func() {
			s.mu.Lock()
			unchanged := !s.closed && s.selectedThreadID == tid && s.watchSeq == seq
			s.mu.Unlock()
			if !unchanged {
				s.setToast("已分叉新会话，请从侧边栏打开")
				return
			}
			s.selectThread(newThreadID)
			s.setToast("已分叉新会话")
		})
	}()
}

// cloneThreadAction 克隆当前分支为独立新会话（仅 pi 会话）：新会话恢复克隆出的 pi 会话文件，
// 原会话保持不变，成功后刷新会话列表并切换过去。
func (s *chatState) cloneThreadAction(projectID, threadID string) {
	if s == nil || s.client == nil || threadID == "" {
		return
	}
	if !s.beginMessageBranch(threadID) {
		return
	}
	s.setToast("正在克隆会话…")
	go func() {
		defer s.endMessageBranch(threadID)
		ctx := context.Background()
		newThreadID, err := s.client.CloneThread(ctx, threadID)
		if err != nil {
			s.setToast("克隆失败：" + err.Error())
			return
		}
		s.reloadProjectThreads(projectID)
		s.updateWorkspace(func() {
			s.mu.Lock()
			unchanged := !s.closed && s.selectedThreadID == threadID
			s.mu.Unlock()
			if !unchanged {
				s.setToast("已克隆新会话，请从侧边栏打开")
				return
			}
			s.selectThread(newThreadID)
			s.setToast("已克隆新会话")
		})
	}()
}

// reloadProjectThreads 重新拉取指定项目的会话列表并合并进本地状态；projectID 为空时跳过。
func (s *chatState) reloadProjectThreads(projectID string) {
	if projectID == "" {
		return
	}
	threads, err := s.client.Threads(context.Background(), projectID)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.threadsByProj[projectID] = SortThreads(threads)
	var all []Thread
	for _, list := range s.threadsByProj {
		all = append(all, list...)
	}
	s.threads = SortThreads(all)
	// 新建/分叉后的列表重载可能带来新的待处理请求/运行标记。
	s.bumpThreadsRuntimeLocked()
	s.mu.Unlock()
}
