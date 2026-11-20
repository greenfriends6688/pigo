package remote

import (
	"context"
	"fmt"
	"testing"

	"pigo/internal/remote/wire"
)

// makePagerThread 建一个带 n 条消息的会话（不挂 store，纯内存），返回 backend
// 与会话 ID。消息 ID 依次为 m0…m(n-1)。
func makePagerThread(t *testing.T, n int) (*MemoryBackend, string) {
	t.Helper()
	b := NewMemoryBackend(NewStreamHub(StreamHubOptions{}))
	ctx := context.Background()
	proj, err := b.AddProjectPath(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.createThread(ctx, wire.ThreadCreateParams{ProjectID: proj.ID}, false, threadInit{})
	if err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	td := b.threads[res.ThreadID]
	for i := 0; i < n; i++ {
		td.messages = append(td.messages, wire.ThreadMessage{
			ID:        fmt.Sprintf("m%d", i),
			Role:      "user",
			Text:      fmt.Sprintf("消息 %d", i),
			TurnIndex: i + 1,
		})
	}
	b.mu.Unlock()
	return b, res.ThreadID
}

// TestHistoryTailPage 验证尾读页：只返回末尾 limit 条（时间正序），hasMore 与
// 游标齐全。
func TestHistoryTailPage(t *testing.T) {
	b, threadID := makePagerThread(t, 10)
	page, err := b.HistoryTailPage(context.Background(), threadID, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 4 {
		t.Fatalf("messages = %d, want 4", len(page.Messages))
	}
	if page.Messages[0].ID != "m6" || page.Messages[3].ID != "m9" {
		t.Fatalf("tail bounds = %s..%s, want m6..m9", page.Messages[0].ID, page.Messages[3].ID)
	}
	if !page.HasMore || page.NextCursor == nil {
		t.Fatalf("page = %+v, want hasMore with cursor", page)
	}
}

// TestHistoryBeforePage 验证锚点翻页：锚点之前的一页、不含锚点、翻到头为空页。
func TestHistoryBeforePage(t *testing.T) {
	b, threadID := makePagerThread(t, 10)
	ctx := context.Background()

	// 锚点 = 最后一条 m9：返回它之前的 4 条 m5..m8，锚点自身不出现。
	page, err := b.HistoryBeforePage(ctx, threadID, "m9", 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 4 || page.Messages[0].ID != "m5" || page.Messages[3].ID != "m8" {
		t.Fatalf("page bounds = %+v, want m5..m8", page.Messages)
	}
	if !page.HasMore || page.NextCursor == nil {
		t.Fatalf("page = %+v, want hasMore", page)
	}

	// 锚点 = 第一条 m0：没有更早历史，空页。
	page, err = b.HistoryBeforePage(ctx, threadID, "m0", 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 0 || page.HasMore {
		t.Fatalf("first-anchor page = %+v, want empty", page)
	}

	// 锚点不存在：空页且不报错（调用方按「没有更早历史」处理）。
	page, err = b.HistoryBeforePage(ctx, threadID, "gone", 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 0 || page.HasMore {
		t.Fatalf("missing-anchor page = %+v, want empty", page)
	}

	// 未知会话报错。
	if _, err := b.HistoryBeforePage(ctx, "no-such", "m0", 4); err == nil {
		t.Fatal("unknown thread should error")
	}
}
