package pigoui

import (
	"context"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// fileAudioDurationTimeout 限制一次时长探测，拿不到就留空。
const fileAudioDurationTimeout = 5 * time.Second

// fileAudioExts 是走音频卡片预览的扩展名。
var fileAudioExts = map[string]bool{
	".mp3":  true,
	".wav":  true,
	".m4a":  true,
	".flac": true,
}

// isAudioPreviewPath 判断路径是否走音频卡片预览。
func isAudioPreviewPath(relPath string) bool {
	return fileAudioExts[strings.ToLower(path.Ext(relPath))]
}

// fileAudioEntry 是一个音频文件的时长探测状态；时长拿不到时保持为空。
type fileAudioEntry struct {
	mu        sync.Mutex
	started   bool
	duration  string
	localPath string
}

// fileAudioMeta 按「会话 + 相对路径」缓存音频元信息。
var fileAudioMeta sync.Map // key → *fileAudioEntry

// fileAudioInfo 返回音频元信息；首次调用时在后台探测时长，完成后重绘。
func fileAudioInfo(s *chatState, relPath string) *fileAudioEntry {
	key := fileManagerThreadID(s) + "\x00" + relPath
	v, _ := fileAudioMeta.LoadOrStore(key, &fileAudioEntry{})
	entry := v.(*fileAudioEntry)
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
		duration := probeAudioDuration(localPath)
		mygo.RunOnMain(func() {
			entry.mu.Lock()
			entry.duration = duration
			entry.mu.Unlock()
			s.invalidate()
		})
	}()
	return entry
}

// probeAudioDuration 用 afinfo 读取音频时长，返回 mm:ss；只允许在 goroutine 里调用。
func probeAudioDuration(localPath string) string {
	if localPath == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), fileAudioDurationTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "afinfo", localPath).Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "estimated duration") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "sec"))
		seconds, err := strconv.ParseFloat(raw, 64)
		if err != nil || seconds <= 0 {
			return ""
		}
		return formatAudioDuration(seconds)
	}
	return ""
}

// formatAudioDuration 把秒数格式化成 m:ss，超过一小时用 h:mm:ss。
func formatAudioDuration(seconds float64) string {
	total := int(seconds + 0.5)
	h, m, s := total/3600, total%3600/60, total%60
	if h > 0 {
		return strconv.Itoa(h) + ":" + twoDigits(m) + ":" + twoDigits(s)
	}
	return strconv.Itoa(m) + ":" + twoDigits(s)
}

func twoDigits(v int) string {
	if v < 10 {
		return "0" + strconv.Itoa(v)
	}
	return strconv.Itoa(v)
}

// renderFileManagerAudioPreview 渲染音频卡片：文件名、大小、时长与「用系统播放器打开」。
// 不解码音频，渲染路径不读文件也不起进程。
func renderFileManagerAudioPreview(c *ui.Context, s *chatState, tab fileManagerTabSnapshot, keyPrefix string) {
	entry := fileAudioInfo(s, tab.path)
	entry.mu.Lock()
	duration, localPath := entry.duration, entry.localPath
	entry.mu.Unlock()

	meta := formatFileSize(tab.totalSize)
	if duration != "" {
		if meta != "" {
			meta += " · "
		}
		meta += duration
	}

	ui.Column(c.Key(keyPrefix + "file-manager-audio")).
		Center().
		Gap(Space3).
		Margin(ui.Auto).
		Children(func() {
			ui.Icon(c, IconMusic()).
				Size(IconLG, IconLG).
				TextColor(ThemeSecondaryText(c))
			ui.Text(c, fileManagerTabName(tab.path)).
				FontSize(uiFont(TypeBody)).
				FontWeight(500).
				TextColor(ThemePrimaryText(c)).
				TextAlign(ui.Center)
			if meta != "" {
				ui.Text(c, meta).
					FontSize(uiFont(TypeFootnote)).
					TextColor(ThemeSecondaryText(c))
			}
			if localPath == "" {
				ui.Text(c, "仅本机文件可播放").
					FontSize(uiFont(TypeFootnote)).
					TextColor(ThemeSecondaryText(c))
				return
			}
			Button(c, ButtonOpts{
				Key:     keyPrefix + "file-manager-audio-open",
				Text:    "用系统播放器打开",
				Label:   "用系统播放器打开",
				Variant: ButtonSecondary,
				OnClick: func() { _ = mygo.Shell.OpenPath(localPath) },
			})
		})
}
