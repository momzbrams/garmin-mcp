package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func addWeeklyActivityAnalysisTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "analyze_weekly_activity",
		Description: "Analyze steps and total/active/basal kcal for the Monday-through-Sunday Garmin calendar week containing date. Returns all seven daily analyses, source-day coverage, and per-metric totals, measured_days and daily_average. Totals include measured days only; each average divides by its metric's measured days. Missing data is null, never zero-filled; measured zero counts as data. At most seven daily-summary reads reuse the existing cache. Failed reads or invalid/overflowing data produce errors without partial output. Weeks outside four-digit years are rejected. No timezone conversion, extrapolation, medical advice or archive traversal.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, analysis.WeeklyActivity, error) {
		return analyzeWeeklyActivity(ctx, reader, input)
	})
}

func analyzeWeeklyActivity(ctx context.Context, reader HealthReader, input DateInput) (*mcp.CallToolResult, analysis.WeeklyActivity, error) {
	dates, err := analysis.WeekDates(input.Date)
	if err != nil {
		return nil, analysis.WeeklyActivity{}, err
	}
	var summaries [7]*garmin.DailySummary
	for i, date := range dates {
		if err := ctx.Err(); err != nil {
			return nil, analysis.WeeklyActivity{}, publicError(err)
		}
		data, err := reader.DailySummary(ctx, date)
		if errors.Is(err, garmin.ErrNoData) {
			data = nil
		} else if err != nil {
			return nil, analysis.WeeklyActivity{}, publicError(err)
		}
		if _, err := analysis.AnalyzeDailyActivity(date, data); err != nil {
			return nil, analysis.WeeklyActivity{}, publicError(err)
		}
		summaries[i] = data
	}
	if err := ctx.Err(); err != nil {
		return nil, analysis.WeeklyActivity{}, publicError(err)
	}
	output, err := analysis.AnalyzeWeeklyActivity(input.Date, summaries)
	return nil, output, publicError(err)
}
