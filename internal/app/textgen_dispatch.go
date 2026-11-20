package app

import (
	"context"
	"fmt"
	"strings"

	"pigo/internal/config"
	"pigo/internal/textgen"
)

// textgenBin 返回 pi 使用的可执行文件路径。
// 配置了 Bin 时直接用它；未配置时按默认命令名在登录 shell 的 PATH
// 与常见安装目录中解析（GUI 进程自己的 PATH 通常找不到 CLI）；
// 都找不到时返回空串，由 textgen 侧按裸命令名尝试并在 exec 处报 not found。
func textgenBin(cfg config.Config) string {
	if bin := strings.TrimSpace(cfg.Providers.Pi.Bin); bin != "" {
		return bin
	}
	return findProviderBinary("pi")
}

// findProviderBinary 按默认命令名在登录 shell 的 PATH 与常见安装目录中解析可执行文件，
// 找不到时返回空串。
func findProviderBinary(name string) string {
	if path, ok := providerBinaryFinder([]string{name}, providerFallbackDirs(name)); ok {
		return path
	}
	return ""
}

// textgenModelOverride 返回调用方指定的模型名；为空或 "default" 时表示未指定。
func textgenModelOverride(model string) string {
	model = strings.TrimSpace(model)
	if strings.EqualFold(model, "default") {
		return ""
	}
	return model
}

// textgenModelSelection 返回一次性文本生成（Git 提交信息、会话标题）共用的模型选择。
// 设置页指定的「提交信息 / 会话标题生成模型」优先；未指定时回退通用 provider，
// model 留空表示用该 provider 的默认模型。
func textgenModelSelection(cfg config.Config) (provider, model, effort string) {
	provider = cfg.Models.Provider
	if sel := cfg.SourceControl.CommitMessageModel; strings.TrimSpace(sel.Provider) != "" {
		provider = strings.TrimSpace(sel.Provider)
		model = strings.TrimSpace(sel.Model)
		effort = strings.TrimSpace(sel.Effort)
	}
	return provider, model, effort
}

// piTextgenOptions 组装 pi 一次性文本生成的选项。
func piTextgenOptions(cfg config.Config, model, effort string) textgen.Options {
	return textgen.Options{
		Provider:   "pi",
		Model:      model,
		Effort:     effort,
		BinaryPath: textgenBin(cfg),
	}
}

// generateText 选择一次性文本生成后端：产品只支持 pi，其余 provider 一律报不支持。
// effort 为推理强度，为空时交给 pi 的默认值。
func generateText(ctx context.Context, cfg config.Config, secrets config.SecretStore, provider, model, effort, prompt string) (string, error) {
	lower := strings.ToLower(strings.TrimSpace(provider))
	if lower == "" || lower == "pi" {
		return textgen.GenerateWithOptions(ctx, piTextgenOptions(cfg, model, effort), prompt)
	}
	if lower == "memory" {
		return textgen.GenerateWithOptions(ctx, textgen.Options{Provider: lower, Model: model, Effort: effort}, prompt)
	}
	return "", fmt.Errorf("%s 不支持一次性文本生成", provider)
}

// textgenSecrets 返回一次性文本生成使用的凭据存储，未注入时新建默认存储。
func (c *Client) textgenSecrets() config.SecretStore {
	c.providersMu.Lock()
	secrets := c.secrets
	c.providersMu.Unlock()
	if secrets == nil {
		return config.NewSecretStore("pigo")
	}
	return secrets
}
