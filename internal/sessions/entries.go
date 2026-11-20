package sessions

import (
	"bytes"
	"encoding/json"
	"strings"
)

// 本文件提供 pi 会话 JSONL 的「条目级」读取：保留条目类型（message /
// compaction / model_change / …）与消息内容的结构化块（文本、思考、工具调用、
// 工具结果），供分支切片与分页读取使用。既有 ReadMessages 保持原语义不动。

// Block 是消息 content 里的一个结构化块。镜像 pi 的内容块字段名（见
// pi-web lib/session-reader.ts entryToUiMessage）：
//   - text:       Text
//   - thinking:   Thinking（thinkingSignature 等签名字段不保留）
//   - toolCall / tool_use（旧别名）: ToolCallID / ToolName / Arguments
//   - toolResult 块: Text
//   - image 等其它块: 只记 Kind，数据不入内存。
type Block struct {
	Kind       string
	Text       string
	Thinking   string
	ToolCallID string
	ToolName   string
	Arguments  string // toolCall 的 arguments 原样 JSON（对象）；解析失败时为空
}

// EntryMessage 是一条 message 条目的容错视图。
type EntryMessage struct {
	Role       string // user / assistant / toolResult / system
	Blocks     []Block
	ToolCallID string // toolResult 消息带的调用 ID
	ToolName   string // toolResult 消息带的工具名
	IsError    bool
}

// Entry 是一行 JSONL 的容错视图。未知字段忽略，坏行不产生 Entry。
type Entry struct {
	Type      string // session / message / compaction / model_change / thinking_level_change / session_info / custom / context_edit / branch_summary / custom_message …
	ID        string
	ParentID  string
	Timestamp string
	Message   *EntryMessage // type == message 时非 nil
	Summary   string        // type == compaction 时的压缩摘要
}

// rawEntryLine / rawEntryMsg / rawBlock 是解析用的一次性结构，字段全部可选。
type rawEntryLine struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ParentID  string          `json:"parentId"`
	Timestamp string          `json:"timestamp"`
	Summary   string          `json:"summary"`
	Message   *rawEntryMsg    `json:"message"`
	Content   json.RawMessage `json:"content"` // 兼容个别变体把 content 放在条目上
}

type rawEntryMsg struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	IsError    bool            `json:"isError"`
}

type rawBlock struct {
	Type       string          `json:"type"`
	Text       string          `json:"text"`
	Thinking   string          `json:"thinking"`
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Arguments  json.RawMessage `json:"arguments"`
	Input      json.RawMessage `json:"input"` // tool_use 旧别名
	ToolCallID string          `json:"toolCallId"`
}

// ParseEntry 解析一行 JSONL；空行、坏行返回 ok=false。
func ParseEntry(line []byte) (entry Entry, ok bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return Entry{}, false
	}
	var raw rawEntryLine
	if err := json.Unmarshal(line, &raw); err != nil {
		return Entry{}, false
	}
	entry = Entry{
		Type:      raw.Type,
		ID:        raw.ID,
		ParentID:  raw.ParentID,
		Timestamp: raw.Timestamp,
		Summary:   raw.Summary,
	}
	if raw.Message != nil {
		m := &EntryMessage{
			Role:       raw.Message.Role,
			ToolCallID: raw.Message.ToolCallID,
			ToolName:   raw.Message.ToolName,
			IsError:    raw.Message.IsError,
			Blocks:     parseBlocks(raw.Message.Content),
		}
		// pi 的 toolResult 的结果文本直接放在 content 里（字符串或 text 块数组），
		// Blocks 已经带上了；ToolName 缺失时无补全来源，保持为空。
		entry.Message = m
	} else if len(raw.Content) > 0 {
		// 极少数写法把 content 挂在条目本身上：也按 message 读取。
		entry.Message = &EntryMessage{Blocks: parseBlocks(raw.Content)}
	}
	return entry, entry.ID != "" || entry.Type == "session"
}

// ParseEntries 把整段 JSONL 数据解析成条目列表（保持文件顺序）。
// 坏行跳过；warnings 非 nil 时把跳过原因追加进去（受 maxWarnings 上限约束）。
func ParseEntries(data []byte, warnings *[]string) []Entry {
	out := make([]Entry, 0, 64)
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		entry, ok := ParseEntry(line)
		if !ok {
			if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
				addWarning(warnings, "skip malformed entry")
			}
			continue
		}
		out = append(out, entry)
	}
	return out
}

// parseBlocks 把 message.content（字符串或块数组）解析成结构化块。
func parseBlocks(raw json.RawMessage) []Block {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) == nil && strings.TrimSpace(text) != "" {
			return []Block{{Kind: "text", Text: strings.TrimSpace(text)}}
		}
		return nil
	}
	if raw[0] != '[' {
		return nil
	}
	var list []rawBlock
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	out := make([]Block, 0, len(list))
	for _, b := range list {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				out = append(out, Block{Kind: "text", Text: strings.TrimSpace(b.Text)})
			}
		case "thinking":
			if strings.TrimSpace(b.Thinking) != "" {
				out = append(out, Block{Kind: "thinking", Thinking: strings.TrimSpace(b.Thinking)})
			}
		case "toolCall", "tool_use":
			blk := Block{Kind: "toolCall", ToolCallID: b.ID, ToolName: b.Name}
			args := b.Arguments
			if len(args) == 0 {
				args = b.Input
			}
			if isJSONObject(args) {
				blk.Arguments = string(args)
			}
			out = append(out, blk)
		case "toolResult", "tool_result":
			out = append(out, Block{Kind: "toolResult", Text: strings.TrimSpace(b.Text), ToolCallID: b.ToolCallID})
		case "image":
			out = append(out, Block{Kind: "image"})
		default:
			// 未知块只记类型，避免把 base64 之类的巨大数据带进内存。
			out = append(out, Block{Kind: b.Type})
		}
	}
	return out
}

// isJSONObject 判断原始 JSON 是否为对象（工具参数一定是对象；字符串/数组不算）。
func isJSONObject(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && raw[0] == '{'
}

// blocksText 拼接 content 里的 text 块（字符串 content 也算），用于 user /
// assistant 的正文。thinking 与工具参数不进正文。
func blocksText(blocks []Block) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Kind == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, strings.TrimSpace(b.Text))
		}
	}
	return strings.Join(parts, "\n")
}
