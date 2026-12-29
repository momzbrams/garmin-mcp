// Package analysis computes descriptive insights from filtered Garmin data.
package analysis

import (
	"math"
	"time"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// DailyActivity describes steps and energy expenditure for one Garmin date.
// Null means unavailable. Percentages are descriptive, not recommendations.
type DailyActivity struct {
	Date                      string   `json:"date"`
	SourceAvailable           bool     `json:"source_available"`
	Steps                     *int64   `json:"steps"`
	StepGoal                  *int64   `json:"step_goal"`
	StepGoalPercent           *float64 `json:"step_goal_percent"`
	StepsRemaining            *int64   `json:"steps_remaining"`
	StepGoalMet               *bool    `json:"step_goal_met"`
	TotalKilocalories         *float64 `json:"total_kilocalories"`
	ActiveKilocalories        *float64 `json:"active_kilocalories"`
	BasalKilocalories         *float64 `json:"basal_kilocalories"`
	ActiveKilocaloriesPercent *float64 `json:"active_kilocalories_percent"`
}

// AnalyzeDailyActivity uses only the supplied summary; it never fetches data or
// mutates its input. A nil summary represents an absent source. A present source
// must identify the requested date. Missing operands never become zero.
func AnalyzeDailyActivity(date string, summary *garmin.DailySummary) (DailyActivity, error) {
	out := DailyActivity{Date: date}
	parsed, err := time.Parse(time.DateOnly, date)
	if err != nil || parsed.Format(time.DateOnly) != date {
		return out, garmin.ErrInvalidDate
	}
	if summary == nil {
		return out, nil
	}
	if summary.CalendarDate != date {
		return out, garmin.ErrInvalidResponse
	}
	for _, value := range []*int64{summary.TotalSteps, summary.DailyStepGoal} {
		if value != nil && *value < 0 {
			return out, garmin.ErrInvalidResponse
		}
	}
	for _, value := range []*float64{summary.TotalKilocalories, summary.ActiveKilocalories, summary.BMRKilocalories} {
		if value != nil && (*value < 0 || math.IsNaN(*value) || math.IsInf(*value, 0)) {
			return out, garmin.ErrInvalidResponse
		}
	}
	out.SourceAvailable = true
	out.Steps = clone(summary.TotalSteps)
	out.StepGoal = clone(summary.DailyStepGoal)
	out.TotalKilocalories = clone(summary.TotalKilocalories)
	out.ActiveKilocalories = clone(summary.ActiveKilocalories)
	out.BasalKilocalories = clone(summary.BMRKilocalories)
	if out.Steps != nil && out.StepGoal != nil && *out.StepGoal > 0 {
		percent := float64(*out.Steps) / float64(*out.StepGoal) * 100
		remaining := max(int64(0), *out.StepGoal-*out.Steps)
		met := *out.Steps >= *out.StepGoal
		out.StepGoalPercent, out.StepsRemaining, out.StepGoalMet = &percent, &remaining, &met
	}
	if out.ActiveKilocalories != nil && out.TotalKilocalories != nil && *out.TotalKilocalories > 0 {
		percent := *out.ActiveKilocalories / *out.TotalKilocalories * 100
		if math.IsInf(percent, 0) || math.IsNaN(percent) {
			return DailyActivity{Date: date}, garmin.ErrInvalidResponse
		}
		out.ActiveKilocaloriesPercent = &percent
	}
	return out, nil
}

func clone[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
