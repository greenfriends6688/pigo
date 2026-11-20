// 本文件把已有的 pi jsonl 会话接入 pigo：创建一个绑定该 jsonl 的 pigo 线程，
// 后续由 pi 用 --session <jsonl 路径> 继续，真源仍是 jsonl。
package remote

import (
	"context"
	"fmt"
	"os"
	"strings"

	"pigo/internal/remote/wire"
)

// PiSessionThread 查询一个 jsonl 会话是否已被采用，返回对应的 pigo 线程 ID。
func (b *MemoryBackend) PiSessionThread(sessionPath string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, td := range b.threads {
		if td != nil && td.sessionID == sessionPath {
			return id, true
		}
	}
	return "", false
}

// PiSessionPathOf 返回线程绑定的 pi jsonl 路径；非 pi 会话（sessionID 为空）
// 返回 false。侧聊分叉需要从父线程反查它的真源文件。
func (b *MemoryBackend) PiSessionPathOf(threadID string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	td := b.threads[threadID]
	if td == nil || td.sessionID == "" {
		return "", false
	}
	return td.sessionID, true
}

// AdoptPiSession 把 sessionPath 对应的本地 pi 会话采用为 pigo 线程并返回线程 ID。
// 同一个 jsonl 反复打开只会得到一个线程（按 td.sessionID 去重）。
// messages 是从 jsonl 读出的历史，用于镜像到 pigo 的时间线；pi 自己继续写 jsonl。
func (b *MemoryBackend) AdoptPiSession(ctx context.Context, sessionPath, cwd, title string, messages []wire.ThreadMessage) (string, error) {
	sessionPath = strings.TrimSpace(sessionPath)
	if sessionPath == "" {
		return "", fmt.Errorf("pi 会话路径为空")
	}
	if _, err := os.Stat(sessionPath); err != nil {
		return "", fmt.Errorf("pi 会话文件不可读: %w", err)
	}

	// 先查重：已采用过的 jsonl 直接复用原线程。
	b.mu.Lock()
	for id, td := range b.threads {
		if td != nil && td.sessionID == sessionPath {
			b.mu.Unlock()
			return id, nil
		}
	}
	hasPi := b.harnesses["pi"] != nil
	fallbackWorkDir := b.harnessWorkDir
	b.mu.Unlock()
	if !hasPi {
		return "", fmt.Errorf("尚未启用 pi 提供方，无法继续本地 pi 会话")
	}

	// 工作目录取会话头里的 cwd；不存在时退回后端默认工作目录。
	workDir := strings.TrimSpace(cwd)
	if workDir == "" {
		workDir = fallbackWorkDir
	}
	proj, err := b.AddProjectPath(ctx, workDir)
	if err != nil && fallbackWorkDir != "" && fallbackWorkDir != workDir {
		proj, err = b.AddProjectPath(ctx, fallbackWorkDir)
	}
	if err != nil {
		return "", fmt.Errorf("解析会话工作目录失败: %w", err)
	}

	provider := "pi"
	res, err := b.createThread(ctx, wire.ThreadCreateParams{
		ProjectID: proj.ID,
		Options:   &wire.ComposerOptions{Provider: &provider},
	}, false, threadInit{
		title:     title,
		sessionID: sessionPath,
	})
	if err != nil {
		return "", err
	}
	if len(messages) > 0 {
		b.mu.Lock()
		if td := b.threads[res.ThreadID]; td != nil {
			td.messages = append(td.messages, messages...)
		}
		b.mu.Unlock()
		b.persistMessages(res.ThreadID, messages)
	}
	return res.ThreadID, nil
}
