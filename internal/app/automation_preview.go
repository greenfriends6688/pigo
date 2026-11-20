package app

import (
	"context"
	"fmt"
	"time"

	"pigo/internal/automation"
	pigoui "pigo/internal/ui"
)

func (c *Client) PreviewAutomationSchedule(ctx context.Context, sch pigoui.AutomationSchedule, after time.Time, count int) (pigoui.AutomationSchedulePreview, error) {
	if sch.Type == "cron" && len(sch.Expression) > 4096 {
		return pigoui.AutomationSchedulePreview{}, fmt.Errorf("cron expression exceeds 4096 bytes")
	}
	result, err := automation.PreviewSchedule(ctx, AutomationScheduleFromUI(sch), after, count)
	return pigoui.AutomationSchedulePreview{Times: result.Times, Exhausted: result.Exhausted}, err
}
