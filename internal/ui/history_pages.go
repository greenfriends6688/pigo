package pigoui

import (
	"context"

	"github.com/egoist/mygo/ui"
)

// 本文件是历史消息分页加载（尾读 + 向上翻页）的界面侧状态与渲染。
// 打开会话只拉末尾一屏（HistoryTail），时间线顶部出现「加载更早的消息」，
// 点击后 HistoryBefore 向前翻一页并前插；mygo 列表按稳定 Key 保持滚动位置，
// 前插不会把用户正在看的内容顶走。

// historyPageLimit 是一次拉取的可见消息条数：约一屏半，翻页节奏与 pi-web 一致。
const historyPageLimit = 60

// HistoryPage 是一次分页拉取的历史消息页。
type HistoryPage struct {
	// Messages 为时间正序（旧 → 新）。
	Messages []Message
	// HasMore 表示锚点之上是否还有更早的历史。
	HasMore bool
	// OldestID 是本页最旧一条消息的 ID，作为 HistoryBefore 的锚点。
	// 注意：pi 采用消息里的思考/工具行是派生 ID，锚点以本字段为准。
	OldestID string
}

// historyMoreState 记录一个会话的分页状态，由 s.mu 保护。
type historyMoreState struct {
	hasMore  bool
	oldestID string // 当前已加载最旧一条消息的 ID（HistoryBefore 锚点）
	loading  bool   // 正在拉取更早的一页
}

// applyHistoryPageLocked 把一页结果登记进分页状态；initial 为真表示这是打开
// 会话后的首屏。调用方需持有 s.mu。
func (s *chatState) applyHistoryPageLocked(tid string, page HistoryPage, initial bool) {
	if initial {
		s.ensureHistoryMoreMap()
		if page.HasMore && page.OldestID != "" {
			s.historyMore[tid] = historyMoreState{hasMore: true, oldestID: page.OldestID}
		} else {
			delete(s.historyMore, tid)
		}
		return
	}
	st, ok := s.historyMore[tid]
	if !ok {
		return
	}
	if page.HasMore && page.OldestID != "" {
		st.oldestID = page.OldestID
		s.historyMore[tid] = st
	} else {
		delete(s.historyMore, tid)
	}
}

// ensureHistoryMoreMap 懒初始化分页状态表；调用方需持有 s.mu。
func (s *chatState) ensureHistoryMoreMap() {
	if s.historyMore == nil {
		s.historyMore = make(map[string]historyMoreState)
	}
}

// loadEarlierHistory 点击「加载更早的消息」：拉锚点之前的一页并前插。
// 前插用 ID 去重（Watch 快照可能已经把更早的消息带进来），锚点状态随之推进；
// 全部加载完后时间线顶部不再出现入口。加载期间重复点击被 loading 标记挡住。
func (s *chatState) loadEarlierHistory(tid string) {
	if s == nil || tid == "" {
		return
	}
	s.mu.Lock()
	s.ensureHistoryMoreMap()
	st, ok := s.historyMore[tid]
	if !ok || st.loading || st.oldestID == "" {
		s.mu.Unlock()
		return
	}
	anchor := st.oldestID
	st.loading = true
	s.historyMore[tid] = st
	s.mu.Unlock()

	go func() {
		ctx := context.Background()
		page, err := s.client.HistoryBefore(ctx, tid, anchor, historyPageLimit)
		s.mu.Lock()
		defer s.mu.Unlock()
		cur, ok := s.historyMore[tid]
		if ok {
			cur.loading = false
			s.historyMore[tid] = cur
		}
		if err != nil {
			s.timelineLoadErrors[tid] = "加载更早的消息失败: " + err.Error()
			return
		}
		// 拉取期间用户可能已切到别的会话，那边的历史不能被本页覆盖。
		if s.closed || s.selectedThreadID != tid {
			return
		}
		if len(page.Messages) == 0 && !page.HasMore {
			delete(s.historyMore, tid)
			s.messagesRev++
			return
		}
		// ID 去重后前插：Watch 快照或实时流可能已把部分更早消息送进列表。
		existing := make(map[string]struct{}, len(s.messages))
		for _, m := range s.messages {
			existing[m.ID] = struct{}{}
		}
		older := make([]Message, 0, len(page.Messages))
		for _, m := range page.Messages {
			if _, dup := existing[m.ID]; !dup {
				older = append(older, m)
			}
		}
		if len(older) > 0 {
			merged := make([]Message, 0, len(older)+len(s.messages))
			merged = append(merged, older...)
			merged = append(merged, s.messages...)
			s.messages = merged
		}
		s.applyHistoryPageLocked(tid, page, false)
		s.messagesRev++
		// 前插进来的是既有正文，跳过打字机效果。
		s.markRevealBaselineLocked(s.messages)
		s.invalidate()
	}()
}

