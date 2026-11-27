package pigoui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"pigo/internal/i18n"
)

// SubagentSession 是一条可浏览的子代理会话（pi 的子会话或 WorkBuddy 的 agent-*.jsonl）。
// 全部为值类型，UI 只读快照，不在渲染帧里读磁盘。
// ParentSidebarID 是父会话在侧栏里的行 ID：pi 子会话是父的本地行 ID（pi-local:<path>）
// 或父被采用后的 pigo 线程 ID，侧栏据此把子会话折叠到父行下；
// WorkBuddy 的父会话写成 "wb-session:<项目>:<会话 ID>"，不会被误认成当前 pigo 会话。
type SubagentSession struct {
	ID, Title, ParentTitle, Source, Path string
	ParentSidebarID                      string
	UpdatedAt                            time.Time
}

// LocalPiSubagentIDPrefix 是 pi 子代理会话在侧栏里的 ID 前缀（区别于主会话的 pi-local:）。
const LocalPiSubagentIDPrefix = "pi-local:sub:"

// IsLocalPiSubagentID 判断侧栏 ID 是否指向一条 pi 子代理会话。
func IsLocalPiSubagentID(id string) bool { return strings.HasPrefix(id, LocalPiSubagentIDPrefix) }

// openLocalPiSubagent 从侧栏子代理行打开只读转录：在右栏「子代理」页签里选中该会话。
func (s *chatState) openLocalPiSubagent(id string) {
	src := subagentSourceOf(s)
	if src == nil || !IsLocalPiSubagentID(id) {
		return
	}
	for _, sess := range src.SubagentSessions() {
		if sess.ID == id {
			s.selectSubagentSession(sess)
			inspectorSelect(s, sidePaneSubagentsID, false)
			return
		}
	}
}

// subagentSource 是本地历史来源可选实现的接口：PiSessionSource 同时提供本地 pi
// 会话和子代理会话。没实现时面板显示空态，不影响其它功能。
type subagentSource interface {
	SubagentSessions() []SubagentSession
	SubagentMessages(path string) ([]Message, error)
}

func subagentSourceOf(s *chatState) subagentSource {
	if s == nil || s.localPiSource == nil {
		return nil
	}
	src, _ := s.localPiSource.(subagentSource)
	return src
}

