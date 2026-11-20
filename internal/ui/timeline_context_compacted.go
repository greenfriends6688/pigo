package pigoui

import (
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

// contextCompactionInfo 是压缩边界行从消息正文里解析出的 token 数。
// 后端只给取整后的 k 值（如 120k → 12k），这里原样保留，避免伪造精度。
type contextCompactionInfo struct {
	before    string
	after     string
	hasBefore bool
	hasAfter  bool
}

// detail 把压缩前后 token 数拼成展开后的说明；没有任何数字时返回空串。
func (in contextCompactionInfo) detail() string {
	switch {
	case in.hasBefore && in.hasAfter:
		return "压缩前 " + in.before + " tokens → 压缩后 " + in.after + " tokens"
	case in.hasBefore:
		return "压缩前 " + in.before + " tokens"
	case in.hasAfter:
		return "压缩后 " + in.after + " tokens"
	}
	return ""
}

var (
	contextCompactionCache   sync.Map // message ID -> contextCompactionInfo
	contextCompactedOpenMu   sync.Mutex
	contextCompactedOpenRows = make(map[string]bool)
)

// contextCompactionInfoFor 解析并缓存某条压缩消息的 token 数；消息不可变，缓存按 ID 命中。
// 渲染函数每帧都会执行，解析只做一次。
func contextCompactionInfoFor(m Message) contextCompactionInfo {
	if cached, ok := contextCompactionCache.Load(m.ID); ok {
		return cached.(contextCompactionInfo)
	}
	info := parseContextCompaction(m.Text)
	contextCompactionCache.Store(m.ID, info)
	return info
}

// parseContextCompaction 从「已压缩上下文 · 120k → 12k」这类正文里取出前后 token 数。
func parseContextCompaction(text string) contextCompactionInfo {
	var info contextCompactionInfo
	for _, part := range strings.Split(text, "·") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if idx := strings.Index(part, "→"); idx >= 0 {
			before := strings.TrimSpace(strings.TrimPrefix(part[:idx], "压缩前"))
			after := strings.TrimSpace(strings.TrimPrefix(part[idx+len("→"):], "压缩后"))
			before = strings.TrimSpace(strings.TrimSuffix(before, "tokens"))
			after = strings.TrimSpace(strings.TrimSuffix(after, "tokens"))
			if before != "" {
				info.before, info.hasBefore = before, true
			}
			if after != "" {
				info.after, info.hasAfter = after, true
			}
			continue
		}
		if strings.HasPrefix(part, "压缩前") {
			before := strings.TrimSpace(strings.TrimPrefix(part, "压缩前"))
			before = strings.TrimSpace(strings.TrimSuffix(before, "tokens"))
			if before != "" {
				info.before, info.hasBefore = before, true
			}
		}
	}
	return info
}

// contextCompactedExpanded 读取某条压缩行的展开状态。
func contextCompactedExpanded(msgID string) bool {
	contextCompactedOpenMu.Lock()
	defer contextCompactedOpenMu.Unlock()
	return contextCompactedOpenRows[msgID]
}

// toggleContextCompacted 切换压缩行展开状态。
func toggleContextCompacted(msgID string) {
	contextCompactedOpenMu.Lock()
	contextCompactedOpenRows[msgID] = !contextCompactedOpenRows[msgID]
	contextCompactedOpenMu.Unlock()
}

// renderContextCompactedDivider 渲染「已压缩上下文」边界行：左右两条淡色横线夹住一枚可展开的胶囊。
// 胶囊固定显示「已压缩上下文」，展开后显示压缩前后的 token 数；没有 token 数据时不可展开。
// 它只是界线，上面的历史照常显示、可以滚动回看。
func renderContextCompactedDivider(c *ui.Context, s *chatState, m Message) ui.Element {
	info := contextCompactionInfoFor(m)
	detail := info.detail()
	expandable := detail != ""
	expanded := expandable && contextCompactedExpanded(m.ID)

	col := ui.Column(c.Key("context-compacted-"+m.ID)).FillWidth().Gap(Space2).Margin(0, 0, Space3, 0)
	col.Children(func() {
		row := ui.Row(c.Key("context-compacted-row-" + m.ID)).
			FillWidth().
			AlignItems(ui.Center).
			Gap(Space3)
		row.Children(func() {
			ui.Box(c.Key("context-compacted-left-" + m.ID)).
				Height(Hairline).
				Grow(1).
				Shrink(1).
				MinWidth(0).
				Background(ThemeDivider(c))
			pill := ui.Row(c.Key("context-compacted-pill-"+m.ID)).
				Label(contextCompactedNotice).
				AlignItems(ui.Center).
				Gap(Space2).
				Height(ControlSM).
				Padding(0, Space4).
				Radius(RadiusPill).
				Shrink(0)
			if expandable {
				pill.Cursor(ui.CursorPointer).OnClick(func() {
					toggleContextCompacted(m.ID)
					s.invalidate()
				})
				if pill.Hovered() {
					pill.Background(ThemeHover(c))
				}
			}
			pill.Children(func() {
				ui.Icon(c, IconFoldVertical()).Size(IconSM, IconSM).TextColor(ThemeAccent(c))
				ui.Text(c, contextCompactedNotice).
					FontSize(scaledFont(TypeCaption)).
					TextColor(ThemeSecondaryText(c)).
					SingleLine()
				if expandable {
					rotate := float32(0)
					if expanded {
						rotate = 180
					}
					ui.Icon(c, IconChevronDown()).Size(IconSM, IconSM).Rotate(rotate).TextColor(ThemeSecondaryText(c))
				}
			})
			ui.Box(c.Key("context-compacted-right-" + m.ID)).
				Height(Hairline).
				Grow(1).
				Shrink(1).
				MinWidth(0).
				Background(ThemeDivider(c))
		})
		if expanded {
			ui.Row(c.Key("context-compacted-detail-"+m.ID)).
				FillWidth().
				Justify(ui.Center).
				Padding(0, Space5).
				Transition(motionCollapse(c)).
				Children(func() {
					ui.Text(c, detail).
						FontSize(scaledFont(TypeCaption)).
						TextColor(ThemeSecondaryText(c)).
						Selectable()
				})
		}
	})
	return col
}
