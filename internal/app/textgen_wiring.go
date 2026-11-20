package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"pigo/internal/config"
	"pigo/internal/remote"
	"pigo/internal/remote/wire"
	"pigo/internal/textgen"
)

// DefaultThreadTitle mcode 现有的新会话默认标题。
const DefaultThreadTitle = "新会话"

// IsDefaultTitle 判断指定标题是否仍为默认标题（纯函数，供单元测试验证）。
func IsDefaultTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || t == DefaultThreadTitle
}

var (
	autoTitleAttemptedMu sync.Mutex
	autoTitleAttempted   = make(map[string]bool)
)

// HasAttemptedAutoTitle 检查并记录该会话是否已尝试过自动生成标题。
// 若已尝试过返回 true，未尝试过则记录后返回 false。
func HasAttemptedAutoTitle(threadID string) bool {
	autoTitleAttemptedMu.Lock()
	defer autoTitleAttemptedMu.Unlock()
	if autoTitleAttempted[threadID] {
		return true
	}
	autoTitleAttempted[threadID] = true
	return false
}

// autoTitleAttemptedCheck 只读地判断该会话是否已尝试过自动生成标题（不登记）。
func autoTitleAttemptedCheck(threadID string) bool {
	autoTitleAttemptedMu.Lock()
	defer autoTitleAttemptedMu.Unlock()
	return autoTitleAttempted[threadID]
}

// ResetAutoTitleAttempted 供测试重置指定会话的尝试状态。
func ResetAutoTitleAttempted(threadID string) {
	autoTitleAttemptedMu.Lock()
	defer autoTitleAttemptedMu.Unlock()
	delete(autoTitleAttempted, threadID)
}

// autoTitleInput 是自动标题生成所需的输入：首条用户消息、附件名与首条助手答复。
type autoTitleInput struct {
	firstUserMsg string
	attachments  []string
	firstReply   string
}

// empty 表示既没有用户文本也没有附件，无法据此生成标题。
func (in autoTitleInput) empty() bool {
	return strings.TrimSpace(in.firstUserMsg) == "" && len(in.attachments) == 0
}

// collectAutoTitleInput 从会话历史里取首条用户消息（含附件名）与首条助手答复，
// assistantText 非空时优先作为首条答复（避免等历史回写）。
// 转发会话的上下文导言（continuation）仅在底层组装 harnessPrompt 时送入模型，不写入 ThreadMessage，
// 因此历史中的首条 user 消息即为用户自身在当前会话的提问，无需额外过滤。
func collectAutoTitleInput(hist wire.HistoryPage, assistantText string) autoTitleInput {
	in := autoTitleInput{firstReply: strings.TrimSpace(assistantText)}
	userSeen := false
	for _, m := range hist.Messages {
		if m.Role == "user" && !userSeen {
			userSeen = true
			in.firstUserMsg = m.Text
			for _, ref := range m.Media {
				in.attachments = append(in.attachments, ref.Name)
			}
		}
		if m.Role == "assistant" && in.firstReply == "" {
			in.firstReply = m.Text
		}
	}
	return in
}

// localThreadTitleMaxRunes 是本地自动标题的长度上限：24 个字符（按 rune 计），
// 超出时保留前 23 个字符并补省略号。
const localThreadTitleMaxRunes = 24