// subagentSessionsForCurrent 只返回当前会话名下的子代理会话。
// 侧栏里子会话就是按 ParentSidebarID 折在父会话下面的，面板沿用同一口径，
// 不再把整个磁盘上几百条子会话一股脑摊开。
func subagentSessionsForCurrent(s *chatState) []SubagentSession {
	src := subagentSourceOf(s)
	if src == nil {
		return nil
	}
	s.mu.Lock()
	current := strings.TrimSpace(s.selectedThreadID)
	s.mu.Unlock()
	if current == "" {
		return nil
	}
	all := src.SubagentSessions()
	// 当前选中的本身是一条子会话时，退回它父亲的会话，仍能看到同一批兄弟会话。
	if IsLocalPiSubagentID(current) {
		for _, sess := range all {
			if sess.ID == current {
				current = sess.ParentSidebarID
				break
			}
		}
	}
	out := pigoSubagentSessions(s)
	for _, sess := range all {
		if sess.ParentSidebarID != "" && sess.ParentSidebarID == current {
			out = append(out, sess)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

// pigoSubagentSessions 返回当前会话自己派生的 Swarm bee 线程。
// 这些会话存在 pigo 自己的库里（IsHelper + ParentThreadID），不在本地 pi/WorkBuddy
// 文件扫描结果里；把它们排在最前，面板才是「当前 session 的子代理」。
func pigoSubagentSessions(s *chatState) []SubagentSession {
	s.mu.Lock()
	current := s.selectedThreadID
	threads := append([]Thread(nil), s.threads...)
	s.mu.Unlock()
	if current == "" {
		return nil
	}
	var out []SubagentSession
	for _, th := range threads {
		if !th.IsHelper || th.ParentThreadID != current || IsLocalPiSubagentID(th.ID) {
			continue
		}
		out = append(out, SubagentSession{
			ID:              th.ID,
			Title:           th.Title,
			ParentTitle:     current,
			Source:          "Pigo 子代理",
			ParentSidebarID: current,
			UpdatedAt:       th.UpdatedAt,
		})
	}
	return out
}

// selectSubagentSession 选中一条子代理会话并后台读取它的转录。
// 读取结果只在 ID 仍匹配时写回，避免慢文件覆盖用户后点的另一条会话。
func (s *chatState) selectSubagentSession(sess SubagentSession) {
	src := subagentSourceOf(s)
	if src == nil {
		return
	}
	s.mu.Lock()
	s.subagentSelectedID = sess.ID
	s.subagentSelectedTitle = sess.Title
	s.subagentMessages = nil
	s.subagentLoadErr = ""
	s.subagentLoading = true
	s.mu.Unlock()
	s.invalidate()

	go func() {
		var msgs []Message
		var err error
		if sess.Path == "" {
			// pigo 自己的 bee：历史在会话库里，不在 jsonl 文件里。
			if s.client == nil {
				err = errors.New("会话服务不可用")
			} else {
				msgs, err = s.client.History(context.Background(), sess.ID)
			}
		} else {
			msgs, err = src.SubagentMessages(sess.Path)
		}
		// 消息 ID 加会话前缀：时间线组件会用 ID 记住工具组/消息的开合与动画状态，
		// 不隔离的话几条子会话的同名 ID 会互相串状态。
		if len(msgs) > 0 {
			prefix := "subagent:" + sess.ID + ":"
			for i := range msgs {
				if msgs[i].ID == "" {
					msgs[i].ID = fmt.Sprintf("%s%d", prefix, i)
				} else {
					msgs[i].ID = prefix + msgs[i].ID
				}
			}
		}
		mygo.RunOnMain(func() {
			s.mu.Lock()
			if s.subagentSelectedID == sess.ID {
				s.subagentMessages = msgs
				s.subagentLoadErr = errText(err)
				s.subagentLoading = false
			}
			s.mu.Unlock()
			s.invalidate()
		})
	}()
}

func (s *chatState) closeSubagentSession() {
	s.mu.Lock()
	s.subagentSelectedID = ""
	s.subagentSelectedTitle = ""
	s.subagentMessages = nil
	s.subagentLoadErr = ""
	s.subagentLoading = false
	s.mu.Unlock()
	s.invalidate()
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// toggleSubagentPane 打开/关闭右侧「子代理」页签。
func toggleSubagentPane(s *chatState) {
	if s == nil {
		return
	}
	inspectorSelect(s, sidePaneSubagentsID, true)
}

// renderSubagentPanel 渲染右侧子代理面板：未选中时列出可点会话，选中后只读展示转录。
func renderSubagentPanel(c *ui.Context, s *chatState) {
	src := subagentSourceOf(s)
	if src == nil {
		EmptyState(c, EmptyStateProps{Title: "子代理会话不可用", Compact: true}).Padding(Space4, Space4)
		return
	}

	s.mu.Lock()
	selectedID := s.subagentSelectedID
	selectedTitle := s.subagentSelectedTitle
	s.mu.Unlock()

	sessions := subagentSessionsForCurrent(s)
	// 切换会话后仍选着别的会话的子代理时，退回列表（切走时 selectThread 也会清状态，
	// 这里是并发场景的兜底）。
	if selectedID != "" {
		found := false
		for _, sess := range sessions {
			if sess.ID == selectedID {
				found = true
				break
			}
		}
		if !found {
			s.closeSubagentSession()
			selectedID, selectedTitle = "", ""
		}
	}

	ui.Column(c.Key("subagent-panel")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		if selectedID == "" {
			renderSubagentList(c, s, sessions)
			return
		}
		renderSubagentTranscriptHeader(c, s, selectedTitle, "subagent-transcript", HeaderHeight)
		renderSubagentTranscriptBody(c, s, "subagent-transcript")
	})
}

// renderSubagentTranscriptHeader 画转录页头：返回按钮 + 会话标题 + 「只读」标记。
// 右栏面板与「编排」浮层共用，height 由调用方决定（浮层顶栏更矮）。
func renderSubagentTranscriptHeader(c *ui.Context, s *chatState, title, keyPrefix string, height float32) {
	header := ui.Row(c.Key(keyPrefix+"-header")).
		Height(height).
		Padding(0, Space4).
		Gap(Space2).
		AlignItems(ui.Center)
	header.Children(func() {
		IconButton(c, IconButtonProps{
			Key: keyPrefix + "-back", Icon: IconArrowLeft(), Label: "返回子代理列表",
			Size: ControlSM, Variant: ButtonGhost, OnClick: func() { s.closeSubagentSession() },
		})
		ui.Text(c, title).
			FontSize(uiFont(TypeBody)).
			FontWeight(500).
			TextColor(ThemePrimaryText(c)).
			Grow(1).
			MinWidth(0).
			MaxLines(1)
		ui.Text(c, i18n.T("mcpTestReadOnly")).
			FontSize(uiFont(TypeCaption)).
			TextColor(ThemeSecondaryText(c))
	})
}

// renderSubagentTranscriptBody 画选中子代理会话的只读转录（不含页头）。
// 直接复用主会话时间线的 buildTimelineItemsFiltered + renderTimelineItem：
// 思考、read/write/bash/edit 工具胶囊、工具组折叠与主 agent 完全一致；
// 消息 ID 已带会话前缀，开合状态不会和主会话串。
func renderSubagentTranscriptBody(c *ui.Context, s *chatState, keyPrefix string) {
	ensureChatMarkdown(c, s)
	s.mu.Lock()
	msgs := append([]Message(nil), s.subagentMessages...)
	loading := s.subagentLoading
	loadErr := s.subagentLoadErr
	expanded := cloneBoolMap(s.expandedTool)
	s.mu.Unlock()

	if loading && len(msgs) == 0 {
		ui.Text(c, "正在读取子代理会话…").
			FontSize(uiFont(TypeCaption)).
			TextColor(ThemeSecondaryText(c)).
			Padding(Space4, Space4)
		return
	}
	if loadErr != "" && len(msgs) == 0 {
		ui.Text(c, "读取失败: "+loadErr).
			FontSize(uiFont(TypeCaption)).
			TextColor(ThemeDanger(c)).
			Padding(Space4, Space4)
		return
	}
	if len(msgs) == 0 {
		EmptyState(c, EmptyStateProps{Title: "这段会话没有可读消息", Compact: true}).Padding(Space4, Space4)
		return
	}

	groupsOpen := !isAutoCollapseReasoningEnabled(s)
	items := buildTimelineItemsFiltered(msgs, expanded, "", groupsOpen)
	ui.Scroll(c.Key(keyPrefix + "-scroll")).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key(keyPrefix + "-list")).FillWidth().Children(func() {
			for i, item := range items {
				gap := timelineItemTopGap(items, i, Space3)
				renderTimelineItem(c, s, item, "", "", false, false, TokenUsage{}, gap)
			}
		})
	})
}

