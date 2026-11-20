package pigoui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// 命令面板里的项目文件搜索入口。
// 索引由 file_index.go 在后台建立，本文件只把快照里的结果转成候选条目，
// 渲染路径不做文件系统 IO，也不起新的 goroutine。

// openFileSearchPalette 从命令面板的「在项目中搜索文件」入口进入专用搜索模式。
func openFileSearchPalette(s *chatState) {
	p := getPaletteState(s)
	if p == nil {
		return
	}
	p.open = true
	p.query = ""
	p.prevQuery = ""
	p.selected = 0
	p.scrollSelection = true
	p.cachedItems = nil
	p.cachedQuery = ""
	p.cacheValid = false
	clearMessageSearch(p)
	clearFileSearch(s, p)
	p.fileMode = true
	ensureFileIndex(s)
	s.invalidate()
}

// clearFileSearch 退出文件搜索模式时清空结果与在途状态，并取消未完成的索引。
func clearFileSearch(s *chatState, p *paletteState) {
	if p == nil {
		return
	}
	p.fileMode = false
	p.cacheValid = false
	cancelFileIndexBuild(s)
}

// clearFilePaletteHits 只清结果，不动模式；换工作目录或索引重建时由 UI 线程调用。
func clearFilePaletteHits(s *chatState) {
	p := getPaletteState(s)
	if p == nil {
		return
	}
	p.cacheValid = false
}

// paletteFileItems 把当前查询对应的索引命中转成面板条目。
// 索引尚未就绪或失败时也给出一条可读的状态项，避免面板空白。
func paletteFileItems(s *chatState, p *paletteState, query string) []paletteItem {
	if p == nil || !p.fileMode {
		return nil
	}
	q := strings.TrimSpace(query)
	if len([]rune(q)) < fileIndexSearchMinRunes {
		return nil
	}

	snap := fileIndexSnapshotFor(s)
	switch snap.status {
	case "error":
		return []paletteItem{{
			id:    "file-index-error",
			kind:  "file",
			title: "文件索引失败：" + snap.err,
		}}
	case "building", "idle":
		return []paletteItem{{
			id:    "file-index-building",
			kind:  "file",
			title: "正在建立文件索引…",
		}}
	}

	hits := fileIndexSearch(s, q)
	if len(hits) == 0 {
		return nil
	}
	items := make([]paletteItem, 0, len(hits))
	for _, h := range hits {
		hit := h
		title, subtitle := hit.snippet, fmt.Sprintf("%s:%d", hit.path, hit.line)
		if hit.byName {
			title, subtitle = hit.path, ""
		}
		items = append(items, paletteItem{
			id:       "file-" + hit.path + ":" + fmt.Sprint(hit.line),
			kind:     "file",
			title:    title,
			subtitle: subtitle,
			run: func(cs *chatState) {
				// 工作区内的文件在右侧文件面板打开并跳到命中行；其余走系统默认程序。
				openLocalFilePreview(cs, hit.abs, hit.line, hit.line)
			},
		})
	}
	return items
}

// fileIndexSearch 只读索引快照，查询串变化时才由面板缓存触发一次。
func fileIndexSearch(s *chatState, query string) []fileIndexHit {
	st := getFileIndexState(s)
	st.mu.Lock()
	idx := st.idx
	st.mu.Unlock()
	return idx.search(query, fileIndexHitLimit)
}

// fileIndexBuilding 供空状态文案判断：索引还在建立时不要显示「没有匹配项」。
func fileIndexBuilding(s *chatState) bool {
	return fileIndexSnapshotFor(s).status == "building"
}

// renderFileIndexStatus 在面板页脚显示索引进度与文件数，静止时只是读快照。
func renderFileIndexStatus(c *ui.Context, s *chatState) {
	snap := fileIndexSnapshotFor(s)
	text := "输入至少 2 个字搜索"
	color := ThemeSecondaryText(c)
	switch snap.status {
	case "building":
		text = "建立索引中…"
	case "error":
		text = "索引失败：" + snap.err
		color = ThemeDanger(c)
	case "ready":
		text = fmt.Sprintf("已索引 %d 个文件", snap.fileCount)
		if snap.truncated {
			text += "（项目过大，只索引了最近的文件）"
		}
	}
	ui.Text(c, text).
		FontSize(uiFont(TypeCaption)).
		TextColor(color).
		SingleLine().
		MinWidth(0).
		Shrink(1).
		Ellipsis("…")
}
