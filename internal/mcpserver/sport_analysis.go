package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func addSportAnalysisTools(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "analyze_sport_period",
		Description: "Summarize recorded Garmin activities for 1 to 366 explicit inclusive local dates. Reports active days, unique activity counts, duration (seconds), distance (meters) and calories (kcal), overall and by Garmin activity type. Numeric totals and averages use activities with measurements. An empty period has zero activities and null measurements. Reads historical activity archives and existing search caches, with bounded paging of uncovered windows. Excludes multisport child activities and omits GPS, activity IDs and free text from the report.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input PeriodInput) (*mcp.CallToolResult, analysis.SportPeriod, error) {
		dates, err := analysis.PeriodDates(input.StartDate, input.EndDate)
		if err != nil {
			return nil, analysis.SportPeriod{}, err
		}
		out, err := readSportPeriod(ctx, sportSources(reader), dates)
		return nil, out, sportError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "compare_sport_periods",
		Description: "Compare two explicit inclusive Garmin sport periods of 1 to 366 dates each. Returns both reports and changes in activity count and measured totals and averages for duration, distance and calories, overall and by Garmin activity type. Percent changes use the baseline; missing operands and zero baselines yield null percentages. Uses scoped archives and bounded paging; overlapping dates are read once per call. No normalization or extrapolation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input PeriodComparisonInput) (*mcp.CallToolResult, analysis.SportComparison, error) {
		beforeDates, err := analysis.PeriodDates(input.BaselineStartDate, input.BaselineEndDate)
		if err != nil {
			return nil, analysis.SportComparison{}, err
		}
		dates, err := analysis.PeriodDates(input.StartDate, input.EndDate)
		if err != nil {
			return nil, analysis.SportComparison{}, err
		}
		sources := sportSources(reader)
		before, err := readSportPeriod(ctx, sources, beforeDates)
		if err != nil {
			return nil, analysis.SportComparison{}, sportError(err)
		}
		after, err := readSportPeriod(ctx, sources, dates)
		if err != nil {
			return nil, analysis.SportComparison{}, sportError(err)
		}
		return nil, analysis.CompareSportPeriods(before, after), nil
	})
}

var errSportBudget = errors.New("Activity page budget exceeded; narrow the periods or import activity history")

func sportError(err error) error {
	if errors.Is(err, errSportBudget) {
		return errSportBudget
	}
	return publicError(err)
}

func readSportPeriod(ctx context.Context, sources *periodSources[garmin.Activity], dates []string) (analysis.SportPeriod, error) {
	rows, err := sources.read(ctx, dates)
	if err != nil {
		return analysis.SportPeriod{}, err
	}
	out, err := analysis.AnalyzeSportPeriod(dates, rows)
	if err != nil {
		return analysis.SportPeriod{}, err
	}
	return out, ctx.Err()
}

type sportArchives interface {
	ArchivedActivities(context.Context, string, string) (map[string][]garmin.Activity, error)
}

var _ sportArchives = (*garmin.Client)(nil)

func sportSources(reader HealthReader) *periodSources[garmin.Activity] {
	remainingPages := 400
	sources := &periodSources[garmin.Activity]{window: 366, live: func(ctx context.Context, start, end string) (map[string][]garmin.Activity, error) {
		out := make(map[string][]garmin.Activity)
		for offset := 0; ; {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if remainingPages == 0 {
				return nil, errSportBudget
			}
			remainingPages--
			page, err := reader.SearchActivities(ctx, garmin.ActivitySearch{StartDate: start, EndDate: end, Start: offset, Limit: garmin.MaxActivityPageSize})
			if errors.Is(err, garmin.ErrNoData) {
				return out, nil
			}
			if err != nil {
				return nil, err
			}
			if len(page) == 0 {
				return out, nil
			}
			if len(page) > garmin.MaxActivityPageSize {
				return nil, garmin.ErrInvalidResponse
			}
			for _, activity := range page {
				date, err := garmin.ActivityCalendarDate(activity, start, end)
				if err != nil {
					return nil, err
				}
				out[date] = append(out[date], activity)
			}
			offset += len(page)
		}
	}}
	if source, ok := reader.(sportArchives); ok {
		sources.archive = source.ArchivedActivities
	}
	return sources
}
