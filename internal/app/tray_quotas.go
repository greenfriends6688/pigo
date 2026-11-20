package app

// 本文件提供托盘与额度浮层读取的供应商额度分组；产品只支持 pi。

import (
	"context"

	pigoui "pigo/internal/ui"
)

// TrayQuotaGroup 包含某个提供方的全部额度信息与状态。
type TrayQuotaGroup struct {
	Provider string
	Title    string
	Windows  []pigoui.ProviderQuotaWindow
	Err      string
}

// TrayQuotaGroups 读取托盘要展示的额度分组。产品不再从网关读取额度：
// pi 返回一条无窗口的分组，界面显示为无可用额度。
func (c *Client) TrayQuotaGroups(ctx context.Context) []TrayQuotaGroup {
	if c == nil {
		return nil
	}
	windows, err := c.ProviderQuota(ctx, "pi")
	group := TrayQuotaGroup{Provider: "pi", Title: "Pi", Windows: windows}
	if err != nil {
		group.Err = err.Error()
	}
	return []TrayQuotaGroup{group}
}
