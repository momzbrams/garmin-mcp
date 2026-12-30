package analysis

import "github.com/momzbrams/garmin-mcp/internal/garmin"

type AverageChanges struct {
	DailyAverage      FloatChange `json:"daily_average"`
	MeasuredDaysEqual bool        `json:"measured_days_equal"`
}

type SleepChanges struct {
	Durations    map[string]WeeklyStepChanges `json:"durations_seconds"`
	Counts       map[string]WeeklyStepChanges `json:"counts"`
	Measurements map[string]AverageChanges    `json:"measurements"`
}

type SleepComparison struct {
	Baseline SleepPeriod  `json:"baseline"`
	Current  SleepPeriod  `json:"current"`
	Changes  SleepChanges `json:"changes"`
}

// compareSleepPeriods uses the existing signed change arithmetic, comparing
// measured totals and their own daily averages without normalizing coverage.
func compareSleepPeriods(before, after SleepPeriod) SleepComparison {
	out := SleepComparison{Baseline: before, Current: after, Changes: SleepChanges{Durations: make(map[string]WeeklyStepChanges), Counts: make(map[string]WeeklyStepChanges), Measurements: make(map[string]AverageChanges)}}
	for _, key := range sleepDurations {
		out.Changes.Durations[key] = periodIntegerChanges(before.Durations[key], after.Durations[key])
	}
	out.Changes.Counts["awakenings"] = periodIntegerChanges(before.Counts["awakenings"], after.Counts["awakenings"])
	for _, key := range sleepMeasurements {
		out.Changes.Measurements[key] = averageChanges(before.Measurements[key], after.Measurements[key])
	}
	return out
}

func averageChanges(before, after AverageStatistics) AverageChanges {
	return AverageChanges{
		DailyAverage:      FloatChange(calorieChange(before.DailyAverage, after.DailyAverage)),
		MeasuredDaysEqual: before.MeasuredDays == after.MeasuredDays,
	}
}

// CompareSleepPeriods validates both periods before computing changes.
func CompareSleepPeriods(beforeStart, beforeEnd, start, end string, baseline, current []*garmin.Sleep) (SleepComparison, error) {
	before, err := AnalyzeSleepPeriod(beforeStart, beforeEnd, baseline)
	if err != nil {
		return SleepComparison{}, err
	}
	after, err := AnalyzeSleepPeriod(start, end, current)
	if err != nil {
		return SleepComparison{}, err
	}
	return compareSleepPeriods(before, after), nil
}
