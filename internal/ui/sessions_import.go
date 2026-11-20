package pigoui

import (
	"context"
	"sort"
	"strconv"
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
// ProjectKey / ProjectTitle 来自 jsonl 头部的 cwd，用来按项目分组（与 pigo-mygo 一致）。
type LocalPiSession struct {
	ID, Path, Title, Preview, Cwd  string
	ProjectKey, ProjectTitle        string
	UpdatedAt                      time.Time
}

// localPiGroup 是一个项目（cwd）下的本地 pi 会话集合。
type localPiGroup struct {
	Key, Title, Cwd string
	Items           []Thread
}

// localPiGroupHeaderKey 给分组折叠状态一个独立键，不与项目 ID 冲突。
func localPiGroupHeaderKey(key string) string { return LocalPiIDPrefix + "grp:" + key }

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

// localPiGroupsFromSource 把来源快照按项目分组，转成侧栏可复用的 Thread 行。
// 只做纯值拷贝与排序，不触碰磁盘，可在渲染帧里安全调用。query 非空时按标题或项目名收窄。
func localPiGroupsFromSource(src LocalPiSource, query string) []localPiGroup {
	if src == nil {
		return nil
	}
	lowerQuery := strings.ToLower(strings.TrimSpace(query))
	items := src.LocalPiSessions()
	byKey := make(map[string]*localPiGroup, len(items))
	for _, in := range items {
		if lowerQuery != "" &&
			!strings.Contains(strings.ToLower(in.Title), lowerQuery) &&
			!strings.Contains(strings.ToLower(in.ProjectTitle), lowerQuery) {
			continue
		}
		key := in.ProjectKey
		if key == "" {
			key = LocalPiIDPrefix + "unknown"
		}
		group := byKey[key]
		if group == nil {
			title := in.ProjectTitle
			if title == "" {
				title = "未归类项目"
			}
			group = &localPiGroup{Key: key, Title: title, Cwd: in.Cwd}
			byKey[key] = group
		}
		// ProjectID 仍用独立 namespace：本地会话的右键菜单不该作用到真实项目。
		group.Items = append(group.Items, Thread{
			ID:                in.ID,
			Title:             in.Title,
			ProjectID:         LocalPiIDPrefix,
			LastUserMessageAt: in.UpdatedAt,
			UpdatedAt:         in.UpdatedAt,
		})
	}
	groups := make([]localPiGroup, 0, len(byKey))
	for _, g := range byKey {
		sort.Slice(g.Items, func(i, j int) bool {
			return g.Items[i].UpdatedAt.After(g.Items[j].UpdatedAt)
		})
		groups = append(groups, *g)
	}
	// 项目按最近会话时间倒序，同一项目内会话也按时间倒序。
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i].Items[0].UpdatedAt, groups[j].Items[0].UpdatedAt
		if a.Equal(b) {
			return groups[i].Title < groups[j].Title
		}
		return a.After(b)
	})
	return groups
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
// 每条项目一个可折叠的小标题（文件夹图标 + 项目名 + 会话数），行复用现有会话行渲染；
// 点击会话走 openLocalPiThread（采用为 pigo 线程后选中）。
func renderSidebarLocalPiSection(c *ui.Context, s *chatState, snap *sidebarSnapshot, selectedID string) {
	if s.localPiSource == nil || len(snap.localPiGroups) == 0 {
		return
	}
	m := currentSidebarMetrics(c, s)
	var query string
	if q := getSearchQuery(s); q != nil {
		query = strings.TrimSpace(*q)
	}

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
		ui.Text(c, "按项目 · 只读").
			FontSize(sidebarFont(FontSizeProjectName)).
			TextColor(ThemeSecondaryText(c)).
			SingleLine()
	})

	for _, group := range snap.localPiGroups {
		gVal := group
		groupKey := localPiGroupHeaderKey(gVal.Key)
		s.mu.Lock()
		isCollapsed := s.collapsedLocalPi[groupKey] && query == ""
		s.mu.Unlock()

		groupRow := ui.Row(c.Key("local-pi-grp-" + groupKey)).
			Height(m.rowHeight).
			Padding(0, m.padX).
			Margin(1, ListInset, 1, ListInset).
			Radius(RowCornerRadius).
			Gap(Space2).
			AlignItems(ui.Center).
			Label("切换项目 " + gVal.Title)
		if groupRow.Hovered() {
			groupRow.Background(ThemeOverlayHover(c))
		}
		groupRow.Children(func() {
			chevron := IconChevronDown()
			if isCollapsed {
				chevron = IconChevronRight()
			}
			ui.Icon(c, chevron).
				Size(10, 10).
				TextColor(ThemeSecondaryText(c))
			folder := IconFolderOpen()
			if isCollapsed {
				folder = IconFolder()
			}
			ui.Icon(c, folder).
				Size(12, 12).
				TextColor(ThemeSecondaryText(c))
			ui.Text(c, gVal.Title).
				FontSize(sidebarFont(FontSizeProjectName)).
				FontWeight(500).
				TextColor(ThemePrimaryText(c)).
				Grow(1).
				SingleLine()
			ui.Text(c, strconv.Itoa(len(gVal.Items))).
				FontSize(sidebarFont(TypeCaption)).
				TextColor(ThemeTertiaryText(c)).
				SingleLine()
		})
		if groupRow.Clicked() {
			s.mu.Lock()
			if s.collapsedLocalPi == nil {
				s.collapsedLocalPi = make(map[string]bool)
			}
			s.collapsedLocalPi[groupKey] = !isCollapsed
			s.mu.Unlock()
			s.invalidate()
		}
		if isCollapsed {
			continue
		}
		for _, th := range gVal.Items {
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
	}
	ui.Box(c.Key("local-pi-section-gap")).Height(m.projectGap)
}
