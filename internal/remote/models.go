package remote

import (
	"strings"

	"pigo/internal/harness"
	"pigo/internal/modelsdev"
	"pigo/internal/remote/wire"
)

func stringPtr(s string) *string {
	return &s
}

// memory Provider 专用于测试与回显模拟
var memoryModels = []wire.ProviderModel{
	{
		ID:        "echo",
		Name:      "Echo",
		IsDefault: true,
	},
}

// modelsDevProviders 把 provider 映射到 models.dev 的 provider 键。
// pi 是聚合型 CLI，模型 id 自带上游前缀（如 deepseek/deepseek-v4-flash），
// 目录里查不到精确条目，由 fallbackContextLimit 兜底。
var modelsDevProviders = map[string]string{
	"pi": "openai",
}

// contextLimitFallbacks 是 models.dev 查不到上下文窗口时的静态兜底表（tokens），
// 按模型 id 里的关键字从具体到宽泛匹配；没有它时只有模型名的目录上下文上限恒为 0，
// 用量圆环永远显示「暂无上下文用量数据」。
var contextLimitFallbacks = []struct {
	needles []string
	limit   int
}{
	// 百万级窗口：Gemini 全系与带 1m 上下文标记的模型。
	{[]string{"gemini", "1m"}, 1_000_000},
	// 200K 级窗口。
	{[]string{"claude", "grok", "glm", "kimi", "gpt-5", "gpt-4.1", "o3", "o4"}, 200_000},
	// 128K 级窗口。
	{[]string{"deepseek", "gpt-4o", "gpt-4", "qwen", "llama", "mistral", "mimo", "spark", "minimax"}, 128_000},
}

// providerContextLimits 是模型名完全匹配不上时的 provider 默认窗口：
// pi 的模型名由上游决定，统一给保守的 200K。
var providerContextLimits = map[string]int{
	"pigo": 128_000,
	"pi":   200_000,
}

// fallbackContextLimit 返回模型 id 对应的静态上下文上限（tokens），匹配不上时返回 0。
func fallbackContextLimit(provider, modelID string) int {
	id := strings.ToLower(strings.TrimSpace(modelID))
	// 聚合型 CLI 的 id 带上游前缀（deepseek/deepseek-v4-flash），取末段再匹配。
	if idx := strings.LastIndexByte(id, '/'); idx >= 0 {
		id = id[idx+1:]
	}
	for _, row := range contextLimitFallbacks {
		for _, needle := range row.needles {
			if strings.Contains(id, needle) {
				return row.limit
			}
		}
	}
	return providerContextLimits[provider]
}

// modelContextLimit 返回会话摘要回退用的上下文上限：先取模型目录里的值（CLI 上报或
// models.dev 的真实窗口），目录里没有该模型或没给出上限时才回退静态表。
// 目录真实窗口优先于静态表，避免 CLI 报了 1M 窗口却被静态表压成 128K。
func modelContextLimit(provider, modelID string) int {
	return contextLimitFor(ProviderModels(provider), provider, modelID)
}

// contextLimitFor 在给定的模型目录里找 modelID 的上限，找不到时回退静态表。
// 单独拆出来是为了不依赖 CLI 探测就能测优先级。
func contextLimitFor(models []wire.ProviderModel, provider, modelID string) int {
	if modelID != "" {
		for _, m := range models {
			if m.ID == modelID && m.ContextLimit > 0 {
				return m.ContextLimit
			}
		}
	}
	return fallbackContextLimit(provider, modelID)
}

// applyModelsDev 用 models.dev 目录补全能力字段，目录里查不到的模型保持原值。
// 档位来自 CLI 或已核对的静态表，这里只补上下文上限、价格与缺失的说明。
func applyModelsDev(provider string, models []wire.ProviderModel) {
	key, ok := modelsDevProviders[provider]
	if !ok {
		return
	}
	for i := range models {
		m := &models[i]
		info, found := modelsdev.Default.Lookup(key, m.ID)
		applyModelsDevExtras(m, info, found)
		if !found {
			continue
		}
		if info.ContextLimit > 0 {
			m.ContextLimit = info.ContextLimit
		}
	}
}

// applyModelsDevExtras 用 models.dev 目录补价格与说明：
// 价格一律取目录的 API 参考价；说明只在 CLI 或种子没给出时补全。
func applyModelsDevExtras(m *wire.ProviderModel, info modelsdev.Info, found bool) {
	if !found {
		return
	}
	if info.Cost != nil {
		m.Cost = &wire.ModelCost{
			Input:      info.Cost.Input,
			Output:     info.Cost.Output,
			CacheRead:  info.Cost.CacheRead,
			CacheWrite: info.Cost.CacheWrite,
		}
	}
	if (m.Detail == nil || *m.Detail == "") && info.Summary() != "" {
		m.Detail = stringPtr(info.Summary())
	}
}

