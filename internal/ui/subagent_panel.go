package pigoui

import (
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
// 或父被采用后的 pigo 线程 ID，侧栏据此把子会话折叠到父行下；WorkBuddy 会话为空。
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
		msgs, err := src.SubagentMessages(sess.Path)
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
	msgs := append([]Message(nil), s.subagentMessages...)
	loading := s.subagentLoading
	loadErr := s.subagentLoadErr
	s.mu.Unlock()

	ui.Column(c.Key("subagent-panel")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		if selectedID == "" {
			renderSubagentList(c, s, src.SubagentSessions())
			return
		}

		// 转录页头：返回按钮 + 会话标题 + 来源标记。
		header := ui.Row(c.Key("subagent-transcript-header")).
			Height(HeaderHeight).
			Padding(0, Space4).
			Gap(Space2).
			AlignItems(ui.Center)
		header.Children(func() {
			IconButton(c, IconButtonProps{
				Key: "subagent-back", Icon: IconArrowLeft(), Label: "返回子代理列表",
				Size: ControlSM, Variant: ButtonGhost, OnClick: func() { s.closeSubagentSession() },
			})
			ui.Text(c, selectedTitle).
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

		ui.Scroll(c.Key("subagent-transcript-scroll")).Grow(1).MinHeight(0).Children(func() {
			ui.Column(c.Key("subagent-transcript-list")).Gap(Space3).Padding(Space3, Space3).Children(func() {
				for i, m := range msgs {
					renderSubagentMessage(c, i, m)
				}
			})
		})
	})
}

// renderSubagentList 列出全部子代理会话，按来源分组，点击打开转录。
func renderSubagentList(c *ui.Context, s *chatState, sessions []SubagentSession) {
	if len(sessions) == 0 {
		EmptyState(c, EmptyStateProps{
			Title:       "暂无子代理会话",
			Description: "pi 的子会话与 WorkBuddy 的 agent-*.jsonl 会显示在这里",
			Compact:     true,
		}).Padding(Space4, Space4)
		return
	}
	ui.Text(c, "子代理会话（只读）").
		FontSize(uiFont(TypeCaption)).
		TextColor(ThemeSecondaryText(c)).
		Padding(Space3, Space3, Space1, Space3)
	ui.Scroll(c.Key("subagent-list-scroll")).Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("subagent-list")).Gap(Space0).Children(func() {
			for _, sess := range sessions {
				sessVal := sess
				row := ui.Row(c.Key("subagent-row-"+sessVal.ID)).
					Height(56).
					Padding(Space2, Space3).
					Gap(Space2).
					AlignItems(ui.Center).
					Label("打开子代理会话 " + sessVal.Title)
				if row.Hovered() {
					row.Background(ThemeOverlayHover(c))
				}
				row.Children(func() {
					ui.Column(c.Key("subagent-row-main-" + sessVal.ID)).Grow(1).MinWidth(0).Gap(Space0).Children(func() {
						ui.Text(c, sessVal.Title).
							FontSize(uiFont(TypeBody)).
							TextColor(ThemePrimaryText(c)).
							MaxLines(1).
							SingleLine()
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
		})
	})
}

// renderSubagentMessage 用角色区分颜色渲染一条只读消息。
func renderSubagentMessage(c *ui.Context, i int, m Message) {
	label := m.Role
	body := strings.TrimSpace(m.Text)
	if body == "" {
		return
	}
	// 长工具输出只展示前若干行，避免把转录刷爆；完整内容仍在 jsonl 里。
	if m.Role == "tool" && len(body) > 4000 {
		body = body[:4000] + "\n…（已截断，原文见 jsonl）"
	}
	color := ThemePrimaryText(c)
	switch m.Role {
	case "user":
		label = i18n.T("sessionUser")
		color = ThemeAccent(c)
	case "assistant":
		label = i18n.T("commonAgents")
	case "reasoning":
		label = i18n.T("i18nThinking")
		color = ThemeSecondaryText(c)
	case "tool":
		label = i18n.T("toolsLabel")
		color = ThemeSecondaryText(c)
	}
	ui.Column(c.Key("subagent-msg-" + m.ID + "-" + strconv.Itoa(i))).
		FillWidth().
		Gap(Space1).
		Children(func() {
			ui.Text(c, label).
				FontSize(uiFont(TypeCaption)).
				TextColor(color).
				FontWeight(500)
			ui.Text(c, body).
				FontSize(uiFont(TypeBody)).
				TextColor(ThemePrimaryText(c))
		})
}
