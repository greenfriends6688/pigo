package pigoui

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"pigo/internal/resources"
)

// pageAgents 是子代理设置页：内置 profile 开关、并发上限与已配置 agent 的增删改入口。
// 页面把 pi 的 agents/settings.json 作为唯一数据源，应用不复制内置 profile 文件。
var pageAgents = settingsPage{
	ID:    "agents",
	Title: "子代理",
	Icon:  IconBot(),
	Keywords: []string{
		"subagent", "subagents", "sub-agents", "agents", "agent", "builtin", "concurrency",
		"maxConcurrent", "builtInEnabled", "disabledBuiltIns", "settings.json", "pi",
		"子代理", "内置子代理", "并发", "新建 Agent", "子代理会话",
	},
}

var sectionAgents = settingsSection{
	ID:    "agents",
	Title: "子代理",
	Rows: []setting{{
		ID:      "block-agents",
		Aliases: []string{"子代理", "内置子代理", "并发", "新建 Agent", "subagent", "agents"},
		Control: custom(renderAgentsContent),
	}},
}

func init() {
	pageAgents.Sections = []settingsSection{sectionAgents}
	settingsTreePageDefs = append(settingsTreePageDefs, pageAgents)
}

// renderAgentsContent 只读内存缓存渲染页面；所有文件 IO 都在 loadSubagents / runSubagentWrite 中。
func renderAgentsContent(c *ui.Context, st *SettingsState) {
	st.ensureSubagentsCurrent()

	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	settings := page.settings
	agents := append([]resources.Agent(nil), page.agents...)
	errMsg, writeErr := page.err, page.writeErr
	loading, busy := page.loading, page.busy
	st.mu.Unlock()

	ui.Column(c.Key("agents-content")).Gap(settingsSectionGap).Children(func() {
		SectionHeading(c, "agents-builtin-title", "内置子代理")
		SectionCard(c, "agents-builtin-card", "", func() {
			SettingRow(c, "agents-builtin-enabled", "启用内置子代理", func() {
				on := settings.BuiltInEnabled
				Switch(c, "agents-builtin-switch", &on, "启用内置子代理", func(v bool) {
					st.setSubagentBuiltInEnabled(v)
				})
			})
			renderSettingsDivider(c, "agents-builtin-divider")
			SettingRow(c, "agents-max", "并发上限", func() {
				choices := []int{1, 2, 4, 6, 8, 10, 16, 32}
				idx := 0
				for i, v := range choices {
					if v == settings.MaxConcurrent {
						idx = i
						break
					}
				}
				segments := make([]Segment, len(choices))
				for i, v := range choices {
					segments[i] = Segment{Label: fmt.Sprint(v)}
				}
				Segmented(c, "agents-max-seg", &idx, segments, func(next int) {
					st.setSubagentMaxConcurrent(choices[next])
				})
			})
		})
		ui.Text(c, "同时运行的子代理数量，1–32。设置写入 "+settings.Path+"。").
			FontSize(uiFont(TypeFootnote)).
			TextColor(ThemeSecondaryText(c)).
			Padding(0, settingsRowPadX, 0, settingsRowPadX)

		if loading || busy {
			LoadingIndicator(c, "agents-loading", "", IconSM).
				Margin(Space3, settingsRowPadX, Space1, settingsRowPadX)
		}
		if errMsg != "" {
			ui.Text(c, errMsg).FontSize(uiFont(TypeBody)).TextColor(ThemeDanger(c)).
				Margin(Space3, settingsRowPadX, Space1, settingsRowPadX)
		}
		if writeErr != "" {
			ui.Text(c, writeErr).FontSize(uiFont(TypeBody)).TextColor(ThemeDanger(c)).
				Margin(Space3, settingsRowPadX, Space1, settingsRowPadX)
		}

		renderAgentsActions(c, st, agents)

		SectionHeading(c, "agents-list-title", "已配置")
		SectionCard(c, "agents-list-card", "", func() {
			renderAgentRows(c, st, agents, busy)
		})
	})

	renderAgentDialogs(c, st)
}

// renderAgentsSmallButton 渲染操作区的小按钮。
func renderAgentsSmallButton(c *ui.Context, key, label string, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).
		Label(label).
		Radius(RadiusSM).
		Padding(settingsBadgePadY, Space3).
		Background(ThemeOverlay(c, 0.06))
	{
		scale := motionPressScale(c, btn, "button-press-scale", btn.Pressed())
		btn.Scale(scale, scale)
	}
	if btn.Hovered() {
		btn.Background(ThemeHover(c))
	}
	if btn.Clicked() {
		onClick()
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(uiFont(TypeFootnote)).TextColor(ThemePrimaryText(c))
	})
}

