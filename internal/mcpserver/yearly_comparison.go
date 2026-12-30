package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type YearlyComparisonInput struct {
	BaselineDate string `json:"baseline_date" jsonschema:"Reference Garmin calendar date in YYYY-MM-DD format; selects its full calendar year"`
	Date         string `json:"date" jsonschema:"Garmin calendar date selecting the year to compare; dates may select the same year or be in either chronological order"`
}

func addYearlyActivityComparisonTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "compare_yearly_activity",
		Description: "Compare steps and total/active/basal kcal for the full calendar years containing baseline_date and date (365 or 366 days each). Returns both yearly analyses with coverage and per-metric total and daily_average changes: absolute = current - baseline; percent = absolute / baseline * 100. Totals include measured days only; averages divide by each metric's measured days. Different year lengths and missing days are not normalized or extrapolated. measured_days_equal compares coverage counts, not completeness. Missing operands give null changes; zero baseline or nonrepresentable percent gives null percent while preserving absolute. Reads local summary archives first (completed refresh catalogs preferred, then committed import dates); uncovered dates use the daily-summary cache/API. Archives are snapshots without a freshness guarantee. At most 732 daily reads; same-year anchors read the year once, even without cache. Invalid dates/data and failed reads return errors without partial output. No timezone conversion or medical interpretation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input YearlyComparisonInput) (*mcp.CallToolResult, analysis.YearlyActivityComparison, error) {
		return compareYearlyActivity(ctx, reader, input)
	})
}

func compareYearlyActivity(ctx context.Context, reader HealthReader, input YearlyComparisonInput) (*mcp.CallToolResult, analysis.YearlyActivityComparison, error) {
	anchors := [2]string{input.BaselineDate, input.Date}
	var dates [2][]string
	// Validate both years before accessing archives or the upstream reader.
	for i, anchor := range anchors {
		var err error
		dates[i], err = analysis.YearDates(anchor)
		if err != nil {
			return nil, analysis.YearlyActivityComparison{}, err
		}
	}
	var summaries [2][]*garmin.DailySummary
	for year := range anchors {
		if year == 1 && dates[0][0] == dates[1][0] {
			summaries[1] = summaries[0]
			continue
		}
		data, err := readActivitySummaries(ctx, reader, dates[year])
		if err != nil {
			return nil, analysis.YearlyActivityComparison{}, publicError(err)
		}
		// Stop before reading another year if the first aggregate is invalid.
		if _, err := analysis.AnalyzeYearlyActivity(anchors[year], data); err != nil {
			return nil, analysis.YearlyActivityComparison{}, publicError(err)
		}
		summaries[year] = data
	}
	if err := ctx.Err(); err != nil {
		return nil, analysis.YearlyActivityComparison{}, publicError(err)
	}
	output, err := analysis.CompareYearlyActivity(input.BaselineDate, input.Date, summaries[0], summaries[1])
	return nil, output, publicError(err)
}