// reconcileDefaultEffort 保证默认档位落在档位列表内：原默认仍可用则保留，否则取 medium，再否则取中间档。
func reconcileDefaultEffort(current *string, efforts []string) *string {
	if len(efforts) == 0 {
		return nil
	}
	if current != nil {
		for _, e := range efforts {
			if e == *current {
				return current
			}
		}
	}
	for _, e := range efforts {
		if e == "medium" {
			return stringPtr(e)
		}
	}
	return stringPtr(efforts[len(efforts)/2])
}

// ProviderModels 返回指定 Provider 的模型目录副本，能力字段按 models.dev 目录补全。
func ProviderModels(provider string) []wire.ProviderModel {
	models := providerModelsBase(provider)
	applyModelsDev(provider, models)
	applyContextLimitFallbacks(provider, models)
	// providerModelsBase 的每条分支都返回新切片，这里可以原地裁剪显示名。
	trimModelDisplayNames(models)
	return models
}

// trimModelDisplayNames 去掉显示名里「 · 」之后的附加说明。
// 上游（CLI 的 DisplayName）会在模型名后拼上路由组、端点等说明，
// 而界面只显示模型名，所以由目录统一裁剪，只改 Name，不动 ID 与 Detail。
// 截断后为空时保留原名，避免把显示名清成空串。
func trimModelDisplayNames(models []wire.ProviderModel) {
	for i := range models {
		head, _, ok := strings.Cut(models[i].Name, " · ")
		if !ok {
			continue
		}
		if name := strings.TrimSpace(head); name != "" {
			models[i].Name = name
		}
	}
}

// applyContextLimitFallbacks 给 models.dev 没给出上下文窗口的模型补一个静态上限。
func applyContextLimitFallbacks(provider string, models []wire.ProviderModel) {
	for i := range models {
		if models[i].ContextLimit > 0 {
			continue
		}
		models[i].ContextLimit = fallbackContextLimit(provider, models[i].ID)
	}
}

// placeholderModelID 是没有静态目录的 provider 唯一的可选模型 id：它只表示
// “使用该供应商自己的默认模型”（pi 等 CLI 的约定），让设置页与模型选择器有行可点，
// 不代表真实模型名。目录里给出占位行后，这些 provider 的模型校验仍放行任意非空模型名。
const placeholderModelID = "default"

// hasPlaceholderCatalog 判断目录是否为空或只有占位行（没有静态目录的 provider）。
func hasPlaceholderCatalog(models []wire.ProviderModel) bool {
	if len(models) == 0 {
		return true
	}
	for _, m := range models {
		if m.ID != placeholderModelID {
			return false
		}
	}
	return true
}

// placeholderModel 是“使用该供应商自己的默认模型”的占位行。
func placeholderModel() wire.ProviderModel {
	return wire.ProviderModel{ID: placeholderModelID, Name: "默认", IsDefault: true}
}

func providerModelsBase(provider string) []wire.ProviderModel {
	if rows, registered := apiCatalog(provider); registered {
		return rows
	}
	base := nativeProviderModels(provider)
	if provider != "pi" {
		return base
	}
	return withDefaultRow(base)
}

func nativeProviderModels(provider string) []wire.ProviderModel {
	switch provider {
	case "memory":
		return append([]wire.ProviderModel(nil), memoryModels...)
	case "pigo":
		return []wire.ProviderModel{placeholderModel()}
	case "pi":
		// 账号可用的模型目录由 CLI 在后台读取；读到之前保持占位行。
		if cached := cliCatalogModels(provider); len(cached) > 0 {
			return cached
		}
		return []wire.ProviderModel{placeholderModel()}
	default:
		return []wire.ProviderModel{placeholderModel()}
	}
}

// DefaultModel 返回指定 Provider 的默认模型 ID。
func DefaultModel(provider string) string {
	models := ProviderModels(provider)
	for _, m := range models {
		if m.IsDefault {
			return m.ID
		}
	}
	if len(models) > 0 {
		return models[0].ID
	}
	switch provider {
	case "memory":
		return "echo"
	default:
		return ""
	}
}

// IsValidModel 检查模型 ID 是否在指定 Provider 的目录中。
// 目录为空或只有占位行、或目录由 CLI 动态列出的 provider 接受任意非空模型名。
func IsValidModel(provider, model string) bool {
	models := ProviderModels(provider)
	if hasPlaceholderCatalog(models) || harness.IsCLICatalogProvider(provider) {
		return model != ""
	}
	for _, m := range models {
		if m.ID == model {
			return true
		}
	}
	return false
}

// ModelCatalogNotice 返回 provider 模型目录为空时的原因文案；目录正常或不适用时返回空串。
func ModelCatalogNotice(provider string) string {
	return ""
}
