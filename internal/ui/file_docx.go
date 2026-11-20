package pigoui

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	// fileDOCXMaxBytes 是正文 XML 的读取上限：超过后只解析前 2 MB 并提示截断。
	fileDOCXMaxBytes int64 = 2 << 20
	// fileDOCXMaxParagraphs 限制一屏渲染的段落数，避免超长文档一次建出上万个元素。
	fileDOCXMaxParagraphs = 1000
	// fileDOCXReadTimeout 限制一次 unzip 调用。
	fileDOCXReadTimeout = 20 * time.Second
)

// isDOCXPreviewPath 判断路径是否走 DOCX 正文预览。
func isDOCXPreviewPath(relPath string) bool {
	return strings.EqualFold(path.Ext(relPath), ".docx")
}

// fileDOCXEntry 是一个 DOCX 正文的异步解析状态。
type fileDOCXEntry struct {
	mu        sync.Mutex
	started   bool
	loading   bool
	text      string
	truncated bool
	err       error
	localPath string
}

// fileDOCXTexts 按「会话 + 相对路径」缓存解析结果，避免每帧重跑 unzip。
var fileDOCXTexts sync.Map // key → *fileDOCXEntry

// fileDOCXText 返回正文解析状态；首次调用时在后台启动解析，结果回主线程后重绘。
func fileDOCXText(s *chatState, relPath string) *fileDOCXEntry {
	key := fileManagerThreadID(s) + "\x00" + relPath
	v, _ := fileDOCXTexts.LoadOrStore(key, &fileDOCXEntry{loading: true})
	entry := v.(*fileDOCXEntry)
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
		text, truncated, err := extractDOCXText(localPath)
		mygo.RunOnMain(func() {
			entry.mu.Lock()
			entry.text, entry.truncated, entry.err, entry.loading = text, truncated, err, false
			entry.mu.Unlock()
			s.invalidate()
		})
	}()
	return entry
}

// extractDOCXText 用 unzip 读出 word/document.xml 并解析成纯文本；只允许在 goroutine 里调用。
func extractDOCXText(localPath string) (string, bool, error) {
	if localPath == "" {
		return "", false, errPreviewNotLocal
	}
	if info, err := os.Stat(localPath); err != nil || info.IsDir() {
		return "", false, errPreviewNotLocal
	}

	ctx, cancel := context.WithTimeout(context.Background(), fileDOCXReadTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "unzip", "-p", localPath, "word/document.xml")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", false, err
	}

	// 只读到上限多一个字节：刚好能判断是否还有剩余内容，又不会被超大文档拖住。
	data, readErr := io.ReadAll(io.LimitReader(stdout, fileDOCXMaxBytes+1))
	truncated := int64(len(data)) > fileDOCXMaxBytes
	if truncated {
		data = data[:fileDOCXMaxBytes]
		// 停止读取后 unzip 会卡在写管道，主动结束它再 Wait。
		cancel()
	}
	waitErr := cmd.Wait()
	if readErr != nil && !truncated {
		return "", false, readErr
	}
	if len(data) == 0 {
		if ctx.Err() != nil {
			return "", false, errors.New("解析文档超时")
		}
		if waitErr != nil {
			return "", false, fmt.Errorf("解析文档失败：%s", strings.TrimSpace(stderr.String()))
		}
		return "", false, errors.New("文档中没有正文")
	}

	text, err := docxXMLText(data)
	if err != nil {
		return "", truncated, err
	}
	// 去掉行首尾的空行，段落之间的空行由渲染层控制间距。
	return strings.Trim(text, "\n"), truncated, nil
}

// docxXMLText 流式取出 <w:t> 里的文字：段落换行、制表与换行元素保留为对应字符。
// 截断导致的 XML 不完整按「已读到的内容」处理，不回报错。
func docxXMLText(data []byte) (string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	decoder.Strict = false
	var b strings.Builder
	inText := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if b.Len() > 0 {
				break
			}
			return "", err
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText++
			case "p":
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
			case "tab":
				b.WriteByte('\t')
			case "br", "cr":
				b.WriteByte('\n')
			}
		case xml.EndElement:
			if t.Name.Local == "t" && inText > 0 {
				inText--
			}
		case xml.CharData:
			if inText > 0 {
				b.Write(t)
			}
		}
	}
	return b.String(), nil
}

// renderFileManagerDOCXPreview 渲染 DOCX 正文：解析中显示提示，成功后按段落显示纯文本，
// 失败时给出说明与「用系统程序打开」按钮。
func renderFileManagerDOCXPreview(c *ui.Context, s *chatState, tab fileManagerTabSnapshot, keyPrefix string) {
	entry := fileDOCXText(s, tab.path)
	entry.mu.Lock()
	loading, text, truncated, err, localPath := entry.loading, entry.text, entry.truncated, entry.err, entry.localPath
	entry.mu.Unlock()

	switch {
	case loading:
		ui.Text(c.Key(keyPrefix+"file-manager-docx-loading"), "正在解析文档…").
			FontSize(uiFont(TypeFootnote)).
			TextColor(ThemeSecondaryText(c)).
			Margin(ui.Auto)
	case err != nil && errors.Is(err, errPreviewNotLocal):
		renderFileManagerNativeFallback(c, keyPrefix+"file-manager-docx-fallback", "仅本机文件可预览", "", "")
	case err != nil:
		renderFileManagerNativeFallback(c, keyPrefix+"file-manager-docx-fallback", "无法解析文档", "用系统程序打开", localPath)
	case strings.TrimSpace(text) == "":
		ui.Text(c.Key(keyPrefix+"file-manager-docx-empty"), "文档中没有可显示的文本").
			FontSize(uiFont(TypeFootnote)).
			TextColor(ThemeSecondaryText(c)).
			Margin(ui.Auto)
	default:
		renderFileManagerDOCXBody(c, keyPrefix+"file-manager-docx", text, truncated)
	}
}

// renderFileManagerDOCXBody 按段落渲染正文；段落过多时只显示前 fileDOCXMaxParagraphs 段。
func renderFileManagerDOCXBody(c *ui.Context, key, text string, truncated bool) {
	paragraphs := strings.Split(text, "\n")
	limit := min(len(paragraphs), fileDOCXMaxParagraphs)
	ui.Column(c.Key(key)).
		FillWidth().
		Gap(Space3).
		Children(func() {
			for _, para := range paragraphs[:limit] {
				if strings.TrimSpace(para) == "" {
					continue
				}
				ui.Text(c, para).
					FillWidth().
					FontSize(uiFont(TypeBody)).
					Wrap().
					TextColor(ThemePrimaryText(c))
			}
			switch {
			case truncated:
				ui.Text(c.Key(key+"-truncated"), "正文超过 2 MB，仅显示前 2 MB").
					FontSize(uiFont(TypeFootnote)).
					TextColor(ThemeWarning(c))
			case limit < len(paragraphs):
				ui.Text(c.Key(key+"-limited"), fmt.Sprintf("文档较长，仅显示前 %d 段", limit)).
					FontSize(uiFont(TypeFootnote)).
					TextColor(ThemeWarning(c))
			}
		})
}
