package pigoui

// 最小分支导航：pi 会话的 pi 分支树（get_tree）里出现分叉点时，在头部胶囊组里给一个
// 「分支」下拉，列出各分支点与「回到最新」，点击分支点就地切换（fork 到该条目并切换会话）。
// 不做 pi-web 的完整 BranchNavigator：下拉覆盖「看分支、切分支、回最新」即可。

import (
	"context"
	"sync"

	"github.com/egoist/mygo/ui"
	"pigo/internal/config"
	"pigo/internal/i18n"
)

var (
	branchNavMu     sync.Mutex
	branchNavStates = make(map[*chatState]*branchNavState)
)

// branchNavState 缓存某会话的分支树与下拉状态；树/加载标记受 branchNavMu 保护，
// open 绑定在弹层上只在 UI 线程读写。
type branchNavState struct {
	threadID string
	tree     *BranchTree
	loading  bool
	err      string
	open     bool
	inflight bool
}

func getBranchNavState(s *chatState) *branchNavState {
	branchNavMu.Lock()
	defer branchNavMu.Unlock()
	st, ok := branchNavStates[s]
	if !ok {
		st = &branchNavState{}
		branchNavStates[s] = st
	}
	return st
}

// releaseBranchNavState 在窗口关闭时丢弃该会话的导航状态，避免包级 map 只增不删。
func releaseBranchNavState(s *chatState) {
	branchNavMu.Lock()
	defer branchNavMu.Unlock()
	delete(branchNavStates, s)
}

// branchPointsOnPath 收集分支树里位于 leafId 路径上的分叉点 id 集合（当前分支标记用）。
func branchPointsOnPath(nodes []*BranchNode, leafID string, path map[string]bool) bool {
	for _, n := range nodes {
		if n.ID == leafID {
			return true
		}
		if branchPointsOnPath(n.Children, leafID, path) {
			if len(n.Children) > 1 {
				path[n.ID] = true
			}
			return true
		}
	}
	return false
}

// branchSwitchTargets 返回分支切换目标：每个分叉点的各条续分支子树上的第一条用户消息。
// pi RPC 的 fork 只支持「从用户消息之前」分叉（复制到该条目为止、不含该条目），
// 所以切到某条分支等价于回到该分支下一条用户提问之前——上下文恰含分叉点之前的公共历史。
func branchSwitchTargets(nodes []*BranchNode) []*BranchNode {
	var out []*BranchNode
	seen := make(map[string]bool)
	var walk func([]*BranchNode)
	walk = func(nodes []*BranchNode) {
		for _, n := range nodes {
			if len(n.Children) > 1 {
				for _, child := range n.Children {
					if target := firstUserMessage(child); target != nil && !seen[target.ID] {
						seen[target.ID] = true
						out = append(out, target)
					}
				}
			}
			walk(n.Children)
		}
	}
	walk(nodes)
	return out
}

// firstUserMessage 深度优先返回子树（含起点）上第一条用户消息；没有时返回 nil。
func firstUserMessage(node *BranchNode) *BranchNode {
	if node == nil {
		return nil
	}
	if node.Role == "user" {
		return node
	}
	for _, child := range node.Children {
		if found := firstUserMessage(child); found != nil {
			return found
		}
	}
	return nil
}

// branchTargetLabel 生成切换行的展示文本：优先消息预览，其次 pi 标签，最后退回序号。
func branchTargetLabel(n *BranchNode, index int) string {
	if n.Preview != "" {
		return truncateRunes(n.Preview, 48)
	}
	if n.Label != "" {
		return truncateRunes(n.Label, 48)
	}
	return "分支 " + itoaCaption(index+1)
}

// itoaCaption 是分支点序号的小工具（避免为一个小数字引入 strconv 的重复 import 别名）。
func itoaCaption(v int) string {
	digits := "0123456789"
	if v < 10 {
		return string(digits[v])
	}
	return string(digits[v/10]) + string(digits[v%10])
}

// loadBranchTree 在后台拉取分支树；同一时刻只允许一个请求，失败不缓存（保留错误文本展示）。
func (st *branchNavState) load(s *chatState, threadID string, force bool) {
	branchNavMu.Lock()
	if st.inflight || (st.tree != nil && st.threadID == threadID && !force) {
		branchNavMu.Unlock()
		return
	}
	st.inflight = true
	st.loading = true
	st.err = ""
	if st.threadID != threadID {
		st.tree = nil
		st.threadID = threadID
	}
	branchNavMu.Unlock()

	go func() {
		tree, err := s.client.ThreadBranchTree(context.Background(), threadID)
		branchNavMu.Lock()
		st.inflight = false
		st.loading = false
		if err != nil {
			st.err = err.Error()
			st.tree = nil
		} else {
			st.tree = tree
			st.err = ""
		}
		branchNavMu.Unlock()
		s.invalidate()
	}()
}

