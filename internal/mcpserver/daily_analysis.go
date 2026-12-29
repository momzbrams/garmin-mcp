package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func addDailyActivityAnalysisTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "analyze_daily_activity",
		Description: "Analyze steps and calories for one Garmin calendar date using the existing daily-summary cache. Returns step-goal completion percent, remaining steps (minimum zero), whether the configured goal was met, and active calories as a percent of total kcal. Percentages are not capped at 100. Null means unavailable; zero goals/totals have no percentage. Missing source returns source_available=false with null measurements; read failures remain errors. No calorie estimation, medical advice, timezone conversion or historical-archive reads.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, analysis.DailyActivity, error) {
		if !validDate(input.Date) {
			return nil, analysis.DailyActivity{}, garmin.ErrInvalidDate
		}
		if err := ctx.Err(); err != nil {
			return nil, analysis.DailyActivity{}, publicError(err)
		}
		data, err := reader.DailySummary(ctx, input.Date)
		if errors.Is(err, garmin.ErrNoData) {
			data = nil
		} else if err != nil {
			return nil, analysis.DailyActivity{}, publicError(err)
		}
		output, err := analysis.AnalyzeDailyActivity(input.Date, data)
		return nil, output, publicError(err)
	})
}
