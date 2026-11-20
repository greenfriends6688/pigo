package pigoui

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// LocalPiIDPrefix 是本地 pi 会话在侧栏里的 ID 前缀。
// pigo 自己的会话 ID 是 UUID，加前缀后两侧 ID 永不冲突；前缀后面就是 jsonl 路径，
// 点开时据此读消息、采用会话，pi 仍然是 jsonl 的真源。
const LocalPiIDPrefix = "pi-local:"

// LocalPiID 把一个 jsonl 路径包装成不与 pigo 会话冲突的侧栏 ID。
func LocalPiID(path string) string { return LocalPiIDPrefix + path }

// IsLocalPiID 判断侧栏 ID 是否指向本地 pi 历史会话。
func IsLocalPiID(id string) bool { return strings.HasPrefix(id, LocalPiIDPrefix) }

// LocalPiSession 是侧栏展示一条本地 pi 会话所需的全部信息，全部为值类型。
type LocalPiSession struct {
	ID, Path, Title, Preview, Cwd string
	UpdatedAt                     time.Time
}

// LocalPiSource 是把本地 pi 历史接进侧栏所需的最小接口。
// 实现方在后台扫描 jsonl 并只暴露缓存快照；UI 渲染不得直接读磁盘。
type LocalPiSource interface {
	// LocalPiSessions 返回只读快照的副本。
	LocalPiSessions() []LocalPiSession
	// LocalPiMessages 从 jsonl 读消息：现有 Client.History 只认 pigo 的 UUID，
	// 因此需要这个最小接口让本地会话点开后能看到历史。
	LocalPiMessages(path string) ([]Message, error)
	// OpenLocalPi 把已有的 pi 会话采用为 pigo 线程（sessionID 仍是 jsonl 路径），
	// 返回可直接选中的 pigo 线程 ID；以后由 pi 续写同一个 jsonl。
	OpenLocalPi(ctx context.Context, path string) (string, error)
}

// chatState.localPiSource 由 WithLocalPiSource 注入；nil 时侧栏不显示本地 pi 段。

// localPiChangeNotifier 是来源可选实现的接口：快照更新后通知界面失效侧栏缓存。
type localPiChangeNotifier interface {
	AddOnChange(func())
}

// WithLocalPiSource 把本地 pi 会话来源注入到每个聊天窗口。
func WithLocalPiSource(src LocalPiSource) Option {
	return func(s *chatState) {
		s.localPiSource = src
		if notifier, ok := src.(localPiChangeNotifier); ok {
			notifier.AddOnChange(s.invalidate)
		}
	}
}

// localPiThreadsFromSource 把来源快照映射成侧栏可复用的 Thread 行。
// 只做纯值拷贝，不触碰磁盘，可在渲染帧里安全调用。
func localPiThreadsFromSource(src LocalPiSource) []Thread {
	if src == nil {
		return nil
	}
	items := src.LocalPiSessions()
	out := make([]Thread, 0, len(items))
	for _, in := range items {
		out = append(out, Thread{
			ID:                in.ID,
			Title:             in.Title,
			ProjectID:         LocalPiIDPrefix, // 独立 namespace，不与项目 ID 冲突
			LastUserMessageAt: in.UpdatedAt,
			UpdatedAt:         in.UpdatedAt,
		})
	}
	return out
}

// openLocalPiThread 点开本地会话：后台把 jsonl 采用为 pigo 线程（sessionID 仍是 jsonl），
// 然后回到主线程选中它；消息此时由来源从 jsonl 读出并镜像进线程历史。
func (s *chatState) openLocalPiThread(id string) {
	if s.localPiSource == nil || !IsLocalPiID(id) {
		return
	}
	path := strings.TrimPrefix(id, LocalPiIDPrefix)
	s.setToast("正在打开本地 Pi 会话…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		tid, err := s.localPiSource.OpenLocalPi(ctx, path)
		if err != nil {
			s.setToast("打开本地 Pi 会话失败: " + err.Error())
			return
		}
		mygo.RunOnMain(func() { s.selectThread(tid) })
	}()
}

// renderSidebarLocalPiSection 在侧栏末尾单独渲染「本地 Pi 历史」分组。
// 行复用现有会话行渲染逻辑；点击走 openLocalPiThread（采用为 pigo 线程后选中）。
func renderSidebarLocalPiSection(c *ui.Context, s *chatState, snap *sidebarSnapshot, selectedID string) {
	if s.localPiSource == nil || len(snap.localPiThreads) == 0 {
		return
	}
	m := currentSidebarMetrics(c, s)
	headerRow := ui.Row(c.Key("local-pi-section-header")).
		Height(m.rowHeight).
		Padding(0, m.padX).
		Margin(1, ListInset, 1, ListInset).
		Radius(RowCornerRadius).
		Gap(Space1).
		AlignItems(ui.Center)
	headerRow.Children(func() {
		ui.Text(c, "本地 Pi 历史").
			FontSize(sidebarFont(FontSizeThreadTitle)).
			FontWeight(500).
			TextColor(ThemePrimaryText(c)).
			Grow(1).
			SingleLine()
		ui.Text(c, "只读 · 点击后用 pi 继续").
			FontSize(sidebarFont(FontSizeProjectName)).
			TextColor(ThemeSecondaryText(c)).
			SingleLine()
	})
	for _, th := range snap.localPiThreads {
		renderSidebarThreadRow(c, s, sidebarThreadRowOptions{
			projectID: LocalPiIDPrefix,
			thread:    th,
			selected:  th.ID == selectedID,
			rowHeight: m.rowHeight,
			padY:      m.padY,
			padX:      m.padX,
			compact:   m.compact,
			providers: snap.providers,
		})
	}
	ui.Box(c.Key("local-pi-section-gap")).Height(m.projectGap)
}
