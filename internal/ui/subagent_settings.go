package pigoui

import (
	"os"
	"path/filepath"
	"strings"

	"pigo/internal/agentconf"
	"pigo/internal/resources"
)

// subagentPageState 是子代理设置页的状态与后台任务占位。
// 跟随 SettingsState 生命周期，读写在 st.mu 内；渲染函数只读缓存，不做任何文件 IO。
type subagentPageState struct {
	loaded   bool
	loading  bool
	busy     bool
	settings agentconf.SubagentSettings
	agents   []resources.Agent
	err      string
	writeErr string

	// 对话框状态：新建 Agent、编辑/查看 profile、删除确认、子代理会话降级提示。
	newAgentOpen bool
	newAgentName string
	editAgent    *resources.Agent
	editBody     string
	viewAgent    *resources.Agent
	deleteAgent  *resources.Agent
	sessionsOpen bool
}

// getSubagentsPageLocked 在 st.mu 内懒初始化页面状态。
func getSubagentsPageLocked(st *SettingsState) *subagentPageState {
	if st.subagentsPage == nil {
		st.subagentsPage = &subagentPageState{}
	}
	return st.subagentsPage
}

// 子代理文件 IO 统一用进程环境；home 取不到时交给 agentconf 自己回退。
func subagentEnv() map[string]string { return nil }

func subagentHome() string {
	home, _ := os.UserHomeDir()
	return home
}

// subagentAgentsDir 返回 <agentDir>/agents：pi 从该目录读取全局 agent profile。
func subagentAgentsDir() string {
	return filepath.Join(agentconf.AgentDir(subagentEnv(), subagentHome()), "agents")
}

// ensureSubagentsCurrent 在首帧进入子代理页时启动一次异步加载。
func (st *SettingsState) ensureSubagentsCurrent() {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	loaded, loading := page.loaded, page.loading
	st.mu.Unlock()
	if !loaded && !loading {
		st.loadSubagents()
	}
}

// loadSubagents 异步读取 agents/settings.json 与已配置的 profile，完成后只在锁内写缓存。
func (st *SettingsState) loadSubagents() {
	// currentProjectDir 自己会拿 st.mu，必须在加锁之前取。
	projectDir := st.currentProjectDir()
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	if page.loading {
		st.mu.Unlock()
		return
	}
	page.loading = true
	page.err = ""
	st.mu.Unlock()
	st.invalidate()

	go func() {
		env, home := subagentEnv(), subagentHome()
		settings := agentconf.ReadSubagentSettings(env, home)
		agents := resources.Agents(agentconf.AgentDir(env, home), projectDir, settings.DisabledBuiltIns)

		st.mu.Lock()
		current := st.subagentsPage
		if current == nil {
			st.mu.Unlock()
			return
		}
		current.loading = false
		current.loaded = true
		current.settings = settings
		current.agents = agents
		st.mu.Unlock()
		st.invalidate()
	}()
}

// runSubagentWrite 串行化写盘：页面关闭后到达的回调不再刷新缓存。
func (st *SettingsState) runSubagentWrite(operation func() error) {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	if page.busy {
		st.mu.Unlock()
		return
	}
	page.busy = true
	page.writeErr = ""
	st.mu.Unlock()
	st.invalidate()

	go func() {
		err := operation()
		st.mu.Lock()
		current := st.subagentsPage
		if current == nil {
			st.mu.Unlock()
			return
		}
		current.busy = false
		if err != nil {
			current.writeErr = err.Error()
		}
		st.mu.Unlock()
		if err == nil {
			st.loadSubagents()
		} else {
			st.invalidate()
		}
	}()
}

// setSubagentBuiltInEnabled 写内置子代理总开关 builtInEnabled。
func (st *SettingsState) setSubagentBuiltInEnabled(on bool) {
	st.runSubagentWrite(func() error {
		return agentconf.SetSubagentBuiltInEnabled(subagentEnv(), subagentHome(), on)
	})
}

// setSubagentMaxConcurrent 写并发上限 maxConcurrent（1–32）。
func (st *SettingsState) setSubagentMaxConcurrent(value int) {
	st.runSubagentWrite(func() error {
		return agentconf.SetSubagentMaxConcurrent(subagentEnv(), subagentHome(), value)
	})
}

