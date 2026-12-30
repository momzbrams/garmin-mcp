package analysis

import "github.com/momzbrams/garmin-mcp/internal/garmin"

// MonthlyActivityComparison shares the weekly changes and coverage contract.
type MonthlyActivityComparison = ActivityPeriodComparison

// CompareMonthlyActivity compares complete calendar months as measured. Each
// input must have one entry per date, with nil entries for unavailable sources.
// Different month lengths and incomplete coverage are never normalized.
func CompareMonthlyActivity(baselineDate, date string, baseline, current []*garmin.DailySummary) (MonthlyActivityComparison, error) {
	before, err := AnalyzeMonthlyActivity(baselineDate, baseline)
	if err != nil {
		return MonthlyActivityComparison{}, err
	}
	after, err := AnalyzeMonthlyActivity(date, current)
	if err != nil {
		return MonthlyActivityComparison{}, err
	}
	return compareActivityPeriods(before, after), nil
}
