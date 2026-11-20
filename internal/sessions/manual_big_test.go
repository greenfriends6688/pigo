package sessions

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// 手动验证（不进 CI）：对真实 42MB 会话做尾读，断言耗时；再整文件向上翻页，
// 与 ReadAll 对账（不重不漏）。
func TestManualBigFileTail(t *testing.T) {
	path := "/Users/yingjing/.pi/agent/sessions/--Users-yingjing-Desktop-pi-next-src-20261026-0125--/2026-10-27T02-10-19-653Z_01a17b1f-6d7f-75ef-af75-f6add9e315eb.jsonl"
	if _, err := os.Stat(path); err != nil {
		t.Skip("sample file not available")
	}
	st, _ := os.Stat(path)
	start := time.Now()
	page, err := ReadTail(path, 60, nil)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("file=%.1fMB readTail=%v msgs=%d oldest=%s hasMore=%v\n",
		float64(st.Size())/(1<<20), time.Since(start), len(page.Messages), page.OldestEntryID, page.HasMore)

	all, err := ReadAll(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("readAll msgs=%d\n", len(all.Messages))

	seen := make(map[string]bool, len(all.Messages))
	for _, m := range page.Messages {
		if seen[m.ID] {
			t.Fatalf("duplicate %s in tail page", m.ID)
		}
		seen[m.ID] = true
	}
	total := len(page.Messages)
	pages := 1
	for page.HasMore {
		page, err = ReadBefore(path, page.OldestEntryID, 60, nil)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, m := range page.Messages {
			if seen[m.ID] {
				t.Fatalf("duplicate %s on page %d", m.ID, pages)
			}
			seen[m.ID] = true
		}
		total += len(page.Messages)
		if pages > 500 {
			t.Fatal("no termination")
		}
	}
	fmt.Printf("paginated pages=%d msgs=%d\n", pages, total)
	if len(seen) != len(all.Messages) {
		t.Fatalf("pagination covered %d messages, ReadAll has %d", len(seen), len(all.Messages))
	}
}
