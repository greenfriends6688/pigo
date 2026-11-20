package pigoui

import (
	"strings"
	"unicode/utf8"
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
