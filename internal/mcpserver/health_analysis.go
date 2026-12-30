package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type HealthPeriodInput struct {
	PeriodInput
	Group string `json:"group" jsonschema:"One of recovery (HRV, Body Battery, stress), cardiovascular (heart rate and SpO2), body_composition (weight and related metrics) or aerobic_fitness (VO2 max by sport)"`
}

type HealthComparisonInput struct {
	PeriodComparisonInput
	Group string `json:"group" jsonschema:"One of recovery, cardiovascular, body_composition or aerobic_fitness; used for both periods"`
}

func addHealthAnalysisTools(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "analyze_health_period",
		Description: "Analyze Garmin health metrics for 1 to 366 explicit inclusive dates. Select recovery (nightly HRV, Body Battery charge/drain, stress), cardiovascular (daily resting/min/max heart rate and SpO2), body_composition (weight and related measurements), or aerobic_fitness (generic, cycling and rowing VO2 max). Reports source dates and measured-day averages per metric, plus totals for stress durations. Multiple weight samples are averaged per date before computing period averages. Reads local historical archives first, then existing caches and official endpoints. Missing values remain null; measured zero counts. Archives are snapshots. No diagnostic interpretation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input HealthPeriodInput) (*mcp.CallToolResult, analysis.HealthPeriod, error) {
		dates, err := analysis.PeriodDates(input.StartDate, input.EndDate)
		if err != nil {
			return nil, analysis.HealthPeriod{}, err
		}
		report, err := healthReport(reader, input.Group)
		if err != nil {
			return nil, analysis.HealthPeriod{}, err
		}
		out, err := report(ctx, dates)
		return nil, out, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "compare_health_periods",
		Description: "Compare two explicit inclusive 1 to 366 day periods for one health group from analyze_health_period. Returns both reports and changes in daily averages and stress-duration totals with coverage counts. Absolute changes are current minus baseline. Percent changes divide by the baseline, with null for unavailable or zero baselines. Overlapping dates are read once per dataset per call. No normalization, extrapolation or diagnostic interpretation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input HealthComparisonInput) (*mcp.CallToolResult, analysis.HealthComparison, error) {
		beforeDates, err := analysis.PeriodDates(input.BaselineStartDate, input.BaselineEndDate)
		if err != nil {
			return nil, analysis.HealthComparison{}, err
		}
		dates, err := analysis.PeriodDates(input.StartDate, input.EndDate)
		if err != nil {
			return nil, analysis.HealthComparison{}, err
		}
		report, err := healthReport(reader, input.Group)
		if err != nil {
			return nil, analysis.HealthComparison{}, err
		}
		before, err := report(ctx, beforeDates)
		if err != nil {
			return nil, analysis.HealthComparison{}, publicError(err)
		}
		after, err := report(ctx, dates)
		if err != nil {
			return nil, analysis.HealthComparison{}, publicError(err)
		}
		return nil, analysis.CompareHealthPeriods(before, after), nil
	})
}

type healthArchives interface {
	ArchivedHRV(context.Context, string, string) (map[string][]garmin.HRV, error)
	ArchivedBodyBattery(context.Context, string, string) (map[string][]garmin.BodyBatteryReport, error)
	ArchivedStress(context.Context, string, string) (map[string][]garmin.StressSummary, error)
	ArchivedHeartRate(context.Context, string, string) (map[string][]garmin.HeartRate, error)
	ArchivedSpO2(context.Context, string, string) (map[string][]garmin.SpO2, error)
	ArchivedWeight(context.Context, string, string) (map[string][]garmin.WeightEntry, error)
	ArchivedVO2Max(context.Context, string, string) (map[string][]garmin.VO2MaxSummary, error)
}

var _ healthArchives = (*garmin.Client)(nil)

func optionalHealthArchive[T any](source healthArchives, method func(healthArchives, context.Context, string, string) (map[string][]T, error)) loadPeriodRows[T] {
	if source == nil {
		return nil
	}
	return func(ctx context.Context, start, end string) (map[string][]T, error) {
		return method(source, ctx, start, end)
	}
}

type healthDatasetReader struct {
	name string
	read func(context.Context, []string) (analysis.HealthDataset, error)
}

func healthDataset[T any](name string, sources periodSources[T], analyze func([]string, map[string][]T) (analysis.HealthDataset, error)) healthDatasetReader {
	return healthDatasetReader{name: name, read: func(ctx context.Context, dates []string) (analysis.HealthDataset, error) {
		rows, err := sources.read(ctx, dates)
		if err != nil {
			return analysis.HealthDataset{}, err
		}
		return analyze(dates, rows)
	}}
}

