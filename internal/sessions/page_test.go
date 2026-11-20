package sessions

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSessionFile 生成一个 pi 会话 JSONL：header + n 个回合，每回合一条用户
// 消息、一条 assistant（thinking + toolCall + text）、一条 toolResult。
func writeSessionFile(t *testing.T, n int) string {
	t.Helper()
	var b strings.Builder
	fmt.Fprintf(&b, "{\"type\":\"session\",\"version\":3,\"id\":\"sess-1\",\"timestamp\":\"2026-01-01T00:00:00.000Z\",\"cwd\":\"/tmp/proj\"}\n")
	prev := ""
	for i := 0; i < n; i++ {
		mk := func(id, parent, typ string, body string) string {
			fmt.Fprintf(&b, "{\"type\":\"%s\",\"id\":\"%s\",\"parentId\":%q,\"timestamp\":\"2026-01-01T00:%02d:00.000Z\",%s}\n", typ, id, parent, i%60, body)
			return id
		}
		u := fmt.Sprintf("u-%04d", i)
		a := fmt.Sprintf("a-%04d", i)
		r := fmt.Sprintf("r-%04d", i)
		_ = mk(u, prev, "message", `"message":{"role":"user","content":"问题 `+fmt.Sprint(i)+`"}`)
		_ = mk(a, u, "message", `"message":{"role":"assistant","content":[{"type":"thinking","thinking":"思考 `+fmt.Sprint(i)+`"},{"type":"toolCall","id":"call-`+fmt.Sprint(i)+`","name":"bash","arguments":{"command":"ls `+fmt.Sprint(i)+`"}},{"type":"text","text":"回答 `+fmt.Sprint(i)+`"}]}`)
		_ = mk(r, a, "message", `"message":{"role":"toolResult","toolCallId":"call-`+fmt.Sprint(i)+`","toolName":"bash","content":"输出 `+fmt.Sprint(i)+`"}`)
		prev = r
	}
	path := filepath.Join(t.TempDir(), "big.jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadTailAndBeforePagination 在 5000 回合的会话上验证尾读与向上翻页：
// 每页 60 条可见消息逐页向前翻，直到翻完，消息总数与文件一致且不重不漏。
func TestReadTailAndBeforePagination(t *testing.T) {
	const turns = 5000
	path := writeSessionFile(t, turns)

	var warnings []string
	page, err := ReadTail(path, 60, &warnings)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("tail read produced warnings: %v", warnings)
	}
	if page.OldestEntryID == "" || !page.HasMore {
		t.Fatalf("page = %+v, want oldest entry id and hasMore", page)
	}

	// 每回合 4 条展示消息：user / thinking / tool(配对结果) / assistant 正文。
	// 60 个可见条目 = 30 回合 = 120 条消息（toolResult 不计入分页预算）。
	seen := make(map[string]bool)
	total := 0
	for _, m := range page.Messages {
		if seen[m.ID] {
			t.Fatalf("duplicate message %s in tail page", m.ID)
		}
		seen[m.ID] = true
		total++
	}
	if len(page.Messages) != 120 {
		t.Fatalf("tail page messages = %d, want 120", len(page.Messages))
	}
	anchor := page.OldestEntryID
	pages := 1
	for page.HasMore {
		page, err = ReadBefore(path, anchor, 60, &warnings)
		if err != nil {
			t.Fatal(err)
		}
		if len(warnings) != 0 {
			t.Fatalf("before read produced warnings: %v", warnings)
		}
		pages++
		if len(page.Messages) == 0 && page.HasMore {
			t.Fatal("empty page claims hasMore")
		}
		for _, m := range page.Messages {
			if seen[m.ID] {
				t.Fatalf("duplicate message %s across pages", m.ID)
			}
			seen[m.ID] = true
			total++
		}
		if page.OldestEntryID == "" && page.HasMore {
			t.Fatal("hasMore without oldest entry id")
		}
		anchor = page.OldestEntryID
		if pages > turns+10 {
			t.Fatal("pagination did not terminate")
		}
	}
	// 5000 回合 × 4 条消息。
	if total != turns*4 {
		t.Fatalf("paginated total = %d, want %d", total, turns*4)
	}
	// 翻到最旧一页时锚点应是第一条用户消息所在条目（header 之后第一条）。
	if seen["u-0000"] == false {
		t.Fatal("first turn missing from pagination")
	}
}

// TestReadTailBoundedRead 用文件布局证明尾读只碰尾部：合法条目只占文件末尾
// >1 个倒扫块（256KB）的空间，且第一个倒扫块内的条目数已满足窗口上限；头部铺
// 3000 行损坏 JSON。若实现整文件解析，坏行会立刻产生警告——断言 warnings 为空
// 即证明头部从未被解析。
func TestReadTailBoundedRead(t *testing.T) {
	var b strings.Builder
	// 头部损坏行：无论实现多贪心，只要碰过就一定留警告。
	for i := 0; i < 3000; i++ {
		b.WriteString("{\"broken\":\n")
	}
	// 合法尾段：190 个回合、每条目 ~720B，共 ~273KB > 256KB（一个倒扫块）。
	// 第一个倒扫块只含合法行，且其中的条目数（256KB / 720B ≈ 364）超过
	// ReadTail(path, 30) 的窗口上限 rawWindowCap(30) = 180，扫完一块即停。
	const turns = 190
	pad := strings.Repeat("正", 240) // ~720B/行的填充正文
	b.WriteString("{\"type\":\"session\",\"id\":\"s\",\"timestamp\":\"2026-01-01T00:00:00Z\",\"cwd\":\"/tmp\"}\n")
	prev := "g-head"
	for i := 0; i < turns; i++ {
		fmt.Fprintf(&b, "{\"type\":\"message\",\"id\":\"u%d\",\"parentId\":%q,\"timestamp\":\"2026-01-01T00:00:01Z\",\"message\":{\"role\":\"user\",\"content\":\"%s %d\"}}\n", i, prev, pad, i)
		fmt.Fprintf(&b, "{\"type\":\"message\",\"id\":\"a%d\",\"parentId\":\"u%d\",\"timestamp\":\"2026-01-01T00:00:02Z\",\"message\":{\"role\":\"assistant\",\"content\":\"%s %d\"}}\n", i, i, pad, i)
		prev = fmt.Sprintf("a%d", i)
	}
	path := filepath.Join(t.TempDir(), "bounded.jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	var warnings []string
	page, err := ReadTail(path, 30, &warnings)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings from unparsed head: %d entries, first: %v", len(warnings), warnings[0])
	}
	if len(page.Messages) != 30 {
		t.Fatalf("messages = %d, want 30", len(page.Messages))
	}
	if page.Messages[0].ID != "u175" || page.Messages[29].ID != "a189" {
		t.Fatalf("unexpected page bounds: first %s last %s", page.Messages[0].ID, page.Messages[29].ID)
	}
	// 最旧条目还挂着父条目（指向更早的内容）：hasMore 为真。
	if !page.HasMore {
		t.Fatal("hasMore should be true while older entries exist")
	}
	if page.OldestEntryID != "u175" {
		t.Fatalf("oldest entry id = %s, want u175", page.OldestEntryID)
	}
}

// TestReadTailTornTail 验证并发追加场景：最后一行被写到一半时不产生消息也不报错。
func TestReadTailTornTail(t *testing.T) {
	var b strings.Builder
	b.WriteString("{\"type\":\"session\",\"id\":\"s\",\"timestamp\":\"2026-01-01T00:00:00Z\",\"cwd\":\"/tmp\"}\n")
	b.WriteString("{\"type\":\"message\",\"id\":\"u1\",\"parentId\":null,\"timestamp\":\"2026-01-01T00:00:01Z\",\"message\":{\"role\":\"user\",\"content\":\"完整的一行\"}}\n")
	b.WriteString("{\"type\":\"message\",\"id\":\"a1\",\"parentId\":\"u1\",\"timestamp\":\"2026-01-01T00:0")
	path := filepath.Join(t.TempDir(), "torn.jsonl")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := ReadTail(path, 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 1 || page.Messages[0].Text != "完整的一行" {
		t.Fatalf("page = %+v", page.Messages)
	}
	if page.HasMore {
		t.Fatal("torn tail must not claim more history")
	}
}

// TestReadBeforeMissingAnchor 锚点不存在时返回空页且不报错。
func TestReadBeforeMissingAnchor(t *testing.T) {
	path := writeSessionFile(t, 5)
	page, err := ReadBefore(path, "no-such-id", 10, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 0 || page.HasMore || page.OldestEntryID != "" {
		t.Fatalf("page = %+v, want empty", page)
	}
}
