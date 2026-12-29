package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func addMonthlyActivityAnalysisTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "analyze_monthly_activity",
		Description: "Analyze steps and total/active/basal kcal for the full Garmin calendar month containing date (28 to 31 days). Returns chronological daily analyses, calendar_days, source_days, and per-metric measured_days, total and daily_average. Totals include measured days only; averages divide by each metric's measured days. Missing data gives null statistics, never zero-filled or extrapolated; measured zero counts as data. Months are not truncated to today. At most 31 daily-summary reads reuse the existing cache, including across tools and month anchors. Failed reads, invalid data or numeric overflow return errors without partial output. No timezone conversion, medical interpretation or archive traversal.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, analysis.MonthlyActivity, error) {
		return analyzeMonthlyActivity(ctx, reader, input)
	})
}

func analyzeMonthlyActivity(ctx context.Context, reader HealthReader, input DateInput) (*mcp.CallToolResult, analysis.MonthlyActivity, error) {
	dates, err := analysis.MonthDates(input.Date)
	if err != nil {
		return nil, analysis.MonthlyActivity{}, err
	}
	summaries := make([]*garmin.DailySummary, len(dates))
	for i, date := range dates {
		if err := ctx.Err(); err != nil {
			return nil, analysis.MonthlyActivity{}, publicError(err)
		}
		data, err := reader.DailySummary(ctx, date)
		if errors.Is(err, garmin.ErrNoData) {
			data = nil
		} else if err != nil {
			return nil, analysis.MonthlyActivity{}, publicError(err)
		}
		if _, err := analysis.AnalyzeDailyActivity(date, data); err != nil {
			return nil, analysis.MonthlyActivity{}, publicError(err)
		}
		summaries[i] = data
	}
	if err := ctx.Err(); err != nil {
		return nil, analysis.MonthlyActivity{}, publicError(err)
	}
	output, err := analysis.AnalyzeMonthlyActivity(input.Date, summaries)
	return nil, output, publicError(err)
}
