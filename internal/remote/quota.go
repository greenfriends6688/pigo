package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"pigo/internal/remote/wire"
)

// providerLabel 返回 provider 的展示名。
func providerLabel(provider string) string {
	if provider == "" {
		return provider
	}
	return strings.ToUpper(provider[:1]) + provider[1:]
}

// quotaPeriodFromWindow 推断额度窗口的周期标记（5h、7d、1d、30d）：
// 先按窗口 ID 映射，ID 认不出时再按标题文本推断，都认不出返回 nil。
func quotaPeriodFromWindow(id, label string) *string {
	lowerID := strings.ToLower(strings.TrimSpace(id))
	switch lowerID {
	case "five_hour", "session":
		return stringPtr("5h")
	case "seven_day", "weekly_all":
		return stringPtr("7d")
	}
	if strings.HasPrefix(lowerID, "weekly") || strings.HasPrefix(lowerID, "seven_day") {
		return stringPtr("7d")
	}
	text := strings.ToLower(label)
	switch {
	case strings.Contains(text, "5-hour"), strings.Contains(text, "5h"), strings.Contains(text, "5 小时"):
		return stringPtr("5h")
	case strings.Contains(text, "weekly"), strings.Contains(text, "week"), strings.Contains(text, "7d"),
		strings.Contains(text, "7-day"), strings.Contains(text, "周"):
		return stringPtr("7d")
	case strings.Contains(text, "daily"), strings.Contains(text, "1d"), strings.Contains(text, "日"):
		return stringPtr("1d")
	case strings.Contains(text, "monthly"), strings.Contains(text, "30d"), strings.Contains(text, "月"):
		return stringPtr("30d")
	}
	return nil
}

// splitQuotaAccount 把窗口拆成「所属账号」与「去掉账号前缀的窗口名」：
// 优先采用数据源给出的账号，否则按「 · 」切分标题，首段含 @ 时视为账号。
// 语义与 internal/ui/composer_usage_panel.go 的 quotaWindowAccount 一致。
func splitQuotaAccount(account, label string) (acct, title string) {
	label = strings.TrimSpace(label)
	if acct = strings.TrimSpace(account); acct != "" {
		title = strings.TrimSpace(strings.TrimPrefix(label, acct+" · "))
		return acct, title
	}
	if key, rest, ok := strings.Cut(label, " · "); ok && strings.Contains(key, "@") {
		return strings.TrimSpace(key), strings.TrimSpace(rest)
	}
	return "", label
}

// quotaWindowInput 是分账号归组前的单个额度窗口。
type quotaWindowInput struct {
	Account     string
	ID          string
	Label       string
	Period      *string
	UsedPercent float64
	ResetsAt    *string
	Active      bool
	Disabled    bool
	Source      string
	Plan        string
	Display     string
	Text        bool
	Unlimited   bool
	Balance     *float64
	Unit        string
	ReadAt      *string
}

// quotaBudgetsByAccount 按账号把窗口拆成多条 budget，账号与窗口都保持首次出现的顺序；
// 只有一个账号（或没有账号）时只产出一条与 base 相同的 budget。
func quotaBudgetsByAccount(base wire.RemoteQuotaBudget, windows []quotaWindowInput) []wire.RemoteQuotaBudget {
	budgets := make([]wire.RemoteQuotaBudget, 0, 1)
	index := make(map[string]int, 1)
	for _, w := range windows {
		acct, title := splitQuotaAccount(w.Account, w.Label)
		i, ok := index[acct]
		if !ok {
			i = len(budgets)
			index[acct] = i
			b := base
			b.Windows = make([]wire.RemoteQuotaWindow, 0, len(windows))
			if acct != "" {
				b.Account = &acct
			}
			budgets = append(budgets, b)
		}
		window := wire.RemoteQuotaWindow{
			Period:      w.Period,
			Title:       title,
			Label:       title,
			UsedPercent: w.UsedPercent,
			ResetsAt:    w.ResetsAt,
			Account:     acct,
			Active:      w.Active,
			Disabled:    w.Disabled,
			Source:      w.Source,
			Plan:        w.Plan,
			Display:     w.Display,
			Text:        w.Text,
			Unlimited:   w.Unlimited,
			Balance:     w.Balance,
			Unit:        w.Unit,
			ReadAt:      w.ReadAt,
		}
		if w.ID != "" {
			window.ID = stringPtr(w.ID)
		}
		budgets[i].Windows = append(budgets[i].Windows, window)
	}
	return budgets
}

