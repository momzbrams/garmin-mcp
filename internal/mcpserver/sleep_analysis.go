package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type SleepPeriodInput struct {
	StartDate string `json:"start_date" jsonschema:"First Garmin calendar date in YYYY-MM-DD format, inclusive; explicit daily, weekly, monthly or yearly bounds, at most 366 dates"`
	EndDate   string `json:"end_date" jsonschema:"Last Garmin calendar date in YYYY-MM-DD format, inclusive, not before start_date"`
}

type SleepComparisonInput struct {
	BaselineStartDate string `json:"baseline_start_date" jsonschema:"First reference Garmin calendar date in YYYY-MM-DD format, inclusive"`
	BaselineEndDate   string `json:"baseline_end_date" jsonschema:"Last reference calendar date, inclusive; reference period may contain 1 to 366 dates"`
	StartDate         string `json:"start_date" jsonschema:"First current Garmin calendar date in YYYY-MM-DD format, inclusive"`
	EndDate           string `json:"end_date" jsonschema:"Last current calendar date, inclusive; current period may contain 1 to 366 dates"`
}

func addSleepAnalysisTools(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "analyze_sleep_period",
		Description: "Analyze an explicit inclusive Garmin date range of 1 to 366 days for daily, weekly, monthly or yearly sleep reports. Groups sleep/nap/deep/light/REM/awake/unmeasurable durations in seconds, awakening counts, and daily averages of reported SpO2 (%), daily lowest SpO2 (%), respiration (breaths/min), heart rate (bpm) and sleep stress (unconverted Garmin value). Returns calendar_days, source_days/source_dates and separate measured_days per metric. Duration/count totals include measured dates only; averages use each metric's measured dates. Missing values are null, not zero-filled; measured zero counts as data. Reads scoped local sleep archives first, preferring completed refresh catalogs; uncovered dates use existing cached sleep-summary windows of at most 31 days (twelve for a wholly uncovered year; archive gaps can require more). Archives have no freshness guarantee. Dates, nonnegative finite values, saturation range and overflow are checked; errors return no partial report. No stage-sum inference, sleep-efficiency estimate, timezone conversion or diagnosis.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input SleepPeriodInput) (*mcp.CallToolResult, analysis.SleepPeriod, error) {
		dates, err := analysis.PeriodDates(input.StartDate, input.EndDate)
		if err != nil {
			return nil, analysis.SleepPeriod{}, err
		}
		data, err := readSleepSources(ctx, reader, dates, make(map[string]*garmin.Sleep))
		if err != nil {
			return nil, analysis.SleepPeriod{}, publicError(err)
		}
		output, err := analysis.AnalyzeSleepPeriod(input.StartDate, input.EndDate, data)
		return nil, output, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "compare_sleep_periods",
		Description: "Compare two explicit inclusive Garmin sleep periods, each 1 to 366 dates (daily through yearly). Returns both sleep analyses with per-metric coverage and total/daily-average changes for durations and awakening counts; physiological measurements compare daily averages only. absolute = current - baseline; percent = absolute / baseline * 100. Missing operands yield null changes; zero baseline or nonrepresentable percentage yields null percent while keeping absolute. measured_days_equal compares counts, not completeness. Unequal durations and missing dates are not normalized or extrapolated. Uses local sleep archives and existing cached windows of up to 31 dates; identical/overlapping dates are read once per call. Archives are snapshots without a freshness guarantee. Both periods validated before reads; errors/overflow/cancellation return no partial comparison. No timezone conversion, inferred sleep efficiency or medical interpretation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input SleepComparisonInput) (*mcp.CallToolResult, analysis.SleepComparison, error) {
		return compareSleepSources(ctx, reader, input)
	})
}

func compareSleepSources(ctx context.Context, reader HealthReader, input SleepComparisonInput) (*mcp.CallToolResult, analysis.SleepComparison, error) {
	beforeDates, err := analysis.PeriodDates(input.BaselineStartDate, input.BaselineEndDate)
	if err != nil {
		return nil, analysis.SleepComparison{}, err
	}
	dates, err := analysis.PeriodDates(input.StartDate, input.EndDate)
	if err != nil {
		return nil, analysis.SleepComparison{}, err
	}
	memo := make(map[string]*garmin.Sleep)
	before, err := readSleepSources(ctx, reader, beforeDates, memo)
	if err != nil {
		return nil, analysis.SleepComparison{}, publicError(err)
	}
	// Do not read another period after an invalid baseline aggregate.
	if _, err := analysis.AnalyzeSleepPeriod(input.BaselineStartDate, input.BaselineEndDate, before); err != nil {
		return nil, analysis.SleepComparison{}, publicError(err)
	}
	after, err := readSleepSources(ctx, reader, dates, memo)
	if err != nil {
		return nil, analysis.SleepComparison{}, publicError(err)
	}
	output, err := analysis.CompareSleepPeriods(input.BaselineStartDate, input.BaselineEndDate, input.StartDate, input.EndDate, before, after)
	return nil, output, publicError(err)
}

type sleepArchiveReader interface {
	ArchivedSleepSummaries(context.Context, string, string) (map[string]*garmin.Sleep, error)
}

func readSleepSources(ctx context.Context, reader HealthReader, dates []string, memo map[string]*garmin.Sleep) ([]*garmin.Sleep, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Reuse overlapping dates before consulting another archive snapshot.
	needed := false
	for _, date := range dates {
		if _, ok := memo[date]; !ok {
			needed = true
			break
		}
	}
	if needed {
		if source, ok := reader.(sleepArchiveReader); ok {
			archived, err := source.ArchivedSleepSummaries(ctx, dates[0], dates[len(dates)-1])
			if err != nil {
				return nil, err
			}
			for _, date := range dates {
				if _, ok := memo[date]; !ok {
					if data, ok := archived[date]; ok {
						memo[date] = data
					}
				}
			}
		}
	}
	out := make([]*garmin.Sleep, len(dates))
	for i := 0; i < len(dates); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if data, ok := memo[dates[i]]; ok {
			if _, err := analysis.AnalyzeSleepPeriod(dates[i], dates[i], []*garmin.Sleep{data}); err != nil {
				return nil, err
			}
			out[i] = data
			i++
			continue
		}
		end := i + 1
		for end < len(dates) && end-i < 31 {
			if _, ok := memo[dates[end]]; ok {
				break
			}
			end++
		}
		data, err := reader.SleepSummaries(ctx, dates[i], dates[end-1])
		if errors.Is(err, garmin.ErrNoData) {
			data = nil
		} else if err != nil {
			return nil, err
		}
		byDate := make(map[string]*garmin.Sleep, len(data))
		for j := range data {
			date := data[j].CalendarDate
			if date < dates[i] || date > dates[end-1] {
				return nil, garmin.ErrInvalidResponse
			}
			if _, ok := byDate[date]; ok {
				return nil, garmin.ErrInvalidResponse
			}
			if _, err := analysis.AnalyzeSleepPeriod(date, date, []*garmin.Sleep{&data[j]}); err != nil {
				return nil, err
			}
			byDate[date] = &data[j]
		}
		for ; i < end; i++ {
			out[i] = byDate[dates[i]]
			memo[dates[i]] = out[i]
		}
	}
	return out, ctx.Err()
}
