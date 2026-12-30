package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type MonthlyComparisonInput struct {
	BaselineDate string `json:"baseline_date" jsonschema:"Reference Garmin calendar date in YYYY-MM-DD format; selects its full calendar month"`
	Date         string `json:"date" jsonschema:"Garmin calendar date selecting the month to compare; dates may select the same month or be in either chronological order"`
}

func addMonthlyActivityComparisonTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "compare_monthly_activity",
		Description: "Compare steps and total/active/basal kcal for the full calendar months containing baseline_date and date (28 to 31 days each). Returns both monthly analyses with coverage and per-metric total and daily_average changes: absolute = current - baseline; percent = absolute / baseline * 100. Totals include measured days only; averages divide by each metric's measured days. Different month lengths and missing days are not normalized or extrapolated. measured_days_equal compares coverage counts, not completeness. Missing operands give null changes; zero baseline or nonrepresentable percent gives null percent while preserving absolute. Reads local summary archives first (completed refresh catalogs preferred, then committed import dates); uncovered dates use the daily-summary cache/API. Archives are snapshots without a freshness guarantee. At most 62 daily reads; same-month anchors read the month once, even without cache. Invalid dates/data and failed reads return errors without partial output. No timezone conversion or medical interpretation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input MonthlyComparisonInput) (*mcp.CallToolResult, analysis.MonthlyActivityComparison, error) {
		return compareMonthlyActivity(ctx, reader, input)
	})
}

func compareMonthlyActivity(ctx context.Context, reader HealthReader, input MonthlyComparisonInput) (*mcp.CallToolResult, analysis.MonthlyActivityComparison, error) {
	anchors := [2]string{input.BaselineDate, input.Date}
	var dates [2][]string
	// Validate both months before accessing archives or the upstream reader.
	for i, anchor := range anchors {
		var err error
		dates[i], err = analysis.MonthDates(anchor)
		if err != nil {
			return nil, analysis.MonthlyActivityComparison{}, err
		}
	}
	var summaries [2][]*garmin.DailySummary
	for month := range anchors {
		if month == 1 && dates[0][0] == dates[1][0] {
			summaries[1] = summaries[0]
			continue
		}
		data, err := readActivitySummaries(ctx, reader, dates[month])
		if err != nil {
			return nil, analysis.MonthlyActivityComparison{}, publicError(err)
		}
		// Stop before reading another month if the first aggregate is invalid.
		if _, err := analysis.AnalyzeMonthlyActivity(anchors[month], data); err != nil {
			return nil, analysis.MonthlyActivityComparison{}, publicError(err)
		}
		summaries[month] = data
	}
	if err := ctx.Err(); err != nil {
		return nil, analysis.MonthlyActivityComparison{}, publicError(err)
	}
	output, err := analysis.CompareMonthlyActivity(input.BaselineDate, input.Date, summaries[0], summaries[1])
	return nil, output, publicError(err)
}