func healthReport(reader HealthReader, group string) (func(context.Context, []string) (analysis.HealthPeriod, error), error) {
	history, _ := reader.(healthArchives)
	var datasets []healthDatasetReader
	switch group {
	case "recovery":
		datasets = []healthDatasetReader{
			healthDataset("hrv", periodSources[garmin.HRV]{
				window:  1,
				archive: optionalHealthArchive(history, healthArchives.ArchivedHRV),
				live: readDailyRows(reader.DailyHRV, func(row garmin.HRV) string {
					if row.Summary != nil {
						return row.Summary.CalendarDate
					}
					return ""
				}),
			}, analysis.AnalyzeHRV),
			healthDataset("body_battery", periodSources[garmin.BodyBatteryReport]{
				window:  31,
				archive: optionalHealthArchive(history, healthArchives.ArchivedBodyBattery),
				live:    readDatedRows(reader.BodyBatteryReports, func(row garmin.BodyBatteryReport) string { return row.Date }, false),
			}, analysis.AnalyzeBodyBattery),
			healthDataset("stress", periodSources[garmin.StressSummary]{
				window:  28,
				archive: optionalHealthArchive(history, healthArchives.ArchivedStress),
				live:    readDatedRows(reader.StressSummaries, func(row garmin.StressSummary) string { return row.CalendarDate }, false),
			}, analysis.AnalyzeStress),
		}
	case "cardiovascular":
		datasets = []healthDatasetReader{
			healthDataset("heart_rate", periodSources[garmin.HeartRate]{
				window:  1,
				archive: optionalHealthArchive(history, healthArchives.ArchivedHeartRate),
				live: readDailyRows(reader.DailyHeartRate, func(row garmin.HeartRate) string {
					if row.CalendarDate != nil {
						return row.CalendarDate.LocalDate
					}
					return ""
				}),
			}, analysis.AnalyzeHeartRate),
			healthDataset("spo2", periodSources[garmin.SpO2]{
				window:  1,
				archive: optionalHealthArchive(history, healthArchives.ArchivedSpO2),
				live:    readDailyRows(reader.DailySpO2, func(row garmin.SpO2) string { return row.CalendarDate }),
			}, analysis.AnalyzeSpO2),
		}
	case "body_composition":
		datasets = []healthDatasetReader{
			healthDataset("weight", periodSources[garmin.WeightEntry]{
				window:  364,
				archive: optionalHealthArchive(history, healthArchives.ArchivedWeight),
				live:    readDatedRows(reader.WeightEntries, func(row garmin.WeightEntry) string { return row.CalendarDate }, true),
			}, analysis.AnalyzeWeight),
		}
	case "aerobic_fitness":
		source := &periodSources[garmin.VO2MaxSummary]{
			window:  31,
			archive: optionalHealthArchive(history, healthArchives.ArchivedVO2Max),
			live:    readVO2MaxRows(reader),
		}
		datasets = []healthDatasetReader{
			vo2MaxDataset("generic", source, func(row garmin.VO2MaxSummary) *garmin.VO2MaxMeasurement { return row.Generic }),
			vo2MaxDataset("cycling", source, func(row garmin.VO2MaxSummary) *garmin.VO2MaxMeasurement { return row.Cycling }),
			vo2MaxDataset("rowing", source, func(row garmin.VO2MaxSummary) *garmin.VO2MaxMeasurement { return row.Rowing }),
		}
	default:
		return nil, errors.New("group must be recovery, cardiovascular, body_composition or aerobic_fitness")
	}

	return func(ctx context.Context, dates []string) (analysis.HealthPeriod, error) {
		out := analysis.HealthPeriod{Group: group, StartDate: dates[0], EndDate: dates[len(dates)-1], CalendarDays: len(dates), Datasets: make(map[string]analysis.HealthDataset, len(datasets))}
		for _, dataset := range datasets {
			data, err := dataset.read(ctx, dates)
			if err != nil {
				return analysis.HealthPeriod{}, err
			}
			out.Datasets[dataset.name] = data
		}
		return out, ctx.Err()
	}, nil
}

func readVO2MaxRows(reader HealthReader) loadPeriodRows[garmin.VO2MaxSummary] {
	return func(ctx context.Context, start, end string) (map[string][]garmin.VO2MaxSummary, error) {
		rows, err := reader.VO2MaxSummaries(ctx, start, end)
		if err != nil {
			return nil, err
		}
		out := make(map[string][]garmin.VO2MaxSummary)
		for _, row := range rows {
			if row.Generic == nil && row.Cycling == nil && row.Rowing == nil {
				return nil, garmin.ErrInvalidResponse
			}
			for i, measurement := range []*garmin.VO2MaxMeasurement{row.Generic, row.Cycling, row.Rowing} {
				if measurement == nil {
					continue
				}
				if !dateInWindow(measurement.CalendarDate, start, end) {
					return nil, garmin.ErrInvalidResponse
				}
				var dated garmin.VO2MaxSummary
				slots := [...]**garmin.VO2MaxMeasurement{&dated.Generic, &dated.Cycling, &dated.Rowing}
				*slots[i] = measurement
				out[measurement.CalendarDate] = append(out[measurement.CalendarDate], dated)
			}
		}
		return out, nil
	}
}

func vo2MaxDataset(name string, source *periodSources[garmin.VO2MaxSummary], selectSport func(garmin.VO2MaxSummary) *garmin.VO2MaxMeasurement) healthDatasetReader {
	return healthDatasetReader{name: name, read: func(ctx context.Context, dates []string) (analysis.HealthDataset, error) {
		rows, err := source.read(ctx, dates)
		if err != nil {
			return analysis.HealthDataset{}, err
		}
		measurements := make(map[string][]garmin.VO2MaxMeasurement)
		for date, items := range rows {
			for _, item := range items {
				if measurement := selectSport(item); measurement != nil {
					measurements[date] = []garmin.VO2MaxMeasurement{*measurement}
					break // Match imports: the first observation per date and sport wins.
				}
			}
		}
		return analysis.AnalyzeVO2Max(dates, measurements)
	}}
}
