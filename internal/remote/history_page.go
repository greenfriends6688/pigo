package remote

// 本文件为 MemoryBackend 补上历史消息的锚点分页能力（HistoryTailPage /
// HistoryBeforePage），供 app.Client 的 HistoryTail / HistoryBefore 断言可选接口
// 后调用。实现复用 threadHistoryLocked 既有的一页语义（游标 = 起始下标，反向翻页），
// 只是新增了「按消息 ID 定位锚点」的一步；现有文件一律不动。

import (
	"context"
	"fmt"
	"strconv"

	"pigo/internal/remote/wire"
)

// HistoryTailPage 返回会话末尾最多 limit 条历史消息（时间正序），并带
// HasMore / NextCursor（下一条更早页的游标）。
func (b *MemoryBackend) HistoryTailPage(ctx context.Context, threadID string, limit int) (wire.HistoryPage, error) {
	if limit <= 0 {
		limit = 50
	}
	return b.ThreadHistory(ctx, wire.HistoryParams{ThreadID: threadID, Limit: &limit})
}

// HistoryBeforePage 返回锚点消息 beforeID 之前（更早）的最多 limit 条历史消息
// （时间正序）。锚点本身不在返回页里（excludeLeaf 语义），向上翻页天然不重复。
// 锚点找不到时返回空页（HasMore=false），调用方按「没有更早历史」处理。
func (b *MemoryBackend) HistoryBeforePage(ctx context.Context, threadID, beforeID string, limit int) (wire.HistoryPage, error) {
	if limit <= 0 {
		limit = 50
	}
	b.mu.Lock()
	td, ok := b.threads[threadID]
	if !ok {
		b.mu.Unlock()
		return wire.HistoryPage{}, &wire.RPCError{
			Code:    wire.ErrCodeResourceNotFound,
			Message: fmt.Sprintf("thread %s not found", threadID),
		}
	}
	if err := b.ensureMessagesLocked(td, threadID); err != nil {
		b.mu.Unlock()
		return wire.HistoryPage{}, err
	}
	// 冷淘汰会话回载后再找锚点；锚点消息被清理（召回/压缩）时按空页处理。
	idx := -1
	b.ensureMessagesLoadedLocked(td)
	for i := range td.messages {
		if td.messages[i].ID == beforeID {
			idx = i
			break
		}
	}
	b.mu.Unlock()

	if idx <= 0 {
		// 锚点是第一条（idx==0）或不存在：都没有更早历史。
		return wire.HistoryPage{ThreadID: threadID, Messages: []wire.ThreadMessage{}}, nil
	}
	// threadHistoryLocked 的游标语义：页 = [cursor-limit, cursor)，正好是
	// 锚点之前的 limit 条。
	cursor := strconv.Itoa(idx)
	return b.ThreadHistory(ctx, wire.HistoryParams{ThreadID: threadID, Cursor: &cursor, Limit: &limit})
}