// renderAgentsActions 渲染「子代理会话 / 打开配置目录 / 新建 Agent」三个入口。
func renderAgentsActions(c *ui.Context, st *SettingsState, agents []resources.Agent) {
	ui.Row(c.Key("agents-actions")).
		AlignItems(ui.Center).
		Gap(Space2).
		Padding(Space3, settingsRowPadX, 0, settingsRowPadX).
		Children(func() {
			renderAgentsSmallButton(c, "agents-btn-sessions", "子代理会话", st.openSubagentSessions)
			renderAgentsSmallButton(c, "agents-btn-open-dir", "打开配置目录", func() {
				openDirectoryPath(subagentAgentsDir())
			})
			renderAgentsSmallButton(c, "agents-btn-new", "新建 Agent", st.openNewAgentDialog)
			ui.Spacer(c)
			ui.Text(c, fmt.Sprintf("%d 个 Agent", len(agents))).
				FontSize(uiFont(TypeFootnote)).
				TextColor(ThemeSecondaryText(c))
		})
}

// renderAgentRows 渲染已配置列表：内置 profile 只有只读查看与启停，磁盘 profile 可编辑删除。
func renderAgentRows(c *ui.Context, st *SettingsState, agents []resources.Agent, busy bool) {
	if len(agents) == 0 {
		EmptyState(c, EmptyStateProps{
			Key: "agents-empty", Title: "还没有子代理配置",
			Description: "新建一个 Agent，或把 markdown 放进 " + subagentAgentsDir(), Compact: true,
		}).Height(120).Margin(settingsRowPadY, settingsRowPadX)
		return
	}
	for i, agent := range agents {
		if i > 0 {
			renderSettingsDivider(c, fmt.Sprintf("agents-divider-%d", i))
		}
		a := agent
		key := fmt.Sprintf("agents-row-%d-%s", i, a.Name)
		ui.Row(c.Key(key)).
			Padding(settingsRowPadY, settingsRowPadX).
			Gap(Space3).
			AlignItems(ui.Center).
			Children(func() {
				ui.Icon(c, IconBot()).Size(IconSM, IconSM).TextColor(ThemeSecondaryText(c)).Shrink(0)
				ui.Column(c.Key(key + "-info")).Grow(1).Gap(Space0).Children(func() {
					name := a.Name
					if a.Builtin && a.Display != "" {
						name = a.Display + " · " + a.Name
					}
					ui.Text(c, name).FontSize(uiFont(TypeProse)).FontWeight(500).
						TextColor(ThemePrimaryText(c)).SingleLine()
					ui.Text(c, agentSubtitle(a)).FontSize(uiFont(TypeFootnote)).
						TextColor(ThemeSecondaryText(c)).SingleLine()
				})
				if a.Builtin {
					renderAgentsSmallButton(c, key+"-view", "查看", func() { st.viewBuiltinAgent(a) })
					on := a.Enabled
					Switch(c, key+"-switch", &on, "启用 "+a.Name, func(v bool) {
						st.toggleBuiltinAgent(a.Name, v)
					})
					return
				}
				renderAgentsSmallButton(c, key+"-edit", "编辑", func() { st.openAgentEditor(a) })
				renderAgentsSmallButton(c, key+"-delete", "删除", func() { st.askDeleteSubagent(a) })
			})
	}
}

// agentSubtitle 拼出列表副标题：来源、模型与描述。
func agentSubtitle(a resources.Agent) string {
	var parts []string
	if a.Source != "" {
		parts = append(parts, a.Source)
	}
	if a.Model != "" {
		parts = append(parts, a.Model)
	}
	if a.Description != "" {
		parts = append(parts, a.Description)
	}
	return strings.Join(parts, " · ")
}

// renderAgentDialogs 一次只渲染真正打开的那个对话框。
func renderAgentDialogs(c *ui.Context, st *SettingsState) {
	renderAgentNewDialog(c, st)
	renderAgentEditDialog(c, st)
	renderAgentViewDialog(c, st)
	renderAgentDeleteDialog(c, st)
	renderAgentSessionsDialog(c, st)
}

// renderAgentNewDialog 新建 Agent：名字写成 markdown frontmatter，文件落在 <agentDir>/agents。
func renderAgentNewDialog(c *ui.Context, st *SettingsState) {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	open := page.newAgentOpen
	st.mu.Unlock()
	if !open {
		modalDragReset("agent-new")
		return
	}
	name := st.cachedNewAgentName()
	RenderConfirmDialog(c, ConfirmDialog{
		Key: "agent-new", Open: true, Tone: ConfirmSafe,
		Title: "新建 Agent", Body: "将创建 " + subagentAgentsDir() + " 下的 markdown 文件。",
		ConfirmLabel: "创建", CancelLabel: "取消",
		Footer: func() {
			ui.Column(c.Key("agent-new-name-wrap")).Gap(Space1).Padding(0, Space5, Space4, Space5).Children(func() {
				ui.Text(c, "名称").FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))
				TextField(c, TextFieldProps{
					Key: "agent-new-name", Value: &name, Placeholder: "例如 code-reviewer",
					FillWidth: true, AutoFocus: true, OnChange: st.setNewAgentName,
				})
			})
		},
		OnConfirm: func() { st.saveNewAgent(st.cachedNewAgentName()) },
		OnCancel: func() {
			st.mu.Lock()
			st.subagentsPage.newAgentOpen = false
			st.mu.Unlock()
			st.invalidate()
		},
	})
}

