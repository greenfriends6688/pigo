package pigoui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	// filePDFThumbSize 是 qlmanage 生成首页缩略图的边长；2x 屏幕上也够清晰。
	filePDFThumbSize = "1400" // token-exempt: 子进程参数，不是设计值
	// filePDFThumbTimeout 限制一次缩略图生成，避免 qlmanage 卡住时 goroutine 常驻。
	filePDFThumbTimeout = 15 * time.Second
)

// errPreviewNotLocal 表示文件不在本机，系统预览与解析都拿不到本地副本。
var errPreviewNotLocal = errors.New("文件不在本机")

// isPDFPreviewPath 判断路径是否走 PDF 首页预览。
func isPDFPreviewPath(relPath string) bool {
	return strings.EqualFold(path.Ext(relPath), ".pdf")
}

// filePDFThumbEntry 是一个 PDF 首页缩略图的异步生成状态。
// 渲染线程只读，写入都在结果回到主线程后发生。
type filePDFThumbEntry struct {
	mu        sync.Mutex
	started   bool
	loading   bool
	bmp       *ui.Bitmap
	err       error
	localPath string
}

// filePDFThumbs 按「会话 + 相对路径」缓存缩略图，避免每帧重新起 qlmanage。
var filePDFThumbs sync.Map // key → *filePDFThumbEntry

// filePDFThumbnail 返回缩略图状态；首次调用时在后台启动生成，结果回主线程后重绘。
func filePDFThumbnail(s *chatState, relPath string) *filePDFThumbEntry {
	key := fileManagerThreadID(s) + "\x00" + relPath
	v, _ := filePDFThumbs.LoadOrStore(key, &filePDFThumbEntry{loading: true})
	entry := v.(*filePDFThumbEntry)
	entry.mu.Lock()
	if entry.started {
		entry.mu.Unlock()
		return entry
	}
	entry.started = true
	entry.localPath = fileManagerWorkspacePath(s, fileManagerThreadID(s), relPath)
	localPath := entry.localPath
	entry.mu.Unlock()

	go func() {
		bmp, err := generatePDFThumbnail(localPath)
		mygo.RunOnMain(func() {
			entry.mu.Lock()
			entry.bmp, entry.err, entry.loading = bmp, err, false
			entry.mu.Unlock()
			s.invalidate()
		})
	}()
	return entry
}

// generatePDFThumbnail 用系统 Quick Look 生成首页 PNG 并解码；临时目录用完即删。
// 该函数只允许在 goroutine 里调用，不得在渲染路径执行。
func generatePDFThumbnail(localPath string) (*ui.Bitmap, error) {
	if localPath == "" {
		return nil, errPreviewNotLocal
	}
	info, err := os.Stat(localPath)
	if err != nil {
		return nil, errPreviewNotLocal
	}
	if info.IsDir() {
		return nil, errPreviewNotLocal
	}
	dir, err := os.MkdirTemp("", "pigo-pdf-thumb-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	ctx, cancel := context.WithTimeout(context.Background(), filePDFThumbTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "qlmanage", "-t", "-s", filePDFThumbSize, "-o", dir, localPath)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		if ctx.Err() != nil {
			return nil, errors.New("生成预览超时")
		}
		return nil, fmt.Errorf("生成预览失败：%s", strings.TrimSpace(string(out)))
	}

	thumb := firstPNGInDir(dir)
	if thumb == "" {
		return nil, errors.New("系统未返回缩略图")
	}
	data, err := os.ReadFile(thumb)
	if err != nil {
		return nil, err
	}
	bmp, err := ui.DecodeBitmap(data)
	if err != nil || bmp == nil {
		return nil, errors.New("缩略图解码失败")
	}
	return bmp, nil
}

// firstPNGInDir 返回目录里的第一个 PNG；qlmanage 的输出名随文件名变化，不按名字猜。
func firstPNGInDir(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".png") {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// renderFileManagerPDFPreview 渲染 PDF 一栏：生成中显示提示，成功后复用位图预览，
// 失败时给出说明与「用系统预览打开」按钮。
func renderFileManagerPDFPreview(c *ui.Context, s *chatState, tab fileManagerTabSnapshot, keyPrefix string) {
	entry := filePDFThumbnail(s, tab.path)
	entry.mu.Lock()
	loading, bmp, err, localPath := entry.loading, entry.bmp, entry.err, entry.localPath
	entry.mu.Unlock()

	switch {
	case loading:
		ui.Text(c.Key(keyPrefix+"file-manager-pdf-loading"), "正在生成预览…").
			FontSize(uiFont(TypeFootnote)).
			TextColor(ThemeSecondaryText(c)).
			Margin(ui.Auto)
	case bmp != nil:
		renderFileManagerBitmapPreview(c, keyPrefix+"file-manager-pdf", bmp)
	case err != nil && errors.Is(err, errPreviewNotLocal):
		renderFileManagerNativeFallback(c, keyPrefix+"file-manager-pdf-fallback", "仅本机文件可预览", "", "")
	default:
		renderFileManagerNativeFallback(c, keyPrefix+"file-manager-pdf-fallback", "无法生成预览", "用系统预览打开", localPath)
	}
}

// renderFileManagerNativeFallback 渲染「说明 + 用系统程序打开」的失败态；
// openPath 为空时只显示说明（远程工作区在本机打不开）。
func renderFileManagerNativeFallback(c *ui.Context, key, title, buttonLabel, openPath string) {
	ui.Column(c.Key(key)).
		Center().
		Gap(Space3).
		Margin(ui.Auto).
		Children(func() {
			ui.Text(c, title).
				FontSize(uiFont(TypeBody)).
				TextColor(ThemeSecondaryText(c))
			if openPath == "" || buttonLabel == "" {
				return
			}
			Button(c, ButtonOpts{
				Key:     key + "-open",
				Text:    buttonLabel,
				Label:   buttonLabel,
				Variant: ButtonSecondary,
				OnClick: func() { _ = mygo.Shell.OpenPath(openPath) },
			})
		})
}
