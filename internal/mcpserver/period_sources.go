package mcpserver

import (
	"context"
	"errors"
	"time"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type loadPeriodRows[T any] func(context.Context, string, string) (map[string][]T, error)

type periodSources[T any] struct {
	window  int
	archive loadPeriodRows[T]
	live    loadPeriodRows[T]
	memo    map[string][]T
}

func (s *periodSources[T]) read(ctx context.Context, dates []string) (map[string][]T, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	first, last := "", ""
	for _, date := range dates {
		if _, ok := s.memo[date]; !ok {
			if first == "" {
				first = date
			}
			last = date
		}
	}
	if s.memo == nil {
		s.memo = make(map[string][]T)
	}
	if first != "" && s.archive != nil {
		archived, err := s.archive(ctx, first, last)
		if err != nil {
			return nil, err
		}
		for _, date := range dates {
			if _, seen := s.memo[date]; !seen {
				if rows, covered := archived[date]; covered {
					s.memo[date] = rows
				}
			}
		}
	}
	out := make(map[string][]T, len(dates))
	for start := 0; start < len(dates); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if rows, ok := s.memo[dates[start]]; ok {
			out[dates[start]] = rows
			start++
			continue
		}
		end := start + 1
		for end < len(dates) && end-start < s.window {
			if _, covered := s.memo[dates[end]]; covered {
				break
			}
			end++
		}
		rows, err := s.live(ctx, dates[start], dates[end-1])
		if errors.Is(err, garmin.ErrNoData) {
			rows = nil
		} else if err != nil {
			return nil, err
		}
		for ; start < end; start++ {
			date := dates[start]
			s.memo[date] = rows[date]
			out[date] = rows[date]
		}
	}
	return out, ctx.Err()
}

func readDailyRows[T any](read func(context.Context, string) (*T, error), dateOf func(T) string) loadPeriodRows[T] {
	return func(ctx context.Context, start, _ string) (map[string][]T, error) {
		row, err := read(ctx, start)
		if err != nil {
			return nil, err
		}
		if row == nil || dateOf(*row) != start {
			return nil, garmin.ErrInvalidResponse
		}
		return map[string][]T{start: {*row}}, nil
	}
}

func readDatedRows[T any](read func(context.Context, string, string) ([]T, error), dateOf func(T) string, keepAll bool) loadPeriodRows[T] {
	return func(ctx context.Context, start, end string) (map[string][]T, error) {
		rows, err := read(ctx, start, end)
		if err != nil {
			return nil, err
		}
		out := make(map[string][]T)
		for _, row := range rows {
			date := dateOf(row)
			if !dateInWindow(date, start, end) {
				return nil, garmin.ErrInvalidResponse
			}
			// Match historical imports: weight retains each entry and daily
			// summary datasets retain the first record for a date.
			if keepAll || len(out[date]) == 0 {
				out[date] = append(out[date], row)
			}
		}
		return out, nil
	}
}

func dateInWindow(date, start, end string) bool {
	parsed, err := time.Parse(time.DateOnly, date)
	return err == nil && parsed.Format(time.DateOnly) == date && start <= date && date <= end
}

type PeriodInput struct {
	StartDate string `json:"start_date" jsonschema:"First Garmin calendar date in YYYY-MM-DD format, inclusive; explicit daily, weekly, monthly or yearly bounds, at most 366 dates"`
	EndDate   string `json:"end_date" jsonschema:"Last Garmin calendar date in YYYY-MM-DD format, inclusive, not before start_date"`
}

type PeriodComparisonInput struct {
	BaselineStartDate string `json:"baseline_start_date" jsonschema:"First reference Garmin calendar date in YYYY-MM-DD format, inclusive"`
	BaselineEndDate   string `json:"baseline_end_date" jsonschema:"Last reference calendar date, inclusive; reference period may contain 1 to 366 dates"`
	StartDate         string `json:"start_date" jsonschema:"First current Garmin calendar date in YYYY-MM-DD format, inclusive"`
	EndDate           string `json:"end_date" jsonschema:"Last current calendar date, inclusive; current period may contain 1 to 366 dates"`
}
