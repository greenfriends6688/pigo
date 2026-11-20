package app

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"

	"pigo/internal/remote"
)

// ensureBuiltinProject 确保指定目录下存在内置项目，返回其 ID。
func ensureBuiltinProject(ctx context.Context, backend *remote.MemoryBackend, dir, name string) (string, error) {
	if backend == nil {
		return "", errors.New("会话后端未接入")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	if err = os.MkdirAll(abs, 0755); err != nil {
		return "", err
	}
	projects, err := backend.ListProjects(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range projects.Projects {
		if p.Path != "" && filepath.Clean(p.Path) == abs {
			return p.ID, nil
		}
	}
	p, err := backend.AddProjectPath(ctx, abs)
	if err != nil {
		return "", err
	}
	if name != "" && p.Name != name {
		p.Name = name
		backend.AddProject(p)
	}
	return p.ID, nil
}

// ensureChatsProject 在后端可用后确保内置「对话」项目存在，并将项目 ID 缓存在 Client 内存中；失败只记日志，不阻止启动。
func ensureChatsProject(ctx context.Context, backend *remote.MemoryBackend, client *Client, dataDir string) string {
	if backend == nil {
		return ""
	}
	id, err := ensureBuiltinProject(ctx, backend, filepath.Join(dataDir, "chats"), "对话")
	if err != nil {
		log.Printf("内置对话项目初始化失败: %v", err)
		return ""
	}
	backend.SetChatsProjectID(id)
	if client != nil {
		client.setChatsProjectID(id)
	}
	return id
}
