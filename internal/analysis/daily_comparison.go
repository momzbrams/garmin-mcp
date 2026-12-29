package analysis

import (
	"math"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type StepChange struct {
	Absolute *int64   `json:"absolute"`
	Percent  *float64 `json:"percent"`
}

type CalorieChange struct {
	Absolute *float64 `json:"absolute"`
	Percent  *float64 `json:"percent"`
}

type DailyActivityChanges struct {
	Steps              StepChange    `json:"steps"`
	TotalKilocalories  CalorieChange `json:"total_kilocalories"`
	ActiveKilocalories CalorieChange `json:"active_kilocalories"`
	BasalKilocalories  CalorieChange `json:"basal_kilocalories"`
}

// DailyActivityComparison retains each day's availability and configured goal.
// Changes are current minus baseline. Null means unavailable, never unchanged.
type DailyActivityComparison struct {
	Baseline DailyActivity        `json:"baseline"`
	Current  DailyActivity        `json:"current"`
	Changes  DailyActivityChanges `json:"changes"`
}

// CompareDailyActivity reuses the daily analysis's validation and semantics.
// Dates may be equal or in either order; the caller explicitly selects the
// baseline. No missing measurements are estimated and inputs are never mutated.
func CompareDailyActivity(baselineDate, date string, baseline, current *garmin.DailySummary) (DailyActivityComparison, error) {
	before, err := AnalyzeDailyActivity(baselineDate, baseline)
	if err != nil {
		return DailyActivityComparison{}, err
	}
	after, err := AnalyzeDailyActivity(date, current)
	if err != nil {
		return DailyActivityComparison{}, err
	}
	out := DailyActivityComparison{Baseline: before, Current: after}
	if before.Steps != nil && after.Steps != nil {
		// Both counts are nonnegative int64 values, so their difference fits.
		delta := *after.Steps - *before.Steps
		out.Changes.Steps = StepChange{Absolute: &delta, Percent: changePercent(float64(delta), float64(*before.Steps))}
	}
	out.Changes.TotalKilocalories = calorieChange(before.TotalKilocalories, after.TotalKilocalories)
	out.Changes.ActiveKilocalories = calorieChange(before.ActiveKilocalories, after.ActiveKilocalories)
	out.Changes.BasalKilocalories = calorieChange(before.BasalKilocalories, after.BasalKilocalories)
	return out, nil
}

func calorieChange(baseline, current *float64) CalorieChange {
	if baseline == nil || current == nil {
		return CalorieChange{}
	}
	delta := *current - *baseline
	return CalorieChange{Absolute: &delta, Percent: changePercent(delta, *baseline)}
}

func changePercent(delta, baseline float64) *float64 {
	if baseline == 0 {
		return nil
	}
	percent := delta / baseline * 100
	// A finite absolute change can have an unrepresentable relative change.
	// Keep the absolute result, with explicit null instead of invalid JSON.
	if math.IsInf(percent, 0) || math.IsNaN(percent) {
		return nil
	}
	return &percent
}
