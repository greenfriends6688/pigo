package app

import (
	"context"
	"errors"

	"pigo/internal/remote/wire"
	pigoui "pigo/internal/ui"
)

// ReviewRevertHunk 将审阅块撤销请求转发给后端。
func (c *Client) ReviewRevertHunk(ctx context.Context, p pigoui.ReviewRevertHunkParams) (pigoui.ReviewRevertHunkResult, error) {
	if c.backend == nil {
		return pigoui.ReviewRevertHunkResult{}, errors.New("review backend is not available")
	}
	res, err := c.backend.ReviewRevertHunk(ctx, wire.ThreadsReviewRevertHunkParams{ThreadID: p.ThreadID, Scope: wire.ReviewScope(p.Scope), TurnID: p.TurnID, Path: p.Path, BaseRevision: p.BaseRevision, HeadRevision: p.HeadRevision, StartLine: p.StartLine, LineCount: p.LineCount, HunkHash: p.HunkHash, ExpectedFileHash: p.ExpectedFileHash})
	if err != nil {
		return pigoui.ReviewRevertHunkResult{}, err
	}
	return pigoui.ReviewRevertHunkResult{FileHash: res.FileHash}, nil
}
