package pigoui

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// 当前会话工作目录的轻量文件名 + 文本索引。
// 索引只在后台 goroutine 里建立，支持 context 取消；渲染路径只读缓存快照，
// 不做文件系统 IO，也不逐帧重算。

const (
	// token-exempt: 以下是索引规模上限，不是界面设计尺寸。
	fileIndexMaxFiles        = 20000
	fileIndexScanCap         = 80000
	fileIndexMaxFileBytes    = int64(2) << 20
	fileIndexMaxLinesPerFile = 600
	fileIndexMaxIndexedLines = 240000
	fileIndexLineMaxRunes    = 240
	fileIndexHitLimit        = 40
	fileIndexSearchMinRunes  = 2
)

var fileIndexSkipDirs = map[string]bool{
	".git": true, ".svn": true, ".hg": true, "node_modules": true,
	"vendor": true, "dist": true, "build": true, "target": true,
	".cache": true, "pods": true, ".next": true, ".idea": true,
}

var fileIndexSkipExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".pdf": true, ".zip": true, ".gz": true, ".tar": true, ".7z": true,
	".woff": true, ".woff2": true, ".ttf": true, ".eot": true, ".ico": true,
	".mp3": true, ".mp4": true, ".mov": true, ".avi": true,
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".a": true,
	".o": true, ".class": true, ".jar": true, ".pyc": true,
	".db": true, ".sqlite": true, ".bin": true, ".dat": true,
}

// fileIndexLine 是一条可搜索的文本行：num 为 1 起行号，lower 用于匹配，snippet 用于展示。
type fileIndexLine struct {
	num     int
	lower   string
	snippet string
}

// fileIndexFile 是一个已索引的文本文件。
type fileIndexFile struct {
	path      string // 相对工作目录，统一用 / 分隔
	abs       string // 绝对路径，点击结果时打开用
	lowerPath string // 小写的相对路径，文件名搜索用
	lines     []fileIndexLine
}

// fileIndex 是一次建好的只读快照，发布后不再修改。
type fileIndex struct {
	root      string
	files     []fileIndexFile
	truncated bool // 文件数超限或内容预算耗尽，仍有内容未纳入索引
}

// fileIndexHit 是一条搜索命中。
type fileIndexHit struct {
	path    string
	abs     string
	line    int
	snippet string
	byName  bool
}

func fileIndexSkipFile(name string) bool {
	switch strings.ToLower(name) {
	case ".ds_store", "thumbs.db":
		return true
	}
	return fileIndexSkipExts[strings.ToLower(filepath.Ext(name))]
}

// fileIndexTruncate 按 rune 截断长行，避免索引把超长单行整条留在内存里。
func fileIndexTruncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// indexFileContent 索引单个文件的文本内容；含 NUL 视为二进制直接跳过。
// 行号预算由所有 worker 共享，防止超大项目把内存吃满。
func indexFileContent(ctx context.Context, root, abs string, budget *atomic.Int64) (fileIndexFile, bool) {
	if ctx.Err() != nil {
		return fileIndexFile{}, false
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return fileIndexFile{}, false
	}
	path := filepath.ToSlash(rel)

	f, err := os.Open(abs)
	if err != nil {
		return fileIndexFile{}, false
	}
	defer f.Close()

	entry := fileIndexFile{path: path, abs: abs, lowerPath: strings.ToLower(path)}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 256*1024)
	lineNo := 0
	for len(entry.lines) < fileIndexMaxLinesPerFile && scanner.Scan() {
		if ctx.Err() != nil {
			return fileIndexFile{}, false
		}
		lineNo++
		raw := scanner.Bytes()
		if bytes.IndexByte(raw, 0) >= 0 {
			// 二进制文件（图片、归档、编译产物）不作为文本索引。
			return fileIndexFile{}, false
		}
		text := strings.TrimSpace(string(raw))
		if text == "" {
			continue
		}
		if budget.Load() <= 0 {
			break
		}
		budget.Add(-1)
		snippet := fileIndexTruncate(text, fileIndexLineMaxRunes)
		entry.lines = append(entry.lines, fileIndexLine{
			num:     lineNo,
			lower:   strings.ToLower(snippet),
			snippet: snippet,
		})
	}
	return entry, true
}

