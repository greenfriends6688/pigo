// Package resources 负责发现 pi 的 skills 与 subagents，并编辑设置页接管的少量 frontmatter 键。
package resources

import "strings"

// BuiltinAgent 是 pi 自带的某个 subagent profile。它们存在于 SDK 中而非磁盘文件：
// 应用列出它们，是为了让 Agents 页面展示 Agent 工具已经可以启动哪些子代理；
// 它们的开关写的是 pi 的 disabledBuiltIns，而不是覆盖同名文件。
type BuiltinAgent struct {
	Name, Display, Description, Prompt string
	Tools                              []string
}

// BuiltinAgents 是 pi 的三个 profile，顺序与面板一致。
// prompt 与工具集来自 pi（pi-web 的 lib/subagents.ts）：应用不得改变子代理可以做的事。
var BuiltinAgents = []BuiltinAgent{
	{
		Name:        "general-purpose",
		Display:     "General purpose",
		Description: "Handle a focused implementation or investigation task",
		Prompt:      "Work autonomously on the delegated task. Keep the final answer concise and include important files, decisions, and remaining risks.",
		Tools:       []string{"read", "bash", "edit", "write", "grep", "find", "ls"},
	},
	{
		Name:        "explore",
		Display:     "Explore",
		Description: "Quickly inspect a codebase without modifying it",
		Prompt:      "Explore the codebase to answer the delegated question. Do not modify files. Report concrete findings with file paths and relevant symbols.",
		Tools:       []string{"read", "grep", "find", "ls"},
	},
	{
		Name:        "plan",
		Display:     "Plan",
		Description: "Design an implementation plan without modifying files",
		Prompt:      "Produce an implementation-ready plan for the delegated task. Inspect the repository as needed, do not modify files, and call out dependencies, risks, and verification steps.",
		Tools:       []string{"read", "grep", "find", "ls"},
	},
}

// Builtin 按名字（忽略大小写）返回 pi 的 profile。
func Builtin(name string) (BuiltinAgent, bool) {
	for _, a := range BuiltinAgents {
		if strings.EqualFold(a.Name, name) {
			return a, true
		}
	}
	return BuiltinAgent{}, false
}