// toggleBuiltinAgent 开关某个 pi 自带 profile：写 disabledBuiltIns，会话重连后生效。
func (st *SettingsState) toggleBuiltinAgent(name string, on bool) {
	st.runSubagentWrite(func() error {
		return agentconf.SetBuiltinDisabled(subagentEnv(), subagentHome(), name, !on)
	})
}

// openNewAgentDialog 打开新建 Agent 对话框。
func (st *SettingsState) openNewAgentDialog() {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	page.newAgentOpen = true
	page.newAgentName = "新 Agent"
	st.mu.Unlock()
	st.invalidate()
}

// saveNewAgent 把新 profile 写成 markdown，格式与 pi-web 的 agent 文件一致。
func (st *SettingsState) saveNewAgent(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		st.setToast("Agent 需要名字")
		return
	}
	path := filepath.Join(subagentAgentsDir(), safeAgentFileName(name)+".md")
	body := "---\nname: " + name + "\ndescription: \n---\n\n"
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	page.newAgentOpen = false
	st.mu.Unlock()
	st.runSubagentWrite(func() error {
		return resources.SaveAgent(path, body)
	})
}

// safeAgentFileName 把标题转成安全文件名：只留字母数字、连字符与下划线。
func safeAgentFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "agent"
	}
	return out
}

// cachedNewAgentName 返回新建对话框的输入缓存；渲染只读这份缓存。
func (st *SettingsState) cachedNewAgentName() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.subagentsPage == nil {
		return ""
	}
	return st.subagentsPage.newAgentName
}

// setNewAgentName 记录新建对话框的输入；输入框的 OnChange 在界面线程调用。
func (st *SettingsState) setNewAgentName(name string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if page := st.subagentsPage; page != nil {
		page.newAgentName = name
	}
}

// openAgentEditor 打开磁盘 profile 的编辑框；正文在 goroutine 里读取。
func (st *SettingsState) openAgentEditor(agent resources.Agent) {
	if agent.Path == "" {
		return
	}
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	page.editAgent = &agent
	page.editBody = ""
	st.mu.Unlock()
	go func() {
		body, err := resources.ReadAgent(agent.Path)
		st.mu.Lock()
		current := st.subagentsPage
		if current != nil && current.editAgent != nil && current.editAgent.Path == agent.Path {
			current.editBody = body
			if err != nil {
				current.writeErr = err.Error()
			}
		}
		st.mu.Unlock()
		st.invalidate()
	}()
}

// cachedEditBody 返回编辑框正文缓存。
func (st *SettingsState) cachedEditBody() string {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.subagentsPage == nil {
		return ""
	}
	return st.subagentsPage.editBody
}

// setEditBody 记录编辑框正文。
func (st *SettingsState) setEditBody(body string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if page := st.subagentsPage; page != nil {
		page.editBody = body
	}
}

// saveAgentEditor 把编辑框正文写回 profile 文件。
func (st *SettingsState) saveAgentEditor() {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	agent := page.editAgent
	body := page.editBody
	page.editAgent = nil
	st.mu.Unlock()
	if agent == nil {
		return
	}
	st.runSubagentWrite(func() error {
		return resources.SaveAgent(agent.Path, body)
	})
}

// askDeleteSubagent 弹出删除确认；内置 profile 没有磁盘文件，不接受删除。
func (st *SettingsState) askDeleteSubagent(agent resources.Agent) {
	if agent.Builtin || agent.Path == "" {
		return
	}
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	page.deleteAgent = &agent
	st.mu.Unlock()
	st.invalidate()
}

// confirmDeleteSubagent 在 goroutine 里删除文件，成功后刷新列表。
func (st *SettingsState) confirmDeleteSubagent() {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	agent := page.deleteAgent
	page.deleteAgent = nil
	st.mu.Unlock()
	if agent == nil {
		return
	}
	st.runSubagentWrite(func() error {
		return resources.DeleteAgent(agent.Path)
	})
}

// viewBuiltinAgent 打开内置 profile 的只读查看框。
func (st *SettingsState) viewBuiltinAgent(agent resources.Agent) {
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	page.viewAgent = &agent
	st.mu.Unlock()
	st.invalidate()
}

// openSubagentSessions 打开主窗口右侧栏的「子代理」页签，浏览只读会话转录。
func (st *SettingsState) openSubagentSessions() {
	if st.chat != nil {
		toggleSubagentPane(st.chat)
	}
	st.mu.Lock()
	page := getSubagentsPageLocked(st)
	page.sessionsOpen = false
	st.mu.Unlock()
	st.invalidate()
}
