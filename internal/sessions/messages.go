package sessions

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"strings"
)

// Message 是一条可从 jsonl 直接读出的会话消息，刻意不依赖任何 GUI 包。
// ID 是 pi 自己写的条目 id（结构化读取派生的思考/工具消息带 -think-N / -tool-N
// 后缀）；Role 为 user / assistant / tool / system；Text 是正文。
//
// 结构化字段由 EntriesToMessages 填充（ReadMessages 只填前五个字段）：
// Kind 为 thinking / compaction 时表示该消息是思考或压缩边界；
// ToolName / ToolInput / ToolStatus 相关字段仅在 role 为 tool 时出现。
type Message struct {
	ID, Role, Text, CreatedAt string
	TurnIndex                 int
	Kind                      string // thinking / compaction；空表示普通消息
	// 工具调用结构化字段（role == tool 时出现）。
	ToolName        string // 工具名称（bash、edit …）
	ToolInput       string // 调用参数原样 JSON
	ToolCompletedAt string // 结果完成时间（RFC3339）
	IsError         bool   // 工具结果是否报错
}

// toolResultLegacyLimit 是旧版 ReadMessages 给工具结果正文的上限。
// 结构化读取（branch.go）已经把它放宽到 toolResultLimit（64k）；这里保留一个
// 一样的口径，让兼容路径与结构化路径的工具结果上限一致。
const toolResultLegacyLimit = toolResultLimit

// ReadMessages 按文件顺序读取一个 pi 会话的全部可见消息。
// 空行、损坏的行、未知角色都会被跳过；若 warnings 非 nil，跳过原因会追加进去
// （总量受 maxWarnings 限制），因此单个坏文件不会让整段历史加载失败。
//
// 截断口径：工具结果正文按 toolResultLegacyLimit（64k）截断；用户与助手的正文
// 不再截断（此前一刀切 8000 rune 会把长回复截掉，工具输出反而看不出内容）。
func ReadMessages(path string, warnings *[]string) ([]Message, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	out := make([]Message, 0, 64)
	scanner := bufio.NewScanner(f)
	// 单行可能带很大的 system preamble，使用比默认值更大的缓冲。
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	turn := 0
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var entry rawEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			addWarning(warnings, "skip malformed line: "+err.Error())
			continue
		}
		if entry.Type != "message" || entry.Message == nil {
			continue
		}
		role := entry.Message.Role
		text := messageText(entry.Message.Content)
		if text == "" {
			continue
		}
		switch role {
		case "user":
			turn++
		case "assistant", "toolResult", "system":
		default:
			continue
		}
		if role == "toolResult" {
			role = "tool"
		}
		limit := 0 // 用户与助手正文不截断
		if role == "tool" {
			limit = toolResultLegacyLimit
		}
		out = append(out, Message{
			ID:        entry.ID,
			Role:      role,
			Text:      truncateRunes(text, limit),
			CreatedAt: entry.Timestamp,
			TurnIndex: turn,
		})
	}
	if err := scanner.Err(); err != nil {
		// 已经解析出的消息仍然可用，坏尾行只记警告。
		addWarning(warnings, "read messages: "+err.Error())
	}
	return out, nil
}

// messageText 提取 content 中人类可读的正文：纯字符串，或 text / thinking /
// tool_result 等块里的文本。工具参数与签名不进入正文。
func messageText(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return ""
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if (b.Type == "text" || b.Type == "thinking") && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, strings.TrimSpace(b.Text))
		}
	}
	return strings.Join(parts, "\n")
}
