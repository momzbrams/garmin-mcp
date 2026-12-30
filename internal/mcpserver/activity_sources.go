package mcpserver

import (
	"context"
	"errors"

	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// Optional capability preserves the HealthReader contract for existing callers.
type activityArchiveReader interface {
	ArchivedDailySummaries(context.Context, string, string) (map[string]*garmin.DailySummary, error)
}

func readActivitySummaries(ctx context.Context, reader HealthReader, dates []string) ([]*garmin.DailySummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var archived map[string]*garmin.DailySummary
	if source, ok := reader.(activityArchiveReader); ok && len(dates) > 0 {
		first, last := dates[0], dates[0]
		for _, date := range dates {
			first, last = min(first, date), max(last, date)
		}
		var err error
		archived, err = source.ArchivedDailySummaries(ctx, first, last)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*garmin.DailySummary, len(dates))
	seen := make(map[string]*garmin.DailySummary, len(dates))
	for i, date := range dates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, found := seen[date]
		if !found {
			data, found = archived[date]
			if !found {
				var err error
				data, err = reader.DailySummary(ctx, date)
				if errors.Is(err, garmin.ErrNoData) {
					data = nil
				} else if err != nil {
					return nil, err
				}
			}
			if _, err := analysis.AnalyzeDailyActivity(date, data); err != nil {
				return nil, err
			}
			seen[date] = data
		}
		out[i] = data
	}
	return out, ctx.Err()
}
