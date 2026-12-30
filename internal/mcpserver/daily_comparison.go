package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type DailyComparisonInput struct {
	BaselineDate string `json:"baseline_date" jsonschema:"Explicit reference Garmin calendar date in YYYY-MM-DD format; no timezone conversion"`
	Date         string `json:"date" jsonschema:"Garmin calendar date to compare with the reference; dates may be equal or in either chronological order"`
}

func addDailyActivityComparisonTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "compare_daily_activity",
		Description: "Reads local summary archives first (completed refresh catalogs preferred, then committed import dates); uncovered dates use the daily-summary cache/API. Archives are snapshots without a freshness guarantee. Compare daily steps and total/active/basal kcal between date and baseline_date. Returns both daily analyses and changes: absolute = current - baseline; percent = absolute / baseline * 100, without rounding or capping. Missing operands give null changes; a zero baseline or nonrepresentable percentage gives null percent while preserving the absolute change. Absent source is explicit; read failures remain errors. Uses at most two daily-summary reads and their existing cache; equal dates use one read. Dates may be in either order. No estimation, medical advice, timezone conversion.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DailyComparisonInput) (*mcp.CallToolResult, analysis.DailyActivityComparison, error) {
		return compareDailyActivity(ctx, reader, input)
	})
}

func compareDailyActivity(ctx context.Context, reader HealthReader, input DailyComparisonInput) (*mcp.CallToolResult, analysis.DailyActivityComparison, error) {
	if !validDate(input.BaselineDate) || !validDate(input.Date) {
		return nil, analysis.DailyActivityComparison{}, garmin.ErrInvalidDate
	}
	summaries, err := readActivitySummaries(ctx, reader, []string{input.BaselineDate, input.Date})
	if err != nil {
		return nil, analysis.DailyActivityComparison{}, publicError(err)
	}
	output, err := analysis.CompareDailyActivity(input.BaselineDate, input.Date, summaries[0], summaries[1])
	return nil, output, publicError(err)
}
