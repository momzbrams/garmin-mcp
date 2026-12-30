package analysis

import (
	"time"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// YearlyActivity retains the shared period statistics and coverage contract.
type YearlyActivity = ActivityPeriod

// YearDates returns the full containing calendar year, including leap days.
// Years 0000 through 9999 are supported without truncation to today's date.
func YearDates(date string) ([]string, error) {
	anchor, err := time.Parse(time.DateOnly, date)
	if err != nil || anchor.Format(time.DateOnly) != date {
		return nil, garmin.ErrInvalidDate
	}
	start := time.Date(anchor.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
	last := start.AddDate(1, 0, -1)
	dates := make([]string, last.YearDay())
	for i := range dates {
		dates[i] = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	return dates, nil
}

// AnalyzeYearlyActivity accepts one summary per calendar day in chronological
// order. Nil means absent; aggregation never normalizes or extrapolates coverage.
func AnalyzeYearlyActivity(date string, summaries []*garmin.DailySummary) (YearlyActivity, error) {
	dates, err := YearDates(date)
	if err != nil {
		return YearlyActivity{}, err
	}
	return analyzeActivityPeriod(dates, summaries)
}
