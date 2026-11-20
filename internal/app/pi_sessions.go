// 本文件把 pi 自己写在 ~/.pi/agent/sessions（或 PI_CODING_AGENT_DIR）下的 jsonl
// 历史会话接进侧栏：后台扫描 + 只读缓存快照 + 采用为 pigo 线程后用 pi 继续。
package app

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"pigo/internal/remote"
	"pigo/internal/remote/wire"
	"pigo/internal/sessions"
	pigoui "pigo/internal/ui"
)

const (
	// 本地 pi 会话的展示上限：目录很大时只保留最近修改的这些，避免侧栏和内存被历史淹没。
	maxLocalPiSessions = 2000
	// 后台增量轮询间隔；RefreshIfChanged 靠 (size, mtime) 判断，未变化时不读文件内容。
	localPiScanInterval = 5 * time.Second
)

// PiSessionSource 实现 pigoui.LocalPiSource。
// 扫描在后台 goroutine 里跑，渲染只读 snapshot —— 不在 UI 帧里读磁盘。
type PiSessionSource struct {
	store   *sessions.Store
	backend *remote.MemoryBackend

	mu       sync.RWMutex
	snapshot []pigoui.LocalPiSession
	// 子代理会话快照单独一把锁：刷新在后台，渲染帧只读副本。
	subagentMu       sync.RWMutex
	subagentSnapshot []pigoui.SubagentSession
	// onChange 在快照更新后通知各窗口失效侧栏缓存；由 UI 注入，调用时不持 p.mu。
	onChange []func()

	cancel context.CancelFunc
	done   chan struct{}
}

// NewPiSessionSource 创建来源；agentDir 为空时按 PI_CODING_AGENT_DIR / ~/.pi/agent 解析。
func NewPiSessionSource(backend *remote.MemoryBackend, agentDir string) *PiSessionSource {
	if agentDir == "" {
		agentDir = sessions.DefaultAgentDir()
	}
	return &PiSessionSource{
		store:   sessions.NewStore(agentDir),
		backend: backend,
		done:    make(chan struct{}),
	}
}

// Start 启动后台扫描：先加载磁盘索引快速给出首帧，再做一次全量刷新，
// 之后每 localPiScanInterval 增量检查一次。ctx 取消时退出。
func (p *PiSessionSource) Start(ctx context.Context) {
	if p == nil {
		return
	}
	if err := p.store.LoadCache(); err != nil {
		log.Printf("加载 pi 会话索引缓存失败: %v", err)
	}
	p.rebuildSnapshot()
	// 源包的 LoadCache 会把当前目录签名记成「已同步」，首次没有索引文件时
	// RefreshIfChanged 不会再扫描；因此首次必须显式做一次全量 Refresh。
	_, statErr := os.Stat(p.store.IndexPath())
	firstFullScan := statErr != nil
	runCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	go func() {
		defer close(p.done)
		if firstFullScan {
			p.refreshFull()
		} else {
			p.refreshOnce()
		}
		ticker := time.NewTicker(localPiScanInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				p.refreshOnce()
			}
		}
	}()
}

// Stop 取消后台扫描并等待退出；在关闭 store 之前调用。
func (p *PiSessionSource) Stop() {
	if p == nil || p.cancel == nil {
		return
	}
	p.cancel()
	<-p.done
}

// refreshFull 首次没有索引文件时做一次全量扫描并落盘缓存。
func (p *PiSessionSource) refreshFull() {
	if err := p.store.Refresh(); err != nil {
		log.Printf("首次扫描本地 pi 会话失败: %v", err)
		return
	}
	p.rebuildSnapshot()
	for _, w := range p.store.LastWarnings() {
		log.Printf("跳过损坏的 pi 会话: %s", w)
	}
}

// refreshOnce 做一次增量刷新：只有 (path,size,mtime) 变化的 jsonl 会被重新解析。
func (p *PiSessionSource) refreshOnce() {
	changed, err := p.store.RefreshIfChanged()
	if err != nil {
		log.Printf("刷新本地 pi 会话索引失败: %v", err)
		return
	}
	if changed {
		p.rebuildSnapshot()
		// 只在真正重新解析过后记警告，避免每 5 秒重复刷同一批坏文件。
		for _, w := range p.store.LastWarnings() {
			log.Printf("跳过损坏的 pi 会话: %s", w)
		}
	}
}

