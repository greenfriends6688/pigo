package sessions

// 本文件实现 pi-web 的分支切片语义（lib/session-reader.ts sliceActiveBranch /
// buildSessionContext）：pi 条目通过 id / parentId 构成一棵树，把叶子到根的
// 父链反向取出来就是当前激活分支；尾部分页时按「可见条目」计数并带一个原始
// 条目数上限，避免一大段工具流量把用户消息挤出窗口。

// countsTowardTail 与 pi-web countsTowardTail 一致：compaction 与 user /
// assistant 消息计入分页预算；toolResult、system 前导等不计量，否则在工具密集
// 的会话里 50 条窗口可能只剩一条用户消息。
func countsTowardTail(entry Entry) bool {
	if entry.Type == "compaction" {
		return true
	}
	if entry.Type != "message" || entry.Message == nil {
		return false
	}
	switch entry.Message.Role {
	case "user", "assistant":
		return true
	}
	return false
}

// minRawWindowEntries / rawWindowCap 与 pi-web 同名常量一致。
const minRawWindowEntries = 200

func rawWindowCap(tail int) int {
	if tail < 1 {
		tail = 1
	}
	cap := tail * 6
	if cap < minRawWindowEntries {
		return minRawWindowEntries
	}
	return cap
}

// SliceEntries 从 entries（文件顺序）里取激活分支的一段：从 leafID（为空时取
// 最后一个带 ID 的条目）沿 parentId 向根走，collect 到 maxVisible 个可见条目或
// rawWindowCap 个原始条目为止，最后反转成时间正序。excludeLeaf 为真时先把叶子
// 退到它的父条目——分页翻上一页时用它避免与已加载页重复（pi-web 的 excludeLeaf）。
//
// maxVisible <= 0 表示不设上限（采用会话时取整条分支）。
//
// 真实 pi 会话文件目前是线性追加（每个条目的 parentId 指向前一个条目，文件里
// 没有分叉样本），此时切片退化为「文件末尾往前 maxVisible 个可见条目」；API 仍
// 按树实现，带分叉的文件（例如以后支持 retry/fork 落盘）无需改动。
func SliceEntries(entries []Entry, leafID string, maxVisible int, excludeLeaf bool) []Entry {
	if len(entries) == 0 {
		return nil
	}
	if maxVisible <= 0 {
		maxVisible = len(entries)
	}
	byID := make(map[string]Entry, len(entries))
	for _, e := range entries {
		if e.ID != "" {
			byID[e.ID] = e
		}
	}
	var leaf Entry
	if leafID != "" {
		leaf = byID[leafID]
		if leaf.ID == "" {
			return nil
		}
	} else {
		for i := len(entries) - 1; i >= 0; i-- {
			if entries[i].ID != "" && entries[i].Type != "session" {
				leaf = entries[i]
				break
			}
		}
		if leaf.ID == "" {
			return nil
		}
	}
	if excludeLeaf {
		parent := byID[leaf.ParentID]
		leaf = parent
		if leaf.ID == "" {
			return nil
		}
	}
	chain := make([]Entry, 0, 64)
	visible := 0
	rawCap := rawWindowCap(maxVisible)
	current := leaf
	for {
		chain = append(chain, current)
		if countsTowardTail(current) {
			visible++
		}
		if visible >= maxVisible || len(chain) >= rawCap {
			break
		}
		parent := byID[current.ParentID]
		if parent.ID == "" {
			break
		}
		current = parent
	}
	// 反转成时间正序。
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}
	return chain
}

// SliceHasMore 报告切片之上是否还有更早的历史：切片最旧条目还挂着父条目就是有
// （无论父条目是否在输入里），与 pi-web 的 hasMore（sliced[0]?.parentId）一致。
func SliceHasMore(slice []Entry) bool {
	return len(slice) > 0 && slice[0].ParentID != ""
}

// 工具结果文本在结构化读取里的上限：足够装下绝大多数命令输出，又不至于把一条
// base64 日志整段镜像给界面。
const toolResultLimit = 64 << 10

