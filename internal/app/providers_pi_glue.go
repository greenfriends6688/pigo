package app

// 本文件保留 pi-only 版本里仍需给装配层使用的小工具。

import (
	"pigo/internal/config"
)

// SetProviderStore 记录数据目录与凭据存储，供设置页保存 Provider 配置时使用。
func (c *Client) SetProviderStore(dataDir string, secrets config.SecretStore) {
	c.providersMu.Lock()
	c.dataDir = dataDir
	c.secrets = secrets
	c.providersMu.Unlock()
}

// SetProviderMCP 记录运行时重建 harness 时复用的 MCP 注入配置。
func (c *Client) SetProviderMCP(mcp providerMCP) {
	c.providersMu.Lock()
	c.mcp = mcp
	c.providersMu.Unlock()
}
