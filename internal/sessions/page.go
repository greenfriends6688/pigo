package sessions

import (
	"io"
	"os"
)

// 本文件实现有界尾读：打开一个几十 MB 的 pi 会话只读文件末尾的一小块，不整文件
// 解析。语义对齐 pi-web 的 buildSessionContext（首屏 = 末尾 N 条可见消息，向上翻页
// 以最旧条目 ID 为锚，excludeLeaf 去重）。

// Page 是一次有界读取的结果。
type Page struct {
	// Messages 是时间正序（旧 → 新）的展示消息，已按结构化块展开。
	Messages []Message
	// OldestEntryID 是本页最旧条目的 ID：向上翻页时作为 ReadBefore 的锚点。
	// 注意派生消息（思考/工具）的 ID 与条目 ID 不同，锚点以本字段为准。
	OldestEntryID string
	// HasMore 表示锚点之上是否还有更早的历史。
	HasMore bool
}

// backwardChunk 是倒扫时每次读取的字节数：一次 256 KB 的块足够覆盖绝大多数
// 首屏窗口；更大的会话按需再往前多读几块。
const backwardChunk = 256 << 10

// ReadTail 读取会话末尾最多 maxVisible 条可见消息（user / assistant / compaction
// 计数，见 countsTowardTail）。只从文件尾部按块倒扫，绝不整文件解析；torn 尾行
// （pi 正在并发追加时的半行）会被跳过，坏行只记警告。
func ReadTail(path string, maxVisible int, warnings *[]string) (Page, error) {
	return readPage(path, "", maxVisible, warnings)
}

// ReadBefore 读取锚点条目 beforeID 之前（更早）的最多 maxVisible 条可见消息，
// 语义同 pi-web 分页的 excludeLeaf：锚点条目及其之后的内容不会出现在返回页里。
// 锚点在文件里找不到时（例如文件被重写）返回空页且 HasMore=false，不报错。
func ReadBefore(path string, beforeID string, maxVisible int, warnings *[]string) (Page, error) {
	return readPage(path, beforeID, maxVisible, warnings)
}

// ReadAll 整文件解析并返回整条激活分支的全部展示消息（时间正序）。
// 采用会话（OpenLocalPi）与子代理转录用：一次拿全，不受可见条目数限制；
// 分页场景请用 ReadTail / ReadBefore。
func ReadAll(path string, warnings *[]string) (Page, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Page{}, err
	}
	entries := ParseEntries(data, warnings)
	slice := SliceEntries(entries, "", 0, false)
	page := Page{
		Messages: EntriesToMessages(slice),
		HasMore:  SliceHasMore(slice),
	}
	if len(slice) > 0 {
		page.OldestEntryID = slice[0].ID
	}
	return page, nil
}

