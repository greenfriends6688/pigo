// 此文件包含 Client 的供应商账号、版本与额度方法。
// 产品只支持 pi 一个智能体，其余 provider 一律按「无此能力」降级。
package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"pigo/internal/providers/pi"
	pigoui "pigo/internal/ui"
)

// providerVersionTimeout 限制读取 CLI 版本号的最长等待时间。
const providerVersionTimeout = 5 * time.Second

// ProviderVersion 获取 pi 的当前安装版本与可执行文件路径。
// 没有独立的更新来源时 Latest 留空，由设置页只显示已安装版本。
func (c *Client) ProviderVersion(ctx context.Context, provider string) (pigoui.ProviderVersionInfo, error) {
	executable, err := c.providerExecutable(provider)
	if err != nil {
		return pigoui.ProviderVersionInfo{}, err
	}
	installed := c.piInstalledVersion(ctx, executable)
	return pigoui.ProviderVersionInfo{
		Provider:       "pi",
		Installed:      installed,
		Latest:         installed,
		ExecutablePath: executable,
	}, nil
}

// CheckProviderUpdate 检查 pi 的版本更新。
// pi 自带的升级由用户自己的包管理器负责，这里只重新读取已安装版本。
func (c *Client) CheckProviderUpdate(ctx context.Context, provider string) (pigoui.ProviderVersionInfo, error) {
	return c.ProviderVersion(ctx, provider)
}

// piInstalledVersion 执行 `<binary> --version` 读取版本号；失败时返回空串。
func (c *Client) piInstalledVersion(ctx context.Context, executable string) string {
	runCtx, cancel := context.WithTimeout(ctx, providerVersionTimeout)
	defer cancel()
	out, err := exec.CommandContext(runCtx, executable, "--version").Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	return line
}

// providerExecutable 解析 pi 可执行文件：配置里的用户路径优先，
// 其次登录 shell 的 PATH（GUI 进程的 PATH 找不到它），最后是常见安装目录。
func (c *Client) providerExecutable(provider string) (string, error) {
	if key := strings.ToLower(strings.TrimSpace(provider)); key != "" && key != "pi" {
		return "", fmt.Errorf("provider %s 不再支持", provider)
	}
	configured := ""
	if cfg, ok := c.loadConfig(); ok {
		configured = strings.TrimSpace(cfg.Providers.Pi.Bin)
	}
	if configured != "" {
		return configured, nil
	}
	if path, ok := providerBinaryFinder([]string{"pi"}, providerFallbackDirs("pi")); ok {
		return path, nil
	}
	return "", fmt.Errorf("在登录 shell 的 PATH 与常见安装目录中都找不到 pi 的可执行文件: %w", exec.ErrNotFound)
}

// ProviderAccount 获取 pi 的当前登录状态：已登录时把 auth.json 里的 provider 列表作为套餐信息。
func (c *Client) ProviderAccount(ctx context.Context, provider string) (pigoui.ProviderAccountInfo, error) {
	if key := strings.ToLower(strings.TrimSpace(provider)); key != "" && key != "pi" {
		return pigoui.ProviderAccountInfo{}, fmt.Errorf("provider %s 不再支持", provider)
	}
	signedIn, providers, err := pi.AuthStatus(nil, "")
	if err != nil {
		return pigoui.ProviderAccountInfo{}, err
	}
	if !signedIn {
		return pigoui.ProviderAccountInfo{}, fmt.Errorf("pi: 尚未登录")
	}
	return pigoui.ProviderAccountInfo{Provider: "pi", Plan: strings.Join(providers, ", ")}, nil
}

// ProviderLoginState 返回 pi 的登录态文案：已登录 / 未登录 / 读取失败时为空串。
func (c *Client) ProviderLoginState(ctx context.Context, provider string) string {
	if key := strings.ToLower(strings.TrimSpace(provider)); key != "" && key != "pi" {
		return ""
	}
	signedIn, providers, err := pi.AuthStatus(nil, "")
	if err != nil {
		return ""
	}
	if !signedIn {
		return "未登录"
	}
	if len(providers) == 0 {
		return "已登录"
	}
	return "已登录 · " + strings.Join(providers, ", ")
}

// RefreshProviderQuota 让网关重新读取额度；pi 的额度由本机 CLI 管理，这里不做任何事。
func (c *Client) RefreshProviderQuota(ctx context.Context, provider string) error {
	return nil
}

// ProviderQuota 获取 pi 的额度窗口；产品不再从网关读取额度，按未实现降级。
func (c *Client) ProviderQuota(ctx context.Context, provider string) ([]pigoui.ProviderQuotaWindow, error) {
	return nil, fmt.Errorf("ProviderQuota: %w", pigoui.ErrNotImplemented)
}

// ProviderCredits 获取预付费余额；产品只支持 pi，不再提供余额能力。
func (c *Client) ProviderCredits(ctx context.Context, provider string) (pigoui.ProviderCredits, error) {
	return pigoui.ProviderCredits{}, fmt.Errorf("ProviderCredits: %w", pigoui.ErrNotImplemented)
}

// piHome 返回当前用户主目录，解析失败时返回空串。
func piHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}