// quotaAccountTracker 记录每个 provider+账号最近一次看到的「窗口标题 → 已用百分比」快照
// 和额度变动时间，用于在同 provider 有多个账号、数据源又不给在用标记时推断在用账号。
// 语义与桌面端 internal/ui/composer_usage_panel.go 的 observeQuotaAccounts 保持一致。
type quotaAccountTracker struct {
	mu      sync.Mutex
	seen    map[string]map[string]float64 // key -> 窗口标题 -> 已用百分比
	changed map[string]time.Time          // key -> 额度变动时间
	// now 可在测试中替换，默认 time.Now。
	now func() time.Time
}

// quotaTrackers 按 MemoryBackend 存跟踪器，避免改动 MemoryBackend 结构体。
var quotaTrackers sync.Map // map[*MemoryBackend]*quotaAccountTracker

// quotaTracker 取（或首次创建）该 backend 的额度账号跟踪器。
func (b *MemoryBackend) quotaTracker() *quotaAccountTracker {
	if v, ok := quotaTrackers.Load(b); ok {
		return v.(*quotaAccountTracker)
	}
	v, _ := quotaTrackers.LoadOrStore(b, &quotaAccountTracker{
		seen:    make(map[string]map[string]float64),
		changed: make(map[string]time.Time),
		now:     time.Now,
	})
	return v.(*quotaAccountTracker)
}

// currentTime 取一次跟踪器的时钟读数；优先用测试替换的 now，否则用 time.Now。
// 同一次读取中所有账号必须共用同一个读数，否则后观察的账号会稍晚，首次读取会误判为
// 不同的变动时间。
func (t *quotaAccountTracker) currentTime() time.Time {
	t.mu.Lock()
	now := t.now
	t.mu.Unlock()
	if now == nil {
		now = time.Now
	}
	return now()
}

// observe 用一次结果更新某个 provider+账号的快照：第一次看到、或任一窗口的已用百分比
// 与上次不同，就把变动时间记为 at（同一次读取的所有账号共用同一个 at）；没变化则保留
// 原变动时间。
func (t *quotaAccountTracker) observe(provider, account string, used map[string]float64, at time.Time) {
	key := provider + "\x00" + account
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.seen == nil {
		t.seen = make(map[string]map[string]float64)
	}
	if t.changed == nil {
		t.changed = make(map[string]time.Time)
	}
	prev, seen := t.seen[key]
	if !seen || !maps.Equal(prev, used) {
		t.changed[key] = at
	}
	t.seen[key] = used
}

// changedAt 返回某账号额度的最近变动时间；从未变动过时为零值时间。
func (t *quotaAccountTracker) changedAt(provider, account string) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.changed[provider+"\x00"+account]
}

// markActiveQuotaAccounts 按 provider 分组处理带账号的 budget：先更新各账号的额度快照；
// 若该 provider 有至少两个账号且没有任何 budget 已带 Active 标记，就推断出在用账号并只给它
// 打上 Active。规则与桌面端 quotaInUseAccount 一致：取额度最近有变动的账号，变动时间相同
// （含首次读取）时取列表中的第一个；只有一个账号时不设置 Active。
func (b *MemoryBackend) markActiveQuotaAccounts(budgets []wire.RemoteQuotaBudget) {
	if len(budgets) == 0 {
		return
	}
	tracker := b.quotaTracker()
	// 同一次读取只取一次时间，所有账号共用，首次读取（并列）时才会取列表第一个。
	at := tracker.currentTime()
	providers := make([]string, 0, 1)
	byProvider := make(map[string][]int)
	marked := make(map[string]bool)
	for i := range budgets {
		budget := &budgets[i]
		if budget.Account == nil || *budget.Account == "" {
			continue
		}
		provider := budget.Provider
		if _, ok := byProvider[provider]; !ok {
			providers = append(providers, provider)
		}
		byProvider[provider] = append(byProvider[provider], i)
		if budget.Active != nil && *budget.Active {
			marked[provider] = true
		}
		if len(budget.Windows) == 0 {
			continue
		}
		used := make(map[string]float64, len(budget.Windows))
		for _, w := range budget.Windows {
			used[w.Title] = w.UsedPercent
		}
		tracker.observe(provider, *budget.Account, used, at)
	}
	for _, provider := range providers {
		indexes := byProvider[provider]
		if len(indexes) < 2 || marked[provider] {
			continue
		}
		chosen := -1
		var chosenAt time.Time
		for _, i := range indexes {
			seenAt := tracker.changedAt(provider, *budgets[i].Account)
			if seenAt.IsZero() {
				continue
			}
			if chosen < 0 || seenAt.After(chosenAt) {
				chosen, chosenAt = i, seenAt
			}
		}
		if chosen < 0 {
			chosen = indexes[0]
		}
		active := true
		budgets[chosen].Active = &active
		// 窗口级的 Active 与 budget 保持一致，供只读窗口列表的客户端使用。
		for j := range budgets[chosen].Windows {
			budgets[chosen].Windows[j].Active = true
		}
	}
}

