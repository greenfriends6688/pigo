package pigoui

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"pigo/internal/git"
)

// 侧栏底部 worktree 切换入口。
// 列表通过现有 Client.GitState（内部走 git worktree list）在后台 goroutine 拉取，
// 渲染函数只读缓存；路径是否仍然有效由 git 包的纯路径检查判断，同样在后台完成。

const (
	worktreeListTimeout         = 15 * time.Second
	worktreeSwitchTimeout       = 30 * time.Second
	worktreeListRefreshInterval = 30 * time.Second
)

// sidebarWorktreeItem 是浮层里展示的一行 worktree。
type sidebarWorktreeItem struct {
	Path, Branch string
	Current      bool   // 当前会话是否就在这个 worktree
	Valid        bool   // 目录是否仍存在
	Reason       string // 无效原因（灰掉时展示）
}

// renderSidebarWorktreeEntry 渲染底栏入口、浮层与切换确认弹窗。
func renderSidebarWorktreeEntry(c *ui.Context, s *chatState, fs *sidebarFooterState) {
	if fs == nil {
		return
	}
	btn := Button(c, ButtonOpts{
		Key:     "sidebar-worktree-btn",
		Text:    "Worktree",
		Icon:    IconGitBranch(),
		Size:    ControlSM,
		Variant: ButtonGhost,
		Label:   "切换 Worktree",
		Tooltip: "切换当前仓库的 Worktree",
		OnClick: func() {
			if !fs.worktreeOpen {
				// 打开且缓存过期时才拉列表：渲染期不起 goroutine，也不重复请求。
				sidebarFooterMu.Lock()
				stale := fs.worktreeFetchedAt.IsZero() || time.Since(fs.worktreeFetchedAt) > worktreeListRefreshInterval
				sidebarFooterMu.Unlock()
				if stale {
					refreshSidebarWorktrees(s)
				}
			}
			fs.worktreeOpen = !fs.worktreeOpen
			s.invalidate()
		},
	})
	appPopoverAbove(c.Key("sidebar-worktree-popover"), btn, &fs.worktreeOpen, func() {
		fs.worktreeOpen = false
	}, func() {
		renderSidebarWorktreePopover(c, s, fs)
	})
	// 确认弹窗挂在根层（DialogBase），浮层关闭后仍可见。
	renderSidebarWorktreeConfirm(c, s, fs)
}

// refreshSidebarWorktrees 在后台读取当前会话仓库的 worktree 列表并过滤无效路径。
func refreshSidebarWorktrees(s *chatState) {
	if s == nil {
		return
	}
	fs := getSidebarFooterState(s)
	s.mu.Lock()
	threadID := s.selectedThreadID
	s.mu.Unlock()

	sidebarFooterMu.Lock()
	fs.worktreeSeq++
	seq := fs.worktreeSeq
	fs.worktreeLoading = true
	fs.worktreeErr = ""
	sidebarFooterMu.Unlock()
	s.invalidate()

	if threadID == "" || s.client == nil {
		sidebarFooterMu.Lock()
		fs.worktreeLoading = false
		fs.worktreeErr = "请先选中一个会话后再切换 Worktree"
		sidebarFooterMu.Unlock()
		s.invalidate()
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), worktreeListTimeout)
		defer cancel()
		state, err := s.client.GitState(ctx, threadID)
		items := make([]sidebarWorktreeItem, 0, len(state.Worktrees))
		if err == nil {
			for _, wt := range state.Worktrees {
				valid := git.WorktreePathUsable(wt.Path)
				reason := ""
				if !valid {
					reason = "目录已不存在"
				}
				items = append(items, sidebarWorktreeItem{
					Path:    wt.Path,
					Branch:  wt.Branch,
					Current: wt.Current,
					Valid:   valid,
					Reason:  reason,
				})
			}
			// 当前 worktree 固定排在最前，其余保持 git 返回顺序。
			sort.SliceStable(items, func(i, j int) bool {
				return items[i].Current && !items[j].Current
			})
		}
		sidebarFooterMu.Lock()
		if seq == fs.worktreeSeq {
			fs.worktreeLoading = false
			fs.worktreeFetchedAt = time.Now()
			if err != nil {
				fs.worktreeErr = "获取 Worktree 列表失败：" + err.Error()
				fs.worktreeList = nil
			} else {
				fs.worktreeList = items
			}
		}
		sidebarFooterMu.Unlock()
		s.invalidate()
	}()
}