// rebuildSnapshot 把 store 缓存映射到只读快照，按修改时间倒序并截断到上限。
func (p *PiSessionSource) rebuildSnapshot() {
	infos := p.store.List()
	sort.Slice(infos, func(i, j int) bool { return infos[i].Modified.After(infos[j].Modified) })
	if len(infos) > maxLocalPiSessions {
		infos = infos[:maxLocalPiSessions]
	}
	items := make([]pigoui.LocalPiSession, 0, len(infos))
	for _, info := range infos {
		// 子会话/侧聊归右侧「子代理」面板，不在「本地 Pi 历史」里重复展示。
		if info.ParentSession != "" || info.Side {
			continue
		}
		// 已被采用的会话已经有 pigo 线程，不再在本地段重复展示。
		if p.backend != nil {
			if _, ok := p.backend.PiSessionThread(info.Path); ok {
				continue
			}
		}
		projectKey := info.ProjectKey
		if projectKey == "" {
			projectKey = info.Cwd
		}
		items = append(items, pigoui.LocalPiSession{
			ID:           pigoui.LocalPiID(info.Path),
			Path:         info.Path,
			Title:        localPiTitle(info),
			Preview:      info.Preview,
			Cwd:          info.Cwd,
			ProjectKey:   projectKey,
			ProjectTitle: localPiProjectTitle(info.Cwd, projectKey),
			UpdatedAt:    info.Modified,
		})
	}
	p.rebuildSubagentSnapshot()
	p.mu.Lock()
	p.snapshot = items
	notify := make([]func(), len(p.onChange))
	copy(notify, p.onChange)
	p.mu.Unlock()
	for _, fn := range notify {
		fn()
	}
}

// AddOnChange 注册快照更新回调，供每个聊天窗口在后台扫描到新会话后重建侧栏。
func (p *PiSessionSource) AddOnChange(fn func()) {
	p.mu.Lock()
	p.onChange = append(p.onChange, fn)
	p.mu.Unlock()
}