// renderChatBranchNav 渲染 pi 会话头部的分支导航胶囊：有分支点时显示数量，
// 点击弹出分支点列表；会话运行中锁定（pi 拒绝运行中切换）。
func renderChatBranchNav(c *ui.Context, s *chatState, threadID string) {
	if s == nil || s.client == nil || threadID == "" {
		return
	}
	if s.threadProvider(threadID) != config.ProviderPi {
		return
	}
	st := getBranchNavState(s)

	branchNavMu.Lock()
	tree := st.tree
	loading := st.loading
	branchNavMu.Unlock()

	// 未加载时不占头部空间：第一次点击才拉树（运行中锁定时不拉）。
	// 计数与下拉一致：可切换的续分支条数。
	points := 0
	if tree != nil {
		points = len(branchSwitchTargets(tree.Roots))
	}
	running := s.isThreadRunning(threadID)

	trigger := ui.ButtonBase(c.Key("chat-header-branch-nav-btn")).
		Label(i18n.T("i18nBranches")).
		Tooltip(i18n.T("i18nBranches")).
		Height(ControlSM).
		Padding(0, Space3).
		Radius(RadiusSM).
		Gap(Space2).
		AlignItems(ui.Center).
		Border(Hairline, ThemeBorder(c)).
		Background(ThemeOverlay(c, OverlaySubtle))
	if running {
		trigger = trigger.Tooltip(i18n.T("i18nBranchesLockedWhileRunning"))
	} else {
		trigger = trigger.OnClick(func() {
			branchNavMu.Lock()
			st.open = !st.open
			branchNavMu.Unlock()
			if st.open {
				st.load(s, threadID, false)
			}
			s.invalidate()
		})
	}
	if trigger.Hovered() {
		trigger.Background(ThemeHover(c))
	}
	trigger.Children(func() {
		if loading {
			LoadingIndicator(c, nil, "", IconSM)
		} else {
			ui.Icon(c, IconGitFork()).Size(IconSM, IconSM).TextColor(ThemePrimaryText(c))
		}
		label := i18n.T("i18nBranches")
		if points > 0 {
			label += " " + itoaCaption(points)
		}
		ui.Text(c, label).FontSize(uiFont(TypeFootnote)).TextColor(ThemePrimaryText(c)).SingleLine()
	})

	// 没有树也没有加载中的时候不挂弹层：胶囊只作为「拉取分支树」入口。
	if tree == nil {
		return
	}

	appPopover(c.Key("chat-header-branch-nav-popover"), trigger, &st.open, func() {
		branchNavMu.Lock()
		st.open = false
		branchNavMu.Unlock()
	}, func() {
		_, height := c.Size()
		popoverCard(c, ui.Column(c.Key("chat-header-branch-nav-menu")).
			Padding(Space1).
			Width(gitMenuWidth).
			Children(func() {
				ui.Scroll(c.Key("chat-header-branch-nav-scroll")).
					MaxHeight(max(100, height-120)).
					Children(func() {
						ui.Column(c.Key("chat-header-branch-nav-list")).
							Gap(Space0).
							FillWidth().
							Children(func() {
								renderBranchNavContent(c, s, threadID, st, tree, running)
							})
					})
			}))
	})
}

// renderBranchNavContent 渲染下拉内容：每条续分支一行（以该分支下一条用户提问为预览），
// 当前所在分支带选中标记，点击就地切换；存在分叉前的会话时追加「回到最新」。
func renderBranchNavContent(c *ui.Context, s *chatState, threadID string, st *branchNavState, tree *BranchTree, running bool) {
	current := make(map[string]bool)
	branchPointsOnPath(tree.Roots, tree.LeafID, current)

	targets := branchSwitchTargets(tree.Roots)
	for index, target := range targets {
		target := target
		onPath := current[target.ID]
		menuRow(c, menuRowProps{
			Key:      "chat-header-branch-point-" + target.ID,
			Label:    branchTargetLabel(target, index),
			Title:    "切换到该分支（模型上下文回到这条提问之前）",
			Trailing: i18n.T("sidebarFork"),
			Checked:  onPath,
			Disabled: running || st.inflight,
			OnClick: func() {
				branchNavMu.Lock()
				st.open = false
				branchNavMu.Unlock()
				s.setToast("正在切换分支…")
				go func() {
					if err := s.client.BranchThreadAtEntry(context.Background(), threadID, target.ID); err != nil {
						s.setToast("分支失败：" + err.Error())
						return
					}
					s.setToast("已切换到该分支")
					branchNavMu.Lock()
					st.tree = nil
					branchNavMu.Unlock()
					s.invalidate()
				}()
			},
		})
	}
	if len(targets) == 0 {
		ui.Text(c, i18n.T("i18nNoBranches")).
			FontSize(uiFont(TypeFootnote)).
			TextColor(ThemeSecondaryText(c)).
			Padding(Space2, Space3)
	}
	if st.err != "" {
		ui.Text(c, "分支树加载失败："+st.err).
			FontSize(uiFont(TypeCaption)).
			TextColor(ThemeDanger(c)).
			Padding(Space2, Space3)
	}
	if !running && s.client.BranchNavLatestAvailable(threadID) {
		menuRow(c, menuRowProps{
			Key:      "chat-header-branch-nav-latest",
			Label:    "回到最新",
			Title:    "回到分支切换前的最新会话",
			Disabled: st.inflight,
			OnClick: func() {
				branchNavMu.Lock()
				st.open = false
				branchNavMu.Unlock()
				s.setToast("正在回到最新…")
				go func() {
					if err := s.client.BackToLatestSession(context.Background(), threadID); err != nil {
						s.setToast("切换失败：" + err.Error())
						return
					}
					s.setToast("已回到最新分支")
					branchNavMu.Lock()
					st.tree = nil
					branchNavMu.Unlock()
					s.invalidate()
				}()
			},
		})
	}
}
