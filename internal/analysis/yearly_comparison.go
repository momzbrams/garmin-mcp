package analysis

import "github.com/momzbrams/garmin-mcp/internal/garmin"

// YearlyActivityComparison shares the weekly changes and coverage contract.
type YearlyActivityComparison = ActivityPeriodComparison

// CompareYearlyActivity compares complete calendar years as measured. Each
// input must have one entry per date, with nil entries for unavailable sources.
// Different year lengths and incomplete coverage are never normalized.
func CompareYearlyActivity(baselineDate, date string, baseline, current []*garmin.DailySummary) (YearlyActivityComparison, error) {
	before, err := AnalyzeYearlyActivity(baselineDate, baseline)
	if err != nil {
		return YearlyActivityComparison{}, err
	}
	after, err := AnalyzeYearlyActivity(date, current)
	if err != nil {
		return YearlyActivityComparison{}, err
	}
	return compareActivityPeriods(before, after), nil
}
