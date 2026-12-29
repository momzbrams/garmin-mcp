package analysis

import (
	"time"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// MonthlyActivity uses the same coverage and statistics contract as a week.
type MonthlyActivity = ActivityPeriod

// MonthDates returns every date of the containing calendar month, including
// leap days. No timezone conversion or truncation to the current date is used.
func MonthDates(date string) ([]string, error) {
	anchor, err := time.Parse(time.DateOnly, date)
	if err != nil || anchor.Format(time.DateOnly) != date {
		return nil, garmin.ErrInvalidDate
	}
	start := time.Date(anchor.Year(), anchor.Month(), 1, 0, 0, 0, 0, time.UTC)
	last := start.AddDate(0, 1, -1)
	dates := make([]string, last.Day())
	for i := range dates {
		dates[i] = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	return dates, nil
}

// AnalyzeMonthlyActivity accepts one summary per calendar day in chronological
// order. A nil element is an absent source; the full month must be represented.
func AnalyzeMonthlyActivity(date string, summaries []*garmin.DailySummary) (MonthlyActivity, error) {
	dates, err := MonthDates(date)
	if err != nil {
		return MonthlyActivity{}, err
	}
	return analyzeActivityPeriod(dates, summaries)
}