// localPiTitle 决定侧栏标题：pi 写入的会话名优先，其次首条用户消息首行，最后是文件名。
func localPiTitle(info sessions.Info) string {
	if name := strings.TrimSpace(info.Name); name != "" {
		return firstLine(name)
	}
	if msg := strings.TrimSpace(info.FirstMessage); msg != "" {
		return firstLine(msg)
	}
	base := filepath.Base(info.Path)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

// localPiProjectTitle 从 cwd 取项目显示名（最后一段路径），空 cwd 回退到分组键。
func localPiProjectTitle(cwd, key string) string {
	normalized := strings.TrimRight(strings.ReplaceAll(cwd, "\\", "/"), "/")
	if i := strings.LastIndexByte(normalized, '/'); i >= 0 {
		normalized = normalized[i+1:]
	}
	if normalized != "" {
		return normalized
	}
	return key
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// LocalPiSessions 返回快照副本；调用方可以随意持有/修改，不影响后台扫描。
func (p *PiSessionSource) LocalPiSessions() []pigoui.LocalPiSession {
	if p == nil {
		return nil
	}
	p.mu.RLock()
	out := make([]pigoui.LocalPiSession, len(p.snapshot))
	copy(out, p.snapshot)
	p.mu.RUnlock()
	return out
}

// LocalPiMessages 从 jsonl 直接读消息：这是 Client.History 之外的最小补充接口。
// 走结构化分支切片读取（比旧版 ReadMessages 多保留思考与工具调用），角色与
// pigoui.Message 的约定一致（thinking → reasoning）。
func (p *PiSessionSource) LocalPiMessages(path string) ([]pigoui.Message, error) {
	var warnings []string
	page, err := sessions.ReadAll(path, &warnings)
	for _, w := range warnings {
		log.Printf("读取 pi 会话消息时跳过坏行: %s: %s", path, w)
	}
	if err != nil {
		return nil, err
	}
	out := make([]pigoui.Message, 0, len(page.Messages))
	for _, m := range page.Messages {
		out = append(out, piMessageToUI(m))
	}
	return out, nil
}

// piMessageToUI 把 sessions 的结构化消息映射为界面消息。
// 思考消息在界面侧约定为 Role "reasoning"（子代理面板与时间线按此渲染）。
func piMessageToUI(m sessions.Message) pigoui.Message {
	role := m.Role
	switch m.Kind {
	case "thinking":
		role = "reasoning"
	case "compaction":
		// 界面侧压缩边界的 Kind 约定（与 remote 侧 appendSystemMessage 一致）。
		role = "system"
		m.Kind = "context_compacted"
	}
	return pigoui.Message{
		ID:              m.ID,
		Role:            role,
		Kind:            m.Kind,
		Text:            m.Text,
		CreatedAt:       m.CreatedAt,
		TurnIndex:       m.TurnIndex,
		ToolName:        m.ToolName,
		ToolInput:       m.ToolInput,
		ToolCompletedAt: m.ToolCompletedAt,
	}
}

// OpenLocalPi 把 jsonl 会话采用为 pigo 线程：历史从 jsonl 读出并镜像进 pigo，
// 线程 sessionID 仍是 jsonl 路径，pi 下一轮用 --session 继续写同一个文件。
//
// 采用时导入「激活分支切片」并保留结构：thinking 块 → thinking 消息，toolCall
// 与 toolResult 配对 → 带 ToolName/ToolInput 的 tool 消息，compaction 条目 →
// 压缩边界消息；不再是从前那种每条 8000 rune 的扁平文本。文件可能正被 pi 并发
// 追加，读取本身容忍坏行与 torn 尾行，这里不做整文件校验。
func (p *PiSessionSource) OpenLocalPi(ctx context.Context, path string) (string, error) {
	if p == nil || p.backend == nil {
		return "", os.ErrInvalid
	}
	info, ok := p.store.Info(path)
	if !ok {
		return "", os.ErrNotExist
	}
	wireMsgs, err := p.structuralPiHistory(path)
	if err != nil {
		return "", err
	}
	tid, err := p.backend.AdoptPiSession(ctx, path, info.Cwd, localPiTitle(info), wireMsgs)
	if err == nil {
		// 已采用的会话从「本地 Pi 历史」移到「Pigo 会话」，不再重复展示。
		p.rebuildSnapshot()
	}
	return tid, err
}

// structuralPiHistory 读取整个 jsonl 的激活分支切片并映射成 wire 消息（时间正序）。
// 会话最后一刻被 pi 追加的新条目按文件现状读取，容忍坏行与 torn 尾行。
func (p *PiSessionSource) structuralPiHistory(path string) ([]wire.ThreadMessage, error) {
	var warnings []string
	page, err := sessions.ReadAll(path, &warnings)
	for _, w := range warnings {
		log.Printf("采用 pi 会话时跳过坏行: %s: %s", path, w)
	}
	if err != nil {
		return nil, err
	}
	wireMsgs := make([]wire.ThreadMessage, 0, len(page.Messages))
	for _, m := range page.Messages {
		wireMsgs = append(wireMsgs, piMessageToWire(m))
	}
	return wireMsgs, nil
}

// piMessageToWire 把 sessions 的结构化消息映射成 wire.ThreadMessage。
// Kind 采用 harness 侧约定：thinking / context_compacted / tool。
func piMessageToWire(m sessions.Message) wire.ThreadMessage {
	msg := wire.ThreadMessage{
		ID:        m.ID,
		Role:      m.Role,
		Text:      m.Text,
		CreatedAt: m.CreatedAt,
		TurnIndex: m.TurnIndex,
	}
	switch m.Kind {
	case "thinking":
		msg.Role = "assistant"
		kind := "thinking"
		msg.Kind = &kind
	case "compaction":
		msg.Role = "system"
		kind := "context_compacted"
		msg.Kind = &kind
	default:
		if m.Role == "tool" {
			kind := "tool"
			msg.Kind = &kind
			name, input, status, completedAt := m.ToolName, m.ToolInput, "completed", m.ToolCompletedAt
			msg.ToolName, msg.ToolInput, msg.ToolCompletedAt = &name, &input, &completedAt
			if m.IsError {
				status = "failed"
			}
			msg.ToolStatus = &status
		}
	}
	return msg
}
