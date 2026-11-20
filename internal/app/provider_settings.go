package app

import (
	"context"
	"fmt"
	"strings"

	"pigo/internal/config"
	"pigo/internal/remote"
	pigoui "pigo/internal/ui"
)

// providerSettingSpec 描述设置页中单个 Provider 的静态元信息。
type providerSettingSpec struct {
	id   string
	name string
	kind string
}

// providerSettingSpecs 是设置页 Provider 列表；产品只支持 pi。
var providerSettingSpecs = []providerSettingSpec{
	{id: "pi", name: "Pi", kind: "cli"},
}

func providerSettingSpecByID(id string) (providerSettingSpec, bool) {
	for _, spec := range providerSettingSpecs {
		if spec.id == id {
			return spec, true
		}
	}
	return providerSettingSpec{}, false
}

// buildProviderSetting 由配置组装 pi 的设置项。
func buildProviderSetting(cfg config.Config, spec providerSettingSpec) pigoui.ProviderSetting {
	return pigoui.ProviderSetting{
		ID:            spec.id,
		Name:          spec.name,
		Kind:          spec.kind,
		Enabled:       cfg.Providers.Pi.Enabled,
		Bin:           cfg.Providers.Pi.Bin,
		PiCacheLong:   cfg.Providers.Pi.PiCacheLong,
		PiVisionModel: cfg.Providers.Pi.PiVisionModel,
	}
}

// applyProviderSetting 把设置页提交的 pi 配置写回配置结构体。
func applyProviderSetting(cfg *config.Config, id string, s pigoui.ProviderSetting) {
	if id != "pi" {
		return
	}
	cfg.Providers.Pi.Enabled = s.Enabled
	cfg.Providers.Pi.Bin = strings.TrimSpace(s.Bin)
	cfg.Providers.Pi.PiCacheLong = s.PiCacheLong
	cfg.Providers.Pi.PiVisionModel = strings.TrimSpace(s.PiVisionModel)
}

// ProviderSettings 读取设置页的 Provider 配置列表（桌面专用，不走 RPC）。
func (c *Client) ProviderSettings(ctx context.Context) ([]pigoui.ProviderSetting, error) {
	c.providersMu.Lock()
	dataDir := c.dataDir
	c.providersMu.Unlock()

	cfg, err := config.Load(dataDir)
	if err != nil {
		return nil, fmt.Errorf("load config: %w", err)
	}

	res := make([]pigoui.ProviderSetting, 0, len(providerSettingSpecs))
	for _, spec := range providerSettingSpecs {
		res = append(res, buildProviderSetting(cfg, spec))
	}
	return res, nil
}

// releaseReplacedHarness 注销即将被替换的 harness，先让它放掉空闲驻留的子进程。
// 正在执行的轮次不受影响（只支持 CloseIdle 的 harness 才做这步）。
func (c *Client) releaseReplacedHarness(kind string) {
	if c.backend == nil {
		return
	}
	if old := c.backend.RegisteredHarness(kind); old != nil {
		if closer, ok := old.(interface{ CloseIdle() }); ok {
			closer.CloseIdle()
		}
	}
	c.backend.UnregisterHarness(kind)
}

// SaveProviderSetting 保存 pi 的配置并热更新运行时 harness（桌面专用，不走 RPC）。
// apiKey 对 pi 无意义，传空即可。
func (c *Client) SaveProviderSetting(ctx context.Context, s pigoui.ProviderSetting, apiKey string) (pigoui.ProviderSetting, error) {
	c.providersMu.Lock()
	defer c.providersMu.Unlock()

	spec, ok := providerSettingSpecByID(strings.TrimSpace(s.ID))
	if !ok {
		return pigoui.ProviderSetting{}, fmt.Errorf("未知的 Provider ID %q", s.ID)
	}

	if err := config.Update(c.dataDir, func(latest *config.Config) error {
		applyProviderSetting(latest, spec.id, s)
		return nil
	}); err != nil {
		return pigoui.ProviderSetting{}, fmt.Errorf("save config: %w", err)
	}

	cfg, err := config.Load(c.dataDir)
	if err != nil {
		return pigoui.ProviderSetting{}, fmt.Errorf("load config: %w", err)
	}

	// 热更新运行时注册：先注销旧 harness，启用时按新配置重建并注册。
	if c.backend != nil {
		c.releaseReplacedHarness(spec.id)
		if cfg.Providers.Pi.Enabled {
			c.backend.RegisterHarness(buildPiHarness(cfg, "", c.effectiveDataDir(), c.mcp))
		}
	}
	remote.InvalidatePiCatalog()

	return buildProviderSetting(cfg, spec), nil
}
