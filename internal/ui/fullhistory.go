package pigoui

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// pi 自带的会话导出模板：左侧是带搜索与 Default/No-tools/User/Labeled/All
// 筛选的会话树，右侧是消息正文。这里原样嵌入，保证与 pi /export 的交互一致。
//
//go:embed fullhistory/template.html fullhistory/template.css fullhistory/template.js fullhistory/vendor/*.js
var fullHistoryAssets embed.FS

// 亮色主题变量：模板原本由 pi 主题注入，这里给一套与 Pigo 界面协调的亮色值。
const fullHistoryThemeVars = `
	--text: #24292f;
	--muted: #6e7781;
	--dim: #d0d7de;
	--border: #d8dee4;
	--borderAccent: #0969da;
	--accent: #0969da;
	--hover: #f3f4f6;
	--selectedBg: #ddf4ff;
	--error: #cf222e;
	--success: #1a7f37;
	--warning: #9a6700;
	--userMessageBg: #f6f8fa;
	--userMessageText: #24292f;
	--customMessageBg: #fff8c5;
	--customMessageLabel: #9a6700;
	--customMessageText: #4d2d00;
	--thinkingText: #6e7781;
	--toolOutput: #57606a;
	--toolErrorBg: #ffebe9;
	--toolSuccessBg: #dafbe1;
	--toolPendingBg: #fff8c5;
	--toolDiffAdded: #1a7f37;
	--toolDiffRemoved: #cf222e;
	--toolDiffContext: #6e7781;
	--mdHeading: #24292f;
	--mdLink: #0969da;
	--mdCode: #0550ae;
	--mdCodeBlockBorder: #d8dee4;
	--mdQuote: #57606a;
	--mdQuoteBorder: #d8dee4;
	--mdHr: #d8dee4;
	--mdListBullet: #57606a;
	--syntaxComment: #6e7781;
	--syntaxKeyword: #cf222e;
	--syntaxFunction: #8250df;
	--syntaxString: #0a3069;
	--syntaxNumber: #0550ae;
	--syntaxType: #953800;
	--syntaxVariable: #24292f;
	--syntaxOperator: #24292f;
	--syntaxPunctuation: #57606a;`

// pi 会话条目（只保留模板需要的字段）。
type historyEntry struct {
	ID        string                 `json:"id"`
	ParentID  *string                `json:"parentId"`
	Timestamp string                 `json:"timestamp,omitempty"`
	Type      string                 `json:"type"`
	Message   map[string]any         `json:"message,omitempty"`
	Label     string                 `json:"label,omitempty"`
	TargetID  string                 `json:"targetId,omitempty"`
	Extra     map[string]interface{} `json:"-"`
}

type historySessionData struct {
	Header        map[string]any `json:"header"`
	Entries       []historyEntry `json:"entries"`
	LeafID        string         `json:"leafId"`
	SystemPrompt  *string        `json:"systemPrompt"`
	Tools         []any          `json:"tools"`
	RenderedTools map[string]any `json:"renderedTools,omitempty"`
}

func historyTimestamp(t time.Time) string {
	if t.IsZero() {
		return time.Now().UTC().Format(time.RFC3339Nano)
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func historyParseTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	return time.Now()
}

func historyContent(text string, media []MessageMedia) []any {
	content := make([]any, 0, 2)
	if text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	_ = media // Pigo 的 MessageMedia 只有元信息，图片数据由附件系统单独管理。
	return content
}

// buildFullHistoryHTML 把 Pigo 的消息转换为 pi 会话条目，再用 pi 的导出模板渲染。
// 这样「完整历史」就获得与 pi /export 一样的搜索 + 筛选切换 + 分支树交互。
func buildFullHistoryHTML(thread Thread, msgs []Message) (string, error) {
	entries := make([]historyEntry, 0, len(msgs))
	var prevID *string
	leafID := ""
	for i, m := range msgs {
		id := m.ID
		if id == "" {
			id = fmt.Sprintf("pigo-%d", i)
		}
		ts := historyParseTime(m.CreatedAt)
		entry := historyEntry{ID: id, ParentID: prevID, Timestamp: historyTimestamp(ts), Type: "message"}
		content := historyContent(m.Text, m.Media)

		switch m.Role {
		case "user":
			entry.Message = map[string]any{"role": "user", "content": content}
		case "assistant":
			entry.Message = map[string]any{"role": "assistant", "content": content}
		case "tool":
			name := m.ToolName
			if name == "" {
				name = "tool"
			}
			callID := m.ID + "-call"
			if callID == "" {
				callID = fmt.Sprintf("call-%d", i)
			}
			// 配一个 toolCall 条目，模板就能显示工具名与参数。
			callParent := prevID
			callEntry := historyEntry{
				ID: callID, ParentID: callParent, Timestamp: historyTimestamp(ts), Type: "message",
				Message: map[string]any{
					"role": "assistant",
					"content": []any{map[string]any{
						"type": "toolCall", "id": callID, "name": name,
						"arguments": m.ToolInput,
					}},
				},
			}
			entries = append(entries, callEntry)
			prevID = &callEntry.ID
			entry.ParentID = prevID
			entry.Message = map[string]any{
				"role": "toolResult", "toolCallId": callID, "toolName": name,
				"content": content,
			}
		case "reasoning":
			entry.Message = map[string]any{
				"role":       "assistant",
				"content":    []any{map[string]any{"type": "thinking", "thinking": m.Text}},
				"stopReason": "toolUse",
			}
		default:
			entry.Message = map[string]any{"role": "assistant", "content": content}
		}
		entries = append(entries, entry)
		leafID = entry.ID
		idCopy := entry.ID
		prevID = &idCopy
	}

	data := historySessionData{
		Header: map[string]any{
			"type": "session", "id": thread.ID, "version": 3,
			"timestamp": historyTimestamp(thread.UpdatedAt), "cwd": "",
		},
		Entries: entries, LeafID: leafID,
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	payload := base64.StdEncoding.EncodeToString(raw)

	css := readFullHistoryAsset("fullhistory/template.css")
	css = strings.Replace(css, "{{THEME_VARS}}", fullHistoryThemeVars, 1)
	css = strings.Replace(css, "{{BODY_BG}}", "#ffffff", 1)
	css = strings.Replace(css, "{{CONTAINER_BG}}", "#f6f8fa", 1)
	css = strings.Replace(css, "{{INFO_BG}}", "#fff8c5", 1)

	html := readFullHistoryAsset("fullhistory/template.html")
	html = strings.Replace(html, "{{CSS}}", css, 1)
	html = strings.Replace(html, "{{JS}}", readFullHistoryAsset("fullhistory/template.js"), 1)
	html = strings.Replace(html, "{{SESSION_DATA}}", payload, 1)
	html = strings.Replace(html, "{{MARKED_JS}}", readFullHistoryAsset("fullhistory/vendor/marked.min.js"), 1)
	html = strings.Replace(html, "{{MARKED_CJK_FRIENDLY_JS}}", readFullHistoryAsset("fullhistory/vendor/marked-cjk-friendly.min.js"), 1)
	html = strings.Replace(html, "{{HIGHLIGHT_JS}}", readFullHistoryAsset("fullhistory/vendor/highlight.min.js"), 1)
	return html, nil
}

func readFullHistoryAsset(name string) string {
	b, err := fullHistoryAssets.ReadFile(name)
	if err != nil {
		return ""
	}
	return string(b)
}
