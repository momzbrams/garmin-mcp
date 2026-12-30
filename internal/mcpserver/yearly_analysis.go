package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
)

func addYearlyActivityAnalysisTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "analyze_yearly_activity",
		Description: "Reads local summary archives first (completed refresh catalogs preferred, then committed import dates); uncovered dates use the daily-summary cache/API. Archives are snapshots without a freshness guarantee. Analyze steps and total/active/basal kcal for the full Garmin calendar year containing date (365 or 366 days). Returns chronological daily analyses, calendar_days, source_days, and per-metric measured_days, total and daily_average. Totals include measured days only; averages divide by each metric's measured days. Missing data gives null statistics, never zero-filled or extrapolated; measured zero counts as data. Years are not truncated to today. At most 366 daily-summary reads reuse the existing cache, including across tools and year anchors. Failed reads, invalid data or numeric overflow return errors without partial output. Uncached dates may require hundreds of paced Garmin requests and exceed caller timeouts; importing history first enables offline use. No timezone conversion or medical interpretation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, analysis.YearlyActivity, error) {
		return analyzeYearlyActivity(ctx, reader, input)
	})
}

func analyzeYearlyActivity(ctx context.Context, reader HealthReader, input DateInput) (*mcp.CallToolResult, analysis.YearlyActivity, error) {
	dates, err := analysis.YearDates(input.Date)
	if err != nil {
		return nil, analysis.YearlyActivity{}, err
	}
	data, err := readActivitySummaries(ctx, reader, dates)
	if err != nil {
		return nil, analysis.YearlyActivity{}, publicError(err)
	}
	output, err := analysis.AnalyzeYearlyActivity(input.Date, data)
	return nil, output, publicError(err)
}