// localThreadTitle 用首条用户消息在本地生成会话标题：去掉围栏代码块与换行，
// 把连续空白压成一个空格，再按 rune 截断到 24 个字符。全程不调用模型。
func localThreadTitle(text string) string {
	text = stripFencedCodeBlocks(text)
	var b strings.Builder
	for _, r := range text {
		switch r {
		case '\n', '\r', '\t':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	combined := strings.Join(strings.Fields(b.String()), " ")
	if combined == "" {
		return ""
	}
	runes := []rune(combined)
	if len(runes) <= localThreadTitleMaxRunes {
		return combined
	}
	head := strings.TrimSpace(string(runes[:localThreadTitleMaxRunes-1]))
	head = strings.TrimRight(head, "。！？；：，、,.!?;:")
	return head + "…"
}

// stripFencedCodeBlocks 去掉 Markdown 围栏代码块（``` 或 ~~~），避免标题里出现整段代码。
func stripFencedCodeBlocks(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	inBlock := false
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inBlock = !inBlock
			continue
		}
		if !inBlock {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// shouldUseLocalThreadTitle 判断当前标题是否仍由系统自动派生、可以被本地标题替换（纯函数）。
// 只认三种情况：空/默认占位标题、后端首轮本地截取的标题、本次本地截断生成的标题。
// 其余标题一律视为用户手动改过或由别处定下，不再覆盖。
func shouldUseLocalThreadTitle(title, firstUserMsg string) bool {
	cur := strings.TrimSpace(title)
	if IsDefaultTitle(cur) {
		return true
	}
	if strings.TrimSpace(firstUserMsg) == "" {
		return false
	}
	return cur == remote.ThreadTitleFromText(firstUserMsg) || cur == localThreadTitle(firstUserMsg)
}

// TriggerAutoTitle 在后台异步为首轮结束后的会话生成标题。
// 标题完全由首条用户消息在本地截断得到，不调用模型、不产生 token 成本；
// 判定与写回都在 goroutine 内完成，不阻塞回复流。每个会话最多真正尝试一次，
// 标题已被用户手动改过时静默保持原样。
func TriggerAutoTitle(ctx context.Context, backend *remote.MemoryBackend, dataDir, threadID, assistantText string) {
	if backend == nil || threadID == "" {
		return
	}
	if autoTitleAttemptedCheck(threadID) {
		return
	}

	go func() {
		th, err := backend.GetThread(ctx, threadID)
		if err != nil {
			return
		}
		hist, err := backend.ThreadHistory(ctx, wire.HistoryParams{ThreadID: threadID})
		if err != nil {
			return
		}
		in := collectAutoTitleInput(hist, assistantText)
		if in.empty() {
			// 首条消息还没落库，不登记，后续事件再试。
			return
		}
		if !shouldUseLocalThreadTitle(th.Title, in.firstUserMsg) {
			return
		}
		title := localThreadTitle(in.firstUserMsg)
		if title == "" || IsDefaultTitle(title) {
			return
		}
		// 抢占本会话唯一的一次自动命名机会，避免并发重复写标题。
		if HasAttemptedAutoTitle(threadID) {
			return
		}
		// 生成期间用户可能手动改过标题，写回前再确认一次，避免覆盖手动命名。
		cur, err := backend.GetThread(context.Background(), threadID)
		if err != nil {
			return
		}
		if !shouldUseLocalThreadTitle(cur.Title, in.firstUserMsg) {
			return
		}
		if strings.TrimSpace(cur.Title) == title {
			return
		}
		_, _ = backend.UpdateThread(context.Background(), wire.ThreadUpdateParams{
			ThreadID: threadID,
			Title:    &title,
		})
	}()
}

// autoTitleGenerateText 是自动标题专用的文本生成入口，默认直接用 generateText，测试可替换以免拉起真实模型。
var autoTitleGenerateText = generateText

// generateAutoTitle 用一次性文本生成模型产出会话标题。
// 模型选择与 Git 提交信息生成完全共用（见 textgenModelSelection）；
// 无可用输入或清洗后为空/默认标题时返回空串。
func generateAutoTitle(ctx context.Context, dataDir string, in autoTitleInput) (string, error) {
	if in.empty() {
		return "", nil
	}

	cfg, err := config.Load(dataDir)
	if err != nil {
		cfg = config.Defaults()
	}
	config.ApplyEnv(&cfg, os.LookupEnv)

	// 与 Git 提交信息生成共用同一个模型配置，
	// 模型未配置或调用失败时由调用方静默回退到原标题。
	provider, model, effort := textgenModelSelection(cfg)

	prompt := textgen.TitlePromptWithAttachments(in.firstUserMsg, in.firstReply, in.attachments)
	genCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()

	genCtx = withTextgenGlobalSelection(genCtx, cfg)
	out, err := autoTitleGenerateText(genCtx, cfg, config.NewSecretStore("pigo"), provider, model, effort, prompt)
	if err != nil {
		return "", err
	}

	cleaned := textgen.CleanTitle(out)
	if IsDefaultTitle(cleaned) {
		return "", nil
	}
	return cleaned, nil
}

// RegenerateTitle 同步重新生成会话标题并写回，无视“已尝试过”标记；返回新标题。
func RegenerateTitle(ctx context.Context, backend *remote.MemoryBackend, dataDir, threadID string) (string, error) {
	if backend == nil || threadID == "" {
		return "", errors.New("title regeneration: backend or threadID missing")
	}
	if _, err := backend.GetThread(ctx, threadID); err != nil {
		return "", err
	}
	hist, err := backend.ThreadHistory(ctx, wire.HistoryParams{ThreadID: threadID})
	if err != nil {
		return "", err
	}
	ctx = withThreadTextgenNotice(ctx, backend, threadID)
	title, err := generateAutoTitle(ctx, dataDir, collectAutoTitleInput(hist, ""))
	if err != nil {
		return "", err
	}
	if title == "" {
		return "", errors.New("title regeneration: no usable title generated")
	}
	if _, err := backend.UpdateThread(ctx, wire.ThreadUpdateParams{ThreadID: threadID, Title: &title}); err != nil {
		return "", err
	}
	return title, nil
}

func withThreadTextgenNotice(ctx context.Context, backend *remote.MemoryBackend, threadID string) context.Context {
	return withTextgenFallbackNotice(ctx, func(_, to string) {
		_ = backend.AppendNotice(threadID, fmt.Sprintf("已切换到 %s", to))
	})
}

// HandleTurnFinished 供轮次结束钩子（如 TurnFinishedHook）调用。
func HandleTurnFinished(backend *remote.MemoryBackend, dataDir, threadID, projectID, assistantText string, completed bool) {
	if !completed {
		return
	}
	TriggerAutoTitle(context.Background(), backend, dataDir, threadID, assistantText)
}

// wireAutoTitle 将本地自动标题挂接到后端中：每轮结束后异步尝试为首轮会话命名。
// 只用首条用户消息做本地截断，不调用模型。
func wireAutoTitle(backend *remote.MemoryBackend, dataDir string) {
	if backend == nil {
		return
	}

	// 通过 StreamHub 观察者监听状态，既无侵入地感知轮次结束，又避免覆盖已有钩子。
	if hub := backend.Hub(); hub != nil {
		hub.AddObserver(func(threadID, method string, params any) {
			if method == "thread.summary" {
				if sum, ok := params.(wire.ThreadSummary); ok {
					// 标题仍为默认占位或仍是首条消息的本地截取值时，才由本地标题替换（详见 shouldUseLocalThreadTitle）。
					if !sum.IsRunning {
						TriggerAutoTitle(context.Background(), backend, dataDir, threadID, "")
					}
				}
			}
		})
	}
}
