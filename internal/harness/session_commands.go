package harness

// 本文件定义直接操作底层 Agent 会话（而非跑一轮对话）的可选 Harness 扩展：
// 手动压缩上下文、按条目分叉/克隆、读取分支树等。目前只有 pi RPC 后端实现；
// 调用方一律通过类型断言探测，未实现时按「引擎不支持」处理。

import "context"

// SessionCommand 是一次底层会话命令的定位参数。
// SessionID 是 provider 自己的会话恢复 id（pi 为会话文件路径）；为空表示该会话还没有内容，
// 依赖会话存在的命令（压缩、分叉等）应直接报错而不是新建会话。
type SessionCommand struct {
	ThreadID  string
	SessionID string
	// WorkDir 是会话的工作目录；可为空（pi 会话文件自带 cwd）。
	WorkDir string
	// EntryID 是 fork 类命令的分叉点条目 id（provider 侧的条目 id，不是宿主消息 id）。
	EntryID string
	// CustomInstructions 是压缩命令的可选附加说明。
	CustomInstructions string
	// Name 是 set_session_name 的会话名。
	Name string
}

// CompactionResult 是手动压缩的结果摘要。
type CompactionResult struct {
	// Summary 是压缩生成的摘要正文（pi 返回；宿主时间线目前只展示 token 数）。
	Summary string
	// TokensBefore / EstimatedTokensAfter 是压缩前后的上下文 token 数；0 表示未知。
	TokensBefore         int64
	EstimatedTokensAfter int64
}

// ForkMessage 是 provider 返回的一条「可用于分叉的用户消息」：带 provider 侧条目 id。
type ForkMessage struct {
	EntryID string
	Text    string
}

// SessionSwitch 是分叉/克隆/切换会话后的会话文件变化：SessionID 是当前生效的会话 id，
// PreviousSessionID 是切换前 id（pi 的分叉会复制出一个新会话文件并就地切换）。
type SessionSwitch struct {
	PreviousSessionID string
	SessionID         string
}

// BranchNode 是分支树的一个节点：entry 级导航信息，不保留消息正文。
type BranchNode struct {
	ID string
	// Label 是 pi 侧解析出的条目标签，可能为空。
	Label string
	// Role 是消息条目的角色（user/assistant），非消息条目为空。
	Role string
	// Preview 是消息条目的正文预览（截断到短长度），非消息条目为空。
	Preview  string
	Children []*BranchNode
}

// BranchTree 是 get_tree 的最小化形状：根节点列表 + 当前叶子条目 id。
type BranchTree struct {
	LeafID string
	Roots  []*BranchNode
}

// SessionStats 是 pi 会话的统计数字（get_session_stats 的最小子集）。
type SessionStats struct {
	SessionID         string
	UserMessages      int64
	AssistantMessages int64
	ToolCalls         int64
	TotalMessages     int64
	InputTokens       int64
	OutputTokens      int64
	TotalTokens       int64
	CostUSD           float64
}

// SlashCommandInfo 是 provider 侧注册的斜杠命令（扩展命令、提示模板、技能）。
type SlashCommandInfo struct {
	Name        string
	Description string
	// Source 是来源类别：extension / prompt / skill。
	Source string
}

// ContextCompactor 是 Harness 的可选扩展：手动压缩指定会话的上下文。
// pi RPC 后端走 `compact` 请求；压缩结果随后会由 provider 以上下文压缩边界事件或
// 会话文件条目的形式体现，宿主负责把 token 数落到时间线。
type ContextCompactor interface {
	Compact(ctx context.Context, cmd SessionCommand) (CompactionResult, error)
}

// SessionForker 是 Harness 的可选扩展：按条目分叉 / 克隆会话并就地切换。
// pi 的 fork/clone 会把当前进程切换到复制出的新会话文件，原会话文件保持不变。
type SessionForker interface {
	// ForkMessages 返回可用于分叉定位的用户消息（provider 侧条目 id + 文本）。
	ForkMessages(ctx context.Context, cmd SessionCommand) ([]ForkMessage, error)
	// ForkAt 从指定条目处分叉（默认不含该条目）并切换，返回切换前后的会话 id。
	ForkAt(ctx context.Context, cmd SessionCommand) (SessionSwitch, error)
	// CloneAt 复制当前分支（叶子处）并切换，返回切换前后的会话 id。
	CloneAt(ctx context.Context, cmd SessionCommand) (SessionSwitch, error)
	// SwitchSession 把当前进程切回指定会话（用于分支导航「回到最新」）。
	SwitchSession(ctx context.Context, cmd SessionCommand) (SessionSwitch, error)
}

// BranchLister 是 Harness 的可选扩展：返回会话的分支树（分支点导航用）。
type BranchLister interface {
	BranchTree(ctx context.Context, cmd SessionCommand) (*BranchTree, error)
}

// SessionQuery 是 Harness 的可选扩展：pi 会话级的查询与命名命令。
type SessionQuery interface {
	// SessionStats 返回 provider 会话的统计数字。
	SessionStats(ctx context.Context, cmd SessionCommand) (*SessionStats, error)
	// SlashCommands 返回 provider 侧注册的斜杠命令。
	SlashCommands(ctx context.Context, cmd SessionCommand) ([]SlashCommandInfo, error)
}
