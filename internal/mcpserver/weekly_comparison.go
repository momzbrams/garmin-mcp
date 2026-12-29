package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type WeeklyComparisonInput struct {
	BaselineDate string `json:"baseline_date" jsonschema:"Reference Garmin calendar date in YYYY-MM-DD format; selects its Monday-through-Sunday week"`
	Date         string `json:"date" jsonschema:"Garmin calendar date selecting the week to compare; dates may select the same week or be in either chronological order"`
}

func addWeeklyActivityComparisonTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "compare_weekly_activity",
		Description: "Compare Monday-through-Sunday step and calorie statistics for the weeks containing date and baseline_date. Returns both weekly analyses with coverage and per-metric total and daily_average changes: absolute = current - baseline; percent = absolute / baseline * 100. measured_days_equal compares each metric's coverage counts, not completeness. Totals compare measured days only; averages use each metric's own measured days. No normalization or extrapolation. Missing operands give null changes; zero baseline or nonrepresentable percent gives null percent while preserving absolute. At most fourteen daily-summary reads reuse the existing cache; same-week anchors use seven even without cache. Invalid dates/data and failed reads return errors without partial output. No timezone conversion, medical interpretation or archive traversal.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input WeeklyComparisonInput) (*mcp.CallToolResult, analysis.WeeklyActivityComparison, error) {
		return compareWeeklyActivity(ctx, reader, input)
	})
}

func compareWeeklyActivity(ctx context.Context, reader HealthReader, input WeeklyComparisonInput) (*mcp.CallToolResult, analysis.WeeklyActivityComparison, error) {
	anchors := [2]string{input.BaselineDate, input.Date}
	var dates [2][7]string
	// Validate both complete weeks before any read.
	for i, anchor := range anchors {
		var err error
		dates[i], err = analysis.WeekDates(anchor)
		if err != nil {
			return nil, analysis.WeeklyActivityComparison{}, err
		}
	}
	var summaries [2][7]*garmin.DailySummary
	for week := range anchors {
		if week == 1 && dates[0] == dates[1] {
			summaries[1] = summaries[0]
			continue
		}
		for day, date := range dates[week] {
			if err := ctx.Err(); err != nil {
				return nil, analysis.WeeklyActivityComparison{}, publicError(err)
			}
			data, err := reader.DailySummary(ctx, date)
			if errors.Is(err, garmin.ErrNoData) {
				data = nil
			} else if err != nil {
				return nil, analysis.WeeklyActivityComparison{}, publicError(err)
			}
			if _, err := analysis.AnalyzeDailyActivity(date, data); err != nil {
				return nil, analysis.WeeklyActivityComparison{}, publicError(err)
			}
			summaries[week][day] = data
		}
		// Do not fetch a second week after invalid aggregate data in the first.
		if _, err := analysis.AnalyzeWeeklyActivity(anchors[week], summaries[week]); err != nil {
			return nil, analysis.WeeklyActivityComparison{}, publicError(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, analysis.WeeklyActivityComparison{}, publicError(err)
	}
	output, err := analysis.CompareWeeklyActivity(input.BaselineDate, input.Date, summaries[0], summaries[1])
	return nil, output, publicError(err)
}