// loadEarlierItem 构造时间线最顶部的「加载更早的消息」条目。
// 故意不进拼装缓存：分页状态随后台拉取随时变化，现插现用才不会缺失或残留。
func loadEarlierItem(tid string) timelineItem {
	return timelineItem{kind: timelineItemLoadEarlier, id: "load-earlier-" + tid, threadID: tid}
}

// withLoadEarlierItem 在时间线最顶部插入「加载更早的消息」入口：
// 还有更早历史且不在加载中时出现；加载中显示拉取状态，没有更早历史时整行缺席。
func (s *chatState) withLoadEarlierItem(items []timelineItem) []timelineItem {
	if s == nil {
		return items
	}
	s.mu.Lock()
	tid := s.selectedThreadID
	st, ok := s.historyMore[tid]
	s.mu.Unlock()
	if !ok || !st.hasMore || tid == "" {
		return items
	}
	return append([]timelineItem{loadEarlierItem(tid)}, items...)
}

// renderLoadEarlierRow 渲染「加载更早的消息」：一行居中的次要文字按钮，
// 加载中换成「正在加载…」纯文本；上次失败时在按钮下方附一行错误说明，
// 按钮仍可点击重试。
func renderLoadEarlierRow(c *ui.Context, s *chatState, item timelineItem) {
	tid := item.threadID
	s.mu.Lock()
	st, ok := s.historyMore[tid]
	loadErr := s.timelineLoadErrors[tid]
	s.mu.Unlock()
	if !ok || !st.hasMore {
		return
	}
	ui.Column(c.Key(item.id+"-row")).FillWidth().AlignItems(ui.Center).Margin(0, 0, 10, 0).Children(func() {
		if st.loading {
			ui.Row(c.Key(item.id+"-loading")).Gap(Space2).AlignItems(ui.Center).Padding(Space1, Space3).Children(func() {
				ui.Text(c, "正在加载更早的消息…").FontSize(scaledFont(TypeCaption)).TextColor(ThemeSecondaryText(c)).Unselectable()
			})
		} else {
			btn := ui.ButtonBase(c.Key(item.id+"-btn")).Label("加载更早的消息").Cursor(ui.CursorPointer).Padding(Space1, Space3).Radius(RadiusSM)
			if btn.Hovered() {
				btn.Background(ThemeHover(c))
			}
			if btn.Clicked() {
				s.loadEarlierHistory(tid)
			}
			btn.Children(func() {
				ui.Icon(c, IconChevronDown()).Size(11, 11).TextColor(ThemeSecondaryText(c))
				ui.Text(c, "加载更早的消息").FontSize(scaledFont(TypeCaption)).TextColor(ThemeSecondaryText(c)).Unselectable()
			})
		}
		if loadErr != "" && !st.loading {
			ui.Text(c, loadErr).FontSize(scaledFont(TypeCaption)).TextColor(ThemeSecondaryText(c)).Unselectable()
		}
	})
}