// ComposerQuota 读取当前账号的本地额度缓存，不让上游网络故障阻塞会话。
// 同 provider 有多个账号时，推断出在用账号并给它打上 Active 标记。
func (b *MemoryBackend) ComposerQuota(ctx context.Context, p wire.RemoteComposerQuotaParams) (wire.RemoteComposerQuotaResult, error) {
	result, err := b.readComposerQuota(ctx, p)
	if err != nil {
		return result, err
	}
	b.markActiveQuotaAccounts(result.Budgets)
	return result, nil
}

// unknownQuotaResult 返回一条「额度不可用」的 budget：界面据此显示不可用，不回退到本机额度。
func unknownQuotaResult(provider, providerName string) wire.RemoteComposerQuotaResult {
	return wire.RemoteComposerQuotaResult{Budgets: []wire.RemoteQuotaBudget{{
		Provider:     provider,
		ProviderName: providerName,
		Role:         "lead",
		State:        "unknown",
		Windows:      make([]wire.RemoteQuotaWindow, 0),
	}}}
}

// readComposerQuota 组装 composer.quota 的 budgets，不处理在用账号标记。
// 产品只支持 pi，而 pi 的额度由 pi 自己的账号体系上报，这里不再从网关读取。
func (b *MemoryBackend) readComposerQuota(ctx context.Context, p wire.RemoteComposerQuotaParams) (wire.RemoteComposerQuotaResult, error) {
	b.mu.Lock()
	provider := b.defaultProvider

	if p.ThreadID != "" {
		td, ok := b.threads[p.ThreadID]
		if !ok {
			b.mu.Unlock()
			return wire.RemoteComposerQuotaResult{}, &wire.RPCError{
				Code:    wire.ErrCodeResourceNotFound,
				Message: fmt.Sprintf("thread %s not found", p.ThreadID),
			}
		}
		provider = td.summary.Provider
		if provider == "" {
			provider = b.defaultProvider
		}
	} else if p.ProjectID != "" {
		if _, ok := b.projects[p.ProjectID]; !ok {
			b.mu.Unlock()
			return wire.RemoteComposerQuotaResult{}, &wire.RPCError{
				Code:    wire.ErrCodeResourceNotFound,
				Message: fmt.Sprintf("project %s not found", p.ProjectID),
			}
		}
	}
	b.mu.Unlock()

	result := wire.RemoteComposerQuotaResult{
		Budgets: make([]wire.RemoteQuotaBudget, 0),
	}
	if provider == "pi" {
		// 额度读取能力已移除，界面显示为不可用。
		return unknownQuotaResult("pi", "Pi"), nil
	}
	return result, nil
}

// handleComposerQuota 校验参数并分发 composer.quota 请求。
func (d *Dispatcher) handleComposerQuota(ctx context.Context, params json.RawMessage, replySuccess func(any) *wire.Response, replyErr func(int, string) *wire.Response, replyWithBackendErr func(error) *wire.Response) *wire.Response {
	var p wire.RemoteComposerQuotaParams
	if err := decodeStrict(params, &p); err != nil {
		return replyErr(wire.InvalidParams, "Invalid params: "+err.Error())
	}

	hasThread := strings.TrimSpace(p.ThreadID) != ""
	hasProj := strings.TrimSpace(p.ProjectID) != ""
	if (hasThread && hasProj) || (!hasThread && !hasProj) {
		return replyErr(wire.InvalidParams, "Invalid params: 'composer.quota' requires exactly one of threadID or projectID UUID string")
	}

	if hasThread && !isValidUUID(p.ThreadID) {
		return replyErr(wire.InvalidParams, "Invalid params: 'threadID' must be a valid UUID")
	}
	if hasProj && !isValidUUID(p.ProjectID) {
		return replyErr(wire.InvalidParams, "Invalid params: 'projectID' must be a valid UUID")
	}

	mb, ok := d.memoryBackend()
	if !ok {
		return replyErr(wire.ErrCodeOperationRejected, "quota operations unavailable")
	}
	res, err := mb.ComposerQuota(ctx, p)
	if err != nil {
		return replyWithBackendErr(err)
	}
	return replySuccess(res)
}
