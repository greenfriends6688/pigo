package main

// 本文件为 pigo-server 构造唯一的 pi harness。

import (
	"os"
	"path/filepath"
	"time"

	"pigo/internal/config"
	"pigo/internal/harness"
	"pigo/internal/providers/pi"
)

// newServerPiHarness 构造 pi harness，并装上门禁扩展。
// 门禁装不上时仍然返回 harness：服务端没有交互审批，工具调用会被门禁一律拒绝。
func newServerPiHarness(cfg config.Config, binary string) harness.Harness {
	gate := ""
	if dir, err := os.MkdirTemp("", "pigo-server-gate-"); err == nil {
		if path, err := pi.InstallGate(filepath.Join(dir, "pi")); err == nil {
			gate = path
		}
	}
	return pi.New(pi.Options{
		Binary:    binary,
		Extension: gate,
		// 线程空闲十分钟内下一轮复用同一个 pi 进程，省掉 Node 冷启动。
		IdleTTL: 10 * time.Minute,
	})
}