// buildFileIndex 遍历根目录并用有限个 worker 解析内容。
// 文件数超限时按修改时间保留最近的 fileIndexMaxFiles 个，并设置 truncated 供界面提示。
func buildFileIndex(ctx context.Context, root string) (*fileIndex, error) {
	root = filepath.Clean(root)
	info, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("无法读取项目目录：%v", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("项目路径不是目录：%s", root)
	}

	type candidate struct {
		path string
		mod  int64
	}
	cands := make([]candidate, 0, 4096)
	truncated := false
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			// 单个目录读不到就跳过，不让整次索引失败。
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if path != root && fileIndexSkipDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return nil
		}
		if fileIndexSkipFile(d.Name()) {
			return nil
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > fileIndexMaxFileBytes {
			return nil
		}
		if len(cands) >= fileIndexScanCap {
			truncated = true
			return filepath.SkipAll
		}
		cands = append(cands, candidate{path: path, mod: fi.ModTime().UnixNano()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(cands) > fileIndexMaxFiles {
		truncated = true
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].mod != cands[j].mod {
				return cands[i].mod > cands[j].mod
			}
			return cands[i].path < cands[j].path
		})
		cands = cands[:fileIndexMaxFiles]
	}
	// 固定路径顺序，保证同样的查询每次给出同样的结果。
	sort.Slice(cands, func(i, j int) bool { return cands[i].path < cands[j].path })

	jobs := make(chan string)
	results := make(chan fileIndexFile, 64)
	var budget atomic.Int64
	budget.Store(fileIndexMaxIndexedLines)
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 2 {
		workers = 2
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for abs := range jobs {
				if ctx.Err() != nil {
					return
				}
				if entry, ok := indexFileContent(ctx, root, abs, &budget); ok {
					results <- entry
				}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, c := range cands {
			select {
			case jobs <- c.path:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	files := make([]fileIndexFile, 0, len(cands))
	for entry := range results {
		files = append(files, entry)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if budget.Load() <= 0 {
		truncated = true
	}
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })
	return &fileIndex{root: root, files: files, truncated: truncated}, nil
}

// search 在已建好的快照里查文件名与文本内容：文件名命中排在文本命中之前。
// 纯内存操作，不访问文件系统；结果最多 limit 条。
func (idx *fileIndex) search(query string, limit int) []fileIndexHit {
	q := strings.ToLower(strings.TrimSpace(query))
	if idx == nil || q == "" || limit <= 0 {
		return nil
	}
	var byName, byText []fileIndexHit
	for _, f := range idx.files {
		if strings.Contains(f.lowerPath, q) {
			byName = append(byName, fileIndexHit{path: f.path, abs: f.abs, snippet: f.path, byName: true})
		}
		for _, ln := range f.lines {
			if strings.Contains(ln.lower, q) {
				byText = append(byText, fileIndexHit{path: f.path, abs: f.abs, line: ln.num, snippet: ln.snippet})
				if len(byText) >= limit {
					break
				}
			}
		}
		if len(byName) >= limit && len(byText) >= limit {
			break
		}
	}
	hits := make([]fileIndexHit, 0, limit)
	for _, h := range byName {
		if len(hits) >= limit {
			break
		}
		hits = append(hits, h)
	}
	for _, h := range byText {
		if len(hits) >= limit {
			break
		}
		hits = append(hits, h)
	}
	return hits
}

// ---------- 每个会话一份的索引缓存 ----------

// fileIndexState 维护单个会话的索引状态。rev 是关键缓存键：
// 会话工作目录不变且已 ready 时直接复用，不重复建索引。
type fileIndexState struct {
	mu     sync.Mutex
	rev    string
	status string // idle / building / ready / error
	err    string
	idx    *fileIndex
	cancel context.CancelFunc
	seq    uint64 // 代次：取消或被新请求取代的旧结果一律丢弃
}

var (
	fileIndexMu     sync.Mutex
	fileIndexStates = make(map[*chatState]*fileIndexState)
)

func getFileIndexState(s *chatState) *fileIndexState {
	fileIndexMu.Lock()
	defer fileIndexMu.Unlock()
	st := fileIndexStates[s]
	if st == nil {
		st = &fileIndexState{status: "idle"}
		fileIndexStates[s] = st
	}
	return st
}

// fileIndexSnapshot 是渲染路径唯一能拿到的索引信息。
type fileIndexSnapshot struct {
	status    string
	err       string
	fileCount int
	truncated bool
}

func fileIndexSnapshotFor(s *chatState) fileIndexSnapshot {
	st := getFileIndexState(s)
	st.mu.Lock()
	defer st.mu.Unlock()
	snap := fileIndexSnapshot{status: st.status, err: st.err}
	if st.idx != nil {
		snap.fileCount = len(st.idx.files)
		snap.truncated = st.idx.truncated
	}
	return snap
}

// ensureFileIndex 在需要时启动后台建索引。同一工作目录且已有结果时立即返回；
// 换目录、重试或首次打开才会重建，旧任务先取消。
func ensureFileIndex(s *chatState) {
	if s == nil {
		return
	}
	_, root := getSelectedThreadWorkDir(s)
	root = strings.TrimSpace(root)
	if root == "" {
		st := getFileIndexState(s)
		st.mu.Lock()
		st.status = "error"
		st.err = "当前会话没有工作目录，无法建立文件索引"
		st.idx = nil
		st.mu.Unlock()
		s.invalidate()
		return
	}

	st := getFileIndexState(s)
	st.mu.Lock()
	if st.rev == root && (st.status == "building" || st.status == "ready") {
		st.mu.Unlock()
		return
	}
	if st.cancel != nil {
		st.cancel()
	}
	seq := st.seq + 1
	st.seq = seq
	st.rev = root
	st.status = "building"
	st.err = ""
	st.idx = nil
	ctx, cancel := context.WithCancel(context.Background())
	st.cancel = cancel
	st.mu.Unlock()

	// 旧工作目录的结果必须作废，由 UI 线程清空面板状态。
	s.updateWorkspace(func() { clearFilePaletteHits(s) })

	go func() {
		defer cancel()
		idx, err := buildFileIndex(ctx, root)
		st.mu.Lock()
		if st.seq != seq {
			st.mu.Unlock()
			return
		}
		st.cancel = nil
		if err != nil {
			st.status = "error"
			st.err = "建立索引失败：" + err.Error()
			st.idx = nil
		} else {
			st.status = "ready"
			st.err = ""
			st.idx = idx
		}
		st.mu.Unlock()
		// 索引到位后查询串没变也要刷新一次面板缓存。
		s.updateWorkspace(func() {
			if p := getPaletteState(s); p != nil {
				p.cacheValid = false
			}
		})
	}()
}

// cancelFileIndexBuild 取消尚在进行的索引任务；已建好的快照保留供下次直接使用。
func cancelFileIndexBuild(s *chatState) {
	if s == nil {
		return
	}
	st := getFileIndexState(s)
	st.mu.Lock()
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
		st.seq++
	}
	if st.status == "building" {
		st.status = "idle"
	}
	st.mu.Unlock()
}
