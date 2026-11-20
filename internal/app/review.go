package app

import (
	"context"
	"errors"

	"pigo/internal/remote/wire"
	pigoui "pigo/internal/ui"
)

// ReviewGet 通过后端按作用域取得审阅快照。
func (c *Client) ReviewGet(ctx context.Context, threadID, scope, turnID, path string) (pigoui.ReviewSnapshot, error) {
	if c.backend == nil {
		return pigoui.ReviewSnapshot{}, errors.New("review backend is not available")
	}
	res, err := c.backend.ReviewGet(ctx, wire.ThreadsReviewGetParams{ThreadID: threadID, Scope: wire.ReviewScope(scope), TurnID: turnID, Path: path})
	if err != nil {
		return pigoui.ReviewSnapshot{}, err
	}
	return reviewSnapshotFromWire(res), nil
}

// ReviewGetAt 读取单个文件，工作区范围沿用列表返回的 head 快照。
func (c *Client) ReviewGetAt(ctx context.Context, threadID, scope, turnID, head, path string) (pigoui.ReviewSnapshot, error) {
	if c.backend == nil {
		return pigoui.ReviewSnapshot{}, errors.New("review backend is not available")
	}
	res, err := c.backend.ReviewGet(ctx, wire.ThreadsReviewGetParams{ThreadID: threadID, Scope: wire.ReviewScope(scope), TurnID: turnID, Path: path, HeadRevision: head})
	if err != nil {
		return pigoui.ReviewSnapshot{}, err
	}
	return reviewSnapshotFromWire(res), nil
}

// ReviewGetPR 按 PR 编号读取 PR 与目标分支共同祖先之后的审阅快照。
func (c *Client) ReviewGetPR(ctx context.Context, threadID string, number int, path string) (pigoui.ReviewSnapshot, error) {
	if c.backend == nil {
		return pigoui.ReviewSnapshot{}, errors.New("review backend is not available")
	}
	res, err := c.backend.ReviewGet(ctx, wire.ThreadsReviewGetParams{ThreadID: threadID, Scope: wire.ReviewScopePR, Number: number, Path: path})
	if err != nil {
		return pigoui.ReviewSnapshot{}, err
	}
	return reviewSnapshotFromWire(res), nil
}

func reviewSnapshotFromWire(res wire.ThreadsReviewGetResult) pigoui.ReviewSnapshot {
	result := pigoui.ReviewSnapshot{Scope: string(res.Scope), TurnID: res.TurnID, Number: res.Number, BaseRevision: res.BaseRevision, HeadRevision: res.HeadRevision, Running: res.Running, Unavailable: res.Unavailable, Files: make([]pigoui.ReviewFile, len(res.Files))}
	for i, f := range res.Files {
		result.Files[i] = pigoui.ReviewFile{Path: f.Path, OrigPath: f.OrigPath, Status: f.Status, Language: f.Language, OldSize: f.OldSize, NewSize: f.NewSize, OldHash: f.OldHash, NewHash: f.NewHash, Binary: f.Binary, TooLarge: f.TooLarge, Missing: f.Missing, Additions: f.Additions, Deletions: f.Deletions}
	}
	if f := res.File; f != nil {
		result.File = &pigoui.ReviewFileContent{Path: f.Path, OldText: f.OldText, NewText: f.NewText, OldHash: f.OldHash, NewHash: f.NewHash, Binary: f.Binary, TooLarge: f.TooLarge, Missing: f.Missing}
	}
	return result
}