// renderSidebarWorktreePopover 只读缓存渲染列表，不在渲染期做任何 git 或文件操作。
func renderSidebarWorktreePopover(c *ui.Context, s *chatState, fs *sidebarFooterState) {
	sidebarFooterMu.Lock()
	loading := fs.worktreeLoading
	errText := fs.worktreeErr
	list := append([]sidebarWorktreeItem(nil), fs.worktreeList...)
	switching := fs.worktreeSwitching
	sidebarFooterMu.Unlock()

	popoverCard(c, ui.Column(c.Key("sidebar-worktree-menu"))).
		Gap(Space0).
		Padding(Space1).
		// token-exempt: 浮层宽度按 worktree 路径与分支名长度取折中值，tokens.go 无对应档位。
		MinWidth(240).
		// token-exempt: 同上，上限避免长路径撑满窗口。
		MaxWidth(320).
		FocusGroup(ui.Vertical).
		Children(func() {
			ui.Text(c, "切换 Worktree").
				FontSize(uiFont(TypeFootnote)).
				TextColor(ThemeSecondaryText(c)).
				Padding(Space2, Space3)
			if errText != "" {
				ui.Text(c, errText).
					FontSize(uiFont(TypeCaption)).
					TextColor(ThemeDanger(c)).
					Padding(Space2, Space3)
			}
			if loading && len(list) == 0 {
				ui.Text(c, "正在加载…").
					FontSize(uiFont(TypeCaption)).
					TextColor(ThemeSecondaryText(c)).
					Padding(Space2, Space3)
			}
			ui.Scroll(c.Key("sidebar-worktree-list")).
				// token-exempt: worktree 数量通常很少，320 足够覆盖一屏且不会顶到窗口边缘。
				MaxHeight(320).
				Children(func() {
					for i, item := range list {
						title := strings.TrimSpace(item.Branch)
						if title == "" {
							title = filepath.Base(item.Path)
						}
						trailing := ""
						if item.Current {
							trailing = "当前"
						} else if !item.Valid {
							trailing = item.Reason
						}
						it := item
						menuRow(c, menuRowProps{
							Key:      fmt.Sprintf("sidebar-worktree-item-%d", i),
							Label:    "切换到 " + title,
							Title:    title,
							Trailing: trailing,
							Checked:  item.Current,
							Disabled: !item.Valid || item.Current || switching,
							OnClick: func() {
								sidebarWorktreeChoose(s, fs, it)
							},
						})
					}
				})
			menuRow(c, menuRowProps{
				Key:      "sidebar-worktree-reload",
				Label:    "重新加载 Worktree 列表",
				Title:    "重新加载",
				Disabled: loading || switching,
				OnClick: func() {
					refreshSidebarWorktrees(s)
				},
			})
		})
}

// sidebarWorktreeChoose 处理点选：运行中回合先给中文确认提示。
func sidebarWorktreeChoose(s *chatState, fs *sidebarFooterState, item sidebarWorktreeItem) {
	fs.worktreeOpen = false
	if !item.Valid || item.Current || s == nil {
		if s != nil {
			s.invalidate()
		}
		return
	}
	if sidebarCurrentThreadRunning(s) {
		fs.worktreePending = item.Path
		fs.worktreeConfirm = true
	} else {
		sidebarDoSwitchWorktree(s, fs, item.Path)
	}
	s.invalidate()
}

// renderSidebarWorktreeConfirm 在切换会中断回合时给出确认弹窗。
func renderSidebarWorktreeConfirm(c *ui.Context, s *chatState, fs *sidebarFooterState) {
	RenderConfirmDialog(c, ConfirmDialog{
		Key:             "sidebar-worktree-confirm",
		Open:            fs.worktreeConfirm,
		Tone:            ConfirmSafe,
		Title:           "切换 Worktree 会中断当前回合",
		Body:            "当前会话仍在进行中。切换工作目录会中断正在运行的回合，并清空该会话在旧目录下的模型上下文。会话本身会保留，确定继续吗？",
		ConfirmLabel:    "仍要切换",
		CancelLabel:     "取消",
		CancelAutoFocus: true,
		OnConfirm: func() {
			path := fs.worktreePending
			fs.worktreeConfirm = false
			fs.worktreePending = ""
			sidebarDoSwitchWorktree(s, fs, path)
			s.invalidate()
		},
		OnCancel: func() {
			fs.worktreeConfirm = false
			fs.worktreePending = ""
			s.invalidate()
		},
	})
}

// sidebarCurrentThreadRunning 判断当前会话是否仍有回合在跑（含乐观运行标记）。
func sidebarCurrentThreadRunning(s *chatState) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.selectedThreadID
	if s.optimisticRunning[id] {
		return true
	}
	for _, th := range s.threads {
		if th.ID == id {
			return th.IsRunning || th.SwarmBusy
		}
	}
	return false
}

// sidebarDoSwitchWorktree 在后台切换工作目录并刷新会话列表。
// 当前选中会话不会被改选：loadProjects 只在选中会话已不存在时才另选。
func sidebarDoSwitchWorktree(s *chatState, fs *sidebarFooterState, path string) {
	if s == nil || s.client == nil || strings.TrimSpace(path) == "" {
		return
	}
	s.mu.Lock()
	threadID := s.selectedThreadID
	s.mu.Unlock()
	if threadID == "" {
		s.setToast("切换 Worktree 失败：没有选中的会话")
		return
	}

	sidebarFooterMu.Lock()
	if fs.worktreeSwitching {
		sidebarFooterMu.Unlock()
		return
	}
	fs.worktreeSwitching = true
	sidebarFooterMu.Unlock()
	s.invalidate()

	go func() {
		defer func() {
			sidebarFooterMu.Lock()
			fs.worktreeSwitching = false
			sidebarFooterMu.Unlock()
			s.invalidate()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), worktreeSwitchTimeout)
		defer cancel()
		if err := s.client.GitSwitchWorktree(ctx, threadID, path); err != nil {
			s.setToast("切换 Worktree 失败：" + err.Error())
			return
		}
		// 更新顶栏/侧栏的工作目录与分支展示（只调用既有入口，不修改 chat_header.go）。
		s.loadGitState(threadID)
		// 重拉所有项目的会话列表：同一仓库不同 worktree 的会话随之归位；
		// 选中会话仍然存在，不会被 loadProjects 改选，当前会话不丢。
		s.loadProjects()
		// 当前项已变，作废缓存，下次打开重新拉列表。
		sidebarFooterMu.Lock()
		fs.worktreeFetchedAt = time.Time{}
		sidebarFooterMu.Unlock()
		s.setToast("已切换到 Worktree：" + filepath.Base(path))
	}()
}
