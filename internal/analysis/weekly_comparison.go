package analysis

import "github.com/momzbrams/garmin-mcp/internal/garmin"

// FloatChange describes a signed change in a floating-point statistic.
type FloatChange struct {
	Absolute *float64 `json:"absolute"`
	Percent  *float64 `json:"percent"`
}

type WeeklyStepChanges struct {
	Total             StepChange  `json:"total"`
	DailyAverage      FloatChange `json:"daily_average"`
	MeasuredDaysEqual bool        `json:"measured_days_equal"`
}

type WeeklyCalorieChanges struct {
	Total             CalorieChange `json:"total"`
	DailyAverage      FloatChange   `json:"daily_average"`
	MeasuredDaysEqual bool          `json:"measured_days_equal"`
}

type WeeklyActivityChanges struct {
	Steps              WeeklyStepChanges    `json:"steps"`
	TotalKilocalories  WeeklyCalorieChanges `json:"total_kilocalories"`
	ActiveKilocalories WeeklyCalorieChanges `json:"active_kilocalories"`
	BasalKilocalories  WeeklyCalorieChanges `json:"basal_kilocalories"`
}

// ActivityPeriodComparison retains both periods' daily data and coverage.
// Totals are compared as measured, without normalization or extrapolation.
type ActivityPeriodComparison struct {
	Baseline ActivityPeriod        `json:"baseline"`
	Current  ActivityPeriod        `json:"current"`
	Changes  WeeklyActivityChanges `json:"changes"`
}

// WeeklyActivityComparison preserves the weekly comparison contract.
type WeeklyActivityComparison = ActivityPeriodComparison

// CompareWeeklyActivity reuses validated weekly aggregates and daily-change
// arithmetic. Each input is Monday-ordered; nil days represent missing sources.
func CompareWeeklyActivity(baselineDate, date string, baseline, current [7]*garmin.DailySummary) (WeeklyActivityComparison, error) {
	before, err := AnalyzeWeeklyActivity(baselineDate, baseline)
	if err != nil {
		return WeeklyActivityComparison{}, err
	}
	after, err := AnalyzeWeeklyActivity(date, current)
	if err != nil {
		return WeeklyActivityComparison{}, err
	}
	return compareActivityPeriods(before, after), nil
}

func compareActivityPeriods(before, after ActivityPeriod) ActivityPeriodComparison {
	out := ActivityPeriodComparison{Baseline: before, Current: after}
	out.Changes.Steps = periodIntegerChanges(before.Steps, after.Steps)
	out.Changes.TotalKilocalories = weeklyCalorieChanges(before.TotalKilocalories, after.TotalKilocalories)
	out.Changes.ActiveKilocalories = weeklyCalorieChanges(before.ActiveKilocalories, after.ActiveKilocalories)
	out.Changes.BasalKilocalories = weeklyCalorieChanges(before.BasalKilocalories, after.BasalKilocalories)
	return out
}

func weeklyCalorieChanges(before, after CalorieStatistics) WeeklyCalorieChanges {
	return WeeklyCalorieChanges{
		Total:             calorieChange(before.Total, after.Total),
		DailyAverage:      FloatChange(calorieChange(before.DailyAverage, after.DailyAverage)),
		MeasuredDaysEqual: before.MeasuredDays == after.MeasuredDays,
	}
}

func periodIntegerChanges(before, after StepStatistics) WeeklyStepChanges {
	out := WeeklyStepChanges{}
	out.MeasuredDaysEqual = before.MeasuredDays == after.MeasuredDays
	out.DailyAverage = FloatChange(calorieChange(before.DailyAverage, after.DailyAverage))
	if before.Total != nil && after.Total != nil {
		delta := *after.Total - *before.Total
		out.Total = StepChange{Absolute: &delta, Percent: changePercent(float64(delta), float64(*before.Total))}
	}
	return out
}
