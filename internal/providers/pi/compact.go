package pi

// TS 引擎的会话级命令能力。`pi --mode rpc` 协议里有 compact 请求，但本引擎每轮起一个
// 新进程、压缩结果也不进时间线事件流，此处不实现真实压缩：显式返回引擎不支持的提示，
// 让上层把「/compact」拦截下来提示用户，而不是把字面文本发给模型。

import (
	"context"
	"errors"

	"pigo/internal/harness"
)

var _ harness.ContextCompactor = (*Harness)(nil)

// errTSCompactUnsupported 是 TS 引擎对手动压缩的固定回答。
var errTSCompactUnsupported = errors.New("ts 引擎暂不支持手动压缩")

// Compact 返回引擎不支持手动压缩的明确错误；不发送任何 prompt 文本。
func (h *Harness) Compact(ctx context.Context, cmd harness.SessionCommand) (harness.CompactionResult, error) {
	return harness.CompactionResult{}, errTSCompactUnsupported
}