// renderSubagentList 列出全部子代理会话，点击打开转录。
func renderSubagentList(c *ui.Context, s *chatState, sessions []SubagentSession) {
	if len(sessions) == 0 {
		EmptyState(c, EmptyStateProps{
			Title:       "暂无子代理会话",
			Description: "pi 的子会话与 WorkBuddy 的 agent-*.jsonl 会显示在这里",
			Compact:     true,
		}).Padding(Space4, Space4)
		return
	}
	ui.Row(c.Key("subagent-list-caption")).
		Padding(Space3, Space3, Space1, Space3).
		Gap(Space2).
		AlignItems(ui.Center).
		Children(func() {
			ui.Text(c, "子代理会话（只读）").
				FontSize(uiFont(TypeCaption)).
				TextColor(ThemeSecondaryText(c)).
				Grow(1)
			ui.Text(c, strconv.Itoa(len(sessions))).
				FontSize(uiFont(TypeCaption)).
				TextColor(ThemeTertiaryText(c))
		})
	ui.Scroll(c.Key("subagent-list-scroll")).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("subagent-list")).Gap(Space0).Children(func() {
			for _, sess := range sessions {
				renderSubagentSessionRow(c, s, sess, "subagent-list")
			}
		})
	})
}

// renderSubagentSessionRow 画一行子代理会话，版式对齐 WorkBuddy 的子代理标签页：
// 首行「agent · 任务」（agent 加重），次行「来源 · 父会话」，右侧相对时间。
func renderSubagentSessionRow(c *ui.Context, s *chatState, sess SubagentSession, keyPrefix string) {
	sessVal := sess
	row := ui.Row(c.Key(keyPrefix+"-row-"+sessVal.ID)).
		Height(56).
		Padding(Space2, Space3).
		Gap(Space2).
		AlignItems(ui.Center).
		Label("打开子代理会话 " + sessVal.Title)
	if row.Hovered() {
		row.Background(ThemeOverlayHover(c))
	}
	row.Children(func() {
		ui.Column(c.Key(keyPrefix + "-row-main-" + sessVal.ID)).Grow(1).MinWidth(0).Gap(Space0).Children(func() {
			ui.Row(c.Key(keyPrefix + "-row-title-" + sessVal.ID)).
				Gap(Space1).
				AlignItems(ui.Center).
				MinWidth(0).
				ClipX().
				Children(func() {
					agent, task := sessVal.Title, ""
					if head, rest, ok := strings.Cut(sessVal.Title, " · "); ok {
						agent, task = head, rest
					}
					ui.Text(c, agent).
						FontSize(uiFont(TypeBody)).
						FontWeight(600).
						TextColor(ThemePrimaryText(c)).
						SingleLine()
					if task != "" {
						ui.Text(c, "·").
							FontSize(uiFont(TypeBody)).
							TextColor(ThemeTertiaryText(c))
						ui.Text(c, task).
							FontSize(uiFont(TypeBody)).
							TextColor(ThemePrimaryText(c)).
							Grow(1).
							MinWidth(0).
							MaxLines(1).
							SingleLine()
					}
				})
			parent := sessVal.ParentTitle
			if parent == "" {
				parent = "未知父会话"
			}
			ui.Text(c, sessVal.Source+" · "+parent).
				FontSize(uiFont(TypeCaption)).
				TextColor(ThemeSecondaryText(c)).
				MaxLines(1).
				SingleLine()
		})
		ui.Text(c, formatRelativeTime(sessVal.UpdatedAt)).
			FontSize(uiFont(TypeCaption)).
			TextColor(ThemeTertiaryText(c))
	})
	if row.Clicked() {
		s.selectSubagentSession(sessVal)
	}
}
