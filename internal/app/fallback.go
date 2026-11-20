package app

import (
	"context"
	"strings"

	"pigo/internal/config"
)

type textgenNoticeKey struct{}
type textgenGlobalSelectionKey struct{}

func withTextgenGlobalSelection(ctx context.Context, cfg config.Config) context.Context {
	if strings.TrimSpace(cfg.SourceControl.CommitMessageModel.Provider) == "" {
		return context.WithValue(ctx, textgenGlobalSelectionKey{}, true)
	}
	return ctx
}

func withTextgenFallbackNotice(ctx context.Context, notice func(from, to string)) context.Context {
	return context.WithValue(ctx, textgenNoticeKey{}, notice)
}
