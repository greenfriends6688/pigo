package apisource

import (
	"strings"

	"pigo/internal/config"
	"pigo/internal/harness"
)

// NormalizeBeeModel 只解析能够唯一识别的历史来源前缀，不修改配置。
func NormalizeBeeModel(cfg config.Config, secrets config.SecretStore, provider, model string) (string, string, bool) {
	if harness.IsCLICatalogProvider(provider) {
		return provider, model, false
	}
	head, rest, ok := strings.Cut(model, "/")
	if !ok || head == "" || rest == "" {
		return provider, model, false
	}
	if provider == "pigo" {
		if head == "anthropic" {
			if cfg.Providers.Anthropic.IsEnabled() {
				return head, rest, true
			}
			return provider, model, false
		}
	} else if provider == "" {
		matches := 0
		for _, source := range Resolve(cfg, secrets) {
			if source.Kind == head {
				matches++
			}
		}
		if matches == 1 {
			return head, rest, true
		}
	}
	return provider, model, false
}