// renderAgentEditDialog 编辑磁盘 profile 的 markdown 正文。
func renderAgentEditDialog(c *ui.Context, st *SettingsState) {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	agent := page.editAgent
	st.mu.Unlock()
	if agent == nil {
		modalDragReset("agent-edit")
		return
	}
	body := st.cachedEditBody()
	RenderConfirmDialog(c, ConfirmDialog{
		Key: "agent-edit", Open: true, Tone: ConfirmSafe,
		Title: "编辑 Agent", Body: agent.Name + " · " + agent.Path,
		ConfirmLabel: "保存", CancelLabel: "取消",
		Footer: func() {
			ui.Column(c.Key("agent-edit-body-wrap")).Gap(Space1).Padding(0, Space5, Space4, Space5).Children(func() {
				ui.Text(c, "Markdown 正文").FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))
				TextField(c, TextFieldProps{
					Key: "agent-edit-body", Value: &body, Multiline: true,
					MinLines: 10, MaxLines: 18, FillWidth: true,
					OnChange: st.setEditBody,
				})
			})
		},
		OnConfirm: st.saveAgentEditor,
		OnCancel: func() {
			st.mu.Lock()
			if st.subagentsPage != nil {
				st.subagentsPage.editAgent = nil
			}
			st.mu.Unlock()
			st.invalidate()
		},
	})
}

// renderAgentViewDialog 只读查看内置 profile 的提示词与工具。
func renderAgentViewDialog(c *ui.Context, st *SettingsState) {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	agent := page.viewAgent
	st.mu.Unlock()
	if agent == nil {
		modalDragReset("agent-view")
		return
	}
	detail := []string{
		"名称：" + agent.Name,
		"工具：" + strings.Join(agent.Tools, ", "),
		"系统提示词：",
		agent.Prompt,
	}
	RenderConfirmDialog(c, ConfirmDialog{
		Key: "agent-view", Open: true, Tone: ConfirmNotice,
		Title: agent.Display, Body: agent.Description, Detail: detail,
		ConfirmLabel: "知道了",
		OnConfirm: func() {
			st.mu.Lock()
			if st.subagentsPage != nil {
				st.subagentsPage.viewAgent = nil
			}
			st.mu.Unlock()
			st.invalidate()
		},
	})
}

// renderAgentDeleteDialog 删除磁盘 profile 前的二次确认。
func renderAgentDeleteDialog(c *ui.Context, st *SettingsState) {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	agent := page.deleteAgent
	st.mu.Unlock()
	if agent == nil {
		modalDragReset("agent-delete")
		return
	}
	RenderConfirmDialog(c, ConfirmDialog{
		Key: "agent-delete", Open: true, Tone: ConfirmDanger,
		Title: "删除 Agent", Body: fmt.Sprintf("将删除 %s。", agent.Path),
		ConfirmLabel: "删除", CancelLabel: "取消",
		OnConfirm: st.confirmDeleteSubagent,
		OnCancel: func() {
			st.mu.Lock()
			if st.subagentsPage != nil {
				st.subagentsPage.deleteAgent = nil
			}
			st.mu.Unlock()
			st.invalidate()
		},
	})
}

// renderAgentSessionsDialog 子代理会话的降级提示：pigo 没有会话面板，改为列目录与已配置 Agent。
func renderAgentSessionsDialog(c *ui.Context, st *SettingsState) {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	open := page.sessionsOpen
	agents := append([]resources.Agent(nil), page.agents...)
	st.mu.Unlock()
	if !open {
		modalDragReset("agent-sessions")
		return
	}
	detail := []string{"目录：" + subagentAgentsDir()}
	for _, a := range agents {
		detail = append(detail, "· "+a.Name)
	}
	RenderConfirmDialog(c, ConfirmDialog{
		Key: "agent-sessions", Open: true, Tone: ConfirmSafe,
		Title:        "子代理会话",
		Body:         "当前客户端没有移植子代理会话面板，这里改为打开 pi 的 agents 目录并列出已配置的 Agent。",
		Detail:       detail,
		ConfirmLabel: "打开 agents 目录", CancelLabel: "取消",
		OnConfirm: func() { openDirectoryPath(subagentAgentsDir()) },
		OnCancel: func() {
			st.mu.Lock()
			if st.subagentsPage != nil {
				st.subagentsPage.sessionsOpen = false
			}
			st.mu.Unlock()
			st.invalidate()
		},
	})
}
