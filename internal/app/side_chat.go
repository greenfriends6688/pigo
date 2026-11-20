// 本文件把「新建侧聊」接到 pi 的会话文件上：从父线程绑定的 jsonl 分叉出
// pi-web:side 侧聊文件（sessions.ForkSide，带边界说明），再采用为 pigo 线程，
// 让侧聊拥有可写的输入框，pi 用 --session 继续写侧聊文件本身。
package app

import (
	"context"
	"fmt"
	"strings"

	"pigo/internal/remote/wire"
	"pigo/internal/sessions"
)

// OpenSideChat 从指定会话分叉一个侧聊并采用为 pigo 线程，返回可直接选中的线程 ID。
// 仅支持绑定 pi jsonl 的会话；原生线程没有可分叉的会话文件。
func (c *Client) OpenSideChat(ctx context.Context, threadID string) (string, error) {
	if c == nil || c.backend == nil {
		return "", fmt.Errorf("后端未就绪")
	}
	srcPath, ok := c.backend.PiSessionPathOf(threadID)
	if !ok {
		return "", fmt.Errorf("侧聊目前仅支持 pi 会话")
	}
	info, err := sessions.Read(srcPath)
	if err != nil {
		return "", fmt.Errorf("读取会话文件失败: %w", err)
	}
	if info.Side {
		return "", fmt.Errorf("该会话已经是侧聊，不能再从侧聊分叉")
	}
	sidePath, err := sessions.ForkSide(srcPath, info.ID)
	if err != nil {
		return "", fmt.Errorf("创建侧聊文件失败: %w", err)
	}
	// 分叉文件失败时上面已清理；从这里起 sidePath 一定存在，失败也由采纳方清理语义接管。

	msgs, mapErr := sideChatMessages(sidePath)
	if mapErr != nil {
		return "", mapErr
	}
	title := strings.TrimSpace(localPiTitle(info))
	if title == "" {
		title = "侧聊"
	}
	// 侧聊真源是自己的 jsonl；采纳后 pi 用 --session 续写它，父会话进程不受影响
	//（这正是 ForkSide 存在的原因：pi 自带 clone 会把父进程重绑到克隆文件上）。
	return c.backend.AdoptPiSession(ctx, sidePath, info.Cwd, title+" · 侧聊", msgs)
}

// sideChatMessages 读取侧聊文件的全部可见消息并镜像给时间线。
// 边界说明（pi-web:side-boundary）display 为 false，ReadMessages 本就不会当正文读出。
func sideChatMessages(path string) ([]wire.ThreadMessage, error) {
	var warnings []string
	msgs, err := sessions.ReadMessages(path, &warnings)
	if err != nil {
		return nil, fmt.Errorf("读取侧聊历史失败: %w", err)
	}
	out := make([]wire.ThreadMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, wire.ThreadMessage{
			ID:        m.ID,
			Role:      m.Role,
			Text:      m.Text,
			CreatedAt: m.CreatedAt,
			TurnIndex: m.TurnIndex,
		})
	}
	return out, nil
}