// EntriesToMessages 把激活分支切片映射成展示消息（时间正序）：
//   - user / assistant 的 text 块 → 正文（不截断）；
//   - assistant 的 thinking 块 → 独立的 thinking 消息（UI 按 reasoning 渲染）；
//   - assistant 的 toolCall 块与同分支内 role=toolResult 的结果按 toolCallId 配对，
//     合成一条 role=tool 消息（ToolName / ToolInput / ToolStatus / 结果正文，
//     结果正文按 toolResultLimit 截断）；没有配到结果的调用单独成行；
//   - compaction 条目 → 一条 kind=compaction 的消息（正文为压缩摘要）；
//   - system 前导、model_change 等元数据条目不产生消息。
//
// TurnIndex 沿用 ReadMessages 的口径：每个 user 条目开启一个新回合。
func EntriesToMessages(entries []Entry) []Message {
	results, consumed := collectToolResults(entries)
	out := make([]Message, 0, len(entries))
	turn := 0
	for _, e := range entries {
		switch {
		case e.Type == "compaction":
			out = append(out, Message{
				ID:        e.ID,
				Role:      "system",
				Kind:      "compaction",
				Text:      e.Summary,
				CreatedAt: e.Timestamp,
				TurnIndex: turn,
			})
		case e.Type != "message" || e.Message == nil:
			// session / model_change / thinking_level_change / session_info /
			// custom 等元数据条目不进时间线。
		case e.Message.Role == "system":
			// pi >= 0.86 的 system 前导是 provider 输入，不是对话内容。
		case e.Message.Role == "user":
			turn++
			text := blocksText(e.Message.Blocks)
			if text == "" {
				continue
			}
			out = append(out, Message{
				ID:        e.ID,
				Role:      "user",
				Text:      text,
				CreatedAt: e.Timestamp,
				TurnIndex: turn,
			})
		case e.Message.Role == "assistant":
			out = appendAssistantMessages(out, e, turn, results, consumed)
		case e.Message.Role == "toolResult":
			// 已与前面的 toolCall 配对的结果在上面消费；走到这里说明配对的调用
			// 不在本切片里（分页边界把它切在了更早的页），单独落一条结果行。
			if consumed[e.ID] {
				continue
			}
			text := blocksText(e.Message.Blocks)
			if text == "" && !e.Message.IsError {
				continue
			}
			out = append(out, Message{
				ID:        e.ID,
				Role:      "tool",
				ToolName:  e.Message.ToolName,
				Text:      truncateRunes(text, toolResultLimit),
				IsError:   e.Message.IsError,
				CreatedAt: e.Timestamp,
				TurnIndex: turn,
			})
		}
	}
	return out
}

// toolResultInfo 记录一个 toolResult 条目解出来的结果。
type toolResultInfo struct {
	text    string
	isError bool
	at      string
	// entryID 是这条结果自己的条目 ID，配对消费时用它标记 consumed。
	entryID string
}

// collectToolResults 按 toolCallId（兼容用结果条目 ID 关联的写法）索引切片内的
// 全部结果；consumed 记下被配对消费的结果条目 ID，避免同一条结果既合成进调用行、
// 又单独落一条结果行。
func collectToolResults(entries []Entry) (results map[string]toolResultInfo, consumed map[string]bool) {
	results = make(map[string]toolResultInfo)
	consumed = make(map[string]bool)
	for _, e := range entries {
		if e.Type != "message" || e.Message == nil || e.Message.Role != "toolResult" || e.ID == "" {
			continue
		}
		info := toolResultInfo{
			text:    blocksText(e.Message.Blocks),
			isError: e.Message.IsError,
			at:      e.Timestamp,
			entryID: e.ID,
		}
		if e.Message.ToolCallID != "" {
			results[e.Message.ToolCallID] = info
		}
		results[e.ID] = info // 兼容个别写法用条目 ID 关联
	}
	return results, consumed
}

// appendAssistantMessages 把一条 assistant 条目展开成 thinking / tool / 正文消息，
// 块顺序保持原样（pi 的产出顺序即思考 → 工具调用 → 正文）。toolCall 尽量与
// results 里按 toolCallId 配到的结果合并成一条完整工具消息。
func appendAssistantMessages(out []Message, e Entry, turn int, results map[string]toolResultInfo, consumed map[string]bool) []Message {
	toolSeq := 0
	thinkSeq := 0
	textSeq := 0
	for _, b := range e.Message.Blocks {
		switch b.Kind {
		case "thinking":
			thinkSeq++
			out = append(out, Message{
				ID:        derivedID(e.ID, "think", thinkSeq),
				Role:      "assistant",
				Kind:      "thinking",
				Text:      b.Thinking,
				CreatedAt: e.Timestamp,
				TurnIndex: turn,
			})
		case "toolCall":
			toolSeq++
			msg := Message{
				ID:        derivedID(e.ID, "tool", toolSeq),
				Role:      "tool",
				ToolName:  b.ToolName,
				ToolInput: b.Arguments,
				CreatedAt: e.Timestamp,
				TurnIndex: turn,
			}
			if res, ok := results[b.ToolCallID]; ok {
				// 配到结果：正文放结果文本，状态与完成时间一并带上。
				msg.Text = truncateRunes(res.text, toolResultLimit)
				msg.IsError = res.isError
				msg.ToolCompletedAt = res.at
				if res.entryID != "" {
					consumed[res.entryID] = true
				}
				delete(results, b.ToolCallID)
			}
			out = append(out, msg)
		case "text":
			textSeq++
			id := e.ID
			if thinkSeq > 0 || toolSeq > 0 || textSeq > 1 {
				// 同一条目拆出了别的消息：正文也要一个不冲突的派生 ID。
				id = derivedID(e.ID, "text", textSeq)
			}
			out = append(out, Message{
				ID:        id,
				Role:      "assistant",
				Text:      b.Text,
				CreatedAt: e.Timestamp,
				TurnIndex: turn,
			})
		}
	}
	return out
}

// derivedID 生成一条目内第 n 个派生消息的稳定 ID。
func derivedID(entryID, kind string, n int) string {
	return entryID + "-" + kind + "-" + itoa(n)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