// readPage 是 ReadTail / ReadBefore 的公共实现。
func readPage(path, beforeID string, maxVisible int, warnings *[]string) (Page, error) {
	if maxVisible < 1 {
		maxVisible = 1
	}
	f, err := os.Open(path)
	if err != nil {
		return Page{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Page{}, err
	}

	window, anchorFound, err := collectBackwardWindow(f, st.Size(), beforeID, rawWindowCap(maxVisible), warnings)
	if err != nil {
		return Page{}, err
	}
	if beforeID != "" && !anchorFound {
		// 锚点不存在：返回空页，让调用方按「没有更早历史」处理。
		return Page{}, nil
	}

	// ReadTail 从文件最后一个条目起走父链；ReadBefore 把锚点的父条目当叶子
	// （excludeLeaf 语义），锚点本身及其之后的内容不会重复出现在返回页里。
	leafID := ""
	if beforeID != "" {
		var anchor Entry
		for _, e := range window {
			if e.ID == beforeID {
				anchor = e
				break
			}
		}
		if anchor.ID == "" || anchor.ParentID == "" {
			// 锚点是文件里最早的条目：没有更早历史。
			return Page{}, nil
		}
		leafID = anchor.ParentID
	}
	slice := SliceEntries(window, leafID, maxVisible, false)
	page := Page{
		Messages: EntriesToMessages(slice),
		HasMore:  SliceHasMore(slice),
	}
	if len(slice) > 0 {
		page.OldestEntryID = slice[0].ID
	}
	return page, nil
}

// collectBackwardWindow 从文件尾往前按块收集条目（文件顺序）。
//   - beforeID 为空（尾读）：凑满 capEntries 个条目即停；
//   - beforeID 非空（向上翻页）：先找到锚点条目，再继续往前凑满 capEntries 个
//     「比锚点更旧」的条目——页窗口必须覆盖锚点父链往前的一段，否则父链出窗，
//     切片会空。found 为真表示锚点已落在窗口里。
//
// 跨块整行的处理：行首（较旧的一段）累积在 carry 里，读到行尾的 '\n' 后拼成
// 完整行解析，因此任何一行都只会被解析一次；单行超过块大小时 carry 会随之
// 增长（pi 的 image 块一行可到几 MB，可接受）。torn 尾行（pi 正在并发追加）
// 直接丢弃。
func collectBackwardWindow(f *os.File, size int64, beforeID string, capEntries int, warnings *[]string) ([]Entry, bool, error) {
	window := make([]Entry, 0, capEntries)
	found := beforeID == ""
	anchorIdx := -1  // 锚点在 window 里的下标；-1 表示还没找到
	var carry []byte // 尚未读到行尾的行首字节（比当前已解析内容更旧）
	off := size
	for {
		start := off - backwardChunk
		if start < 0 {
			start = 0
		}
		raw := make([]byte, off-start)
		if _, err := f.ReadAt(raw, start); err != nil && err != io.EOF {
			return nil, false, err
		}
		// 文件尾可能是正在写入的 torn 行：去掉最后一段不完整的行。
		if off == size && len(raw) > 0 && raw[len(raw)-1] != '\n' {
			if i := lastIndexByte(raw, '\n'); i >= 0 {
				raw = raw[:i+1]
			} else {
				raw = nil
			}
		}
		// combined 按文件顺序排列：raw（较旧的本块字节）在前，carry（上一轮留下
		// 的、属于更旧行的尾部续段）在后——carry 的最后一个字节正好接上本块的
		// 起始边界，行尾的 '\n' 已在 carry 里。
		combined := make([]byte, 0, len(carry)+len(raw))
		combined = append(combined, raw...)
		combined = append(combined, carry...)
		entries := make([]Entry, 0, 64)
		if firstNL := firstIndexByte(combined, '\n'); firstNL >= 0 {
			// firstNL 之后（直到 combined 末尾，含 carry 续段的行尾 '\n'）全部是
			// 完整行；firstNL 之前是跨到更旧块的行首，连同行尾 '\n' 一起留给下一块。
			for _, line := range splitLines(combined[firstNL+1:]) {
				if e, ok := ParseEntry(line); ok {
					entries = append(entries, e)
				} else if len(line) > 0 {
					addWarning(warnings, "skip malformed line")
				}
			}
			carry = append(carry[:0], combined[:firstNL+1]...)
		} else {
			// 整块都在一行里：继续累积，等更旧的块补上行首。
			carry = combined
		}
		// 本块的条目整体在已收集条目之前：前插，并维护锚点下标。
		if anchorIdx >= 0 {
			anchorIdx += len(entries)
		}
		window = append(entries, window...)
		if anchorIdx < 0 && beforeID != "" {
			for i, e := range window {
				if e.ID == beforeID {
					anchorIdx = i
					found = true
					break
				}
			}
		}
		if start == 0 {
			// 到文件头：carry 里剩的就是第一行（文件以行首开始，天然完整）。
			if len(carry) > 0 {
				if e, ok := ParseEntry(carry); ok {
					if anchorIdx >= 0 {
						anchorIdx++
					}
					window = append(window, e)
				}
				carry = nil
			}
			break
		}
		// 足量即停：尾读看窗口总数；翻页看「比锚点更旧」的条目数
		// （anchorIdx 就是锚点之前的条目个数）。
		if beforeID == "" {
			if len(window) >= capEntries {
				break
			}
		} else if found && anchorIdx >= capEntries {
			break
		}
		off = start
	}
	return window, found, nil
}

// splitLines 把以 '\n' 结尾的缓冲切成不含行结束符的行。
func splitLines(buf []byte) [][]byte {
	var lines [][]byte
	start := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] == '\n' {
			lines = append(lines, buf[start:i])
			start = i + 1
		}
	}
	if start < len(buf) {
		lines = append(lines, buf[start:])
	}
	return lines
}

// firstIndexByte / lastIndexByte 返回 c 在 b 中首次/最后一次出现的下标，没有时返回 -1。
func firstIndexByte(b []byte, c byte) int {
	for i := 0; i < len(b); i++ {
		if b[i] == c {
			return i
		}
	}
	return -1
}

// lastIndexByte 返回 c 在 b 中最后一次出现的下标，没有时返回 -1。
func lastIndexByte(b []byte, c byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] == c {
			return i
		}
	}
	return -1
}
