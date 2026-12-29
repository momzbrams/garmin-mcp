package analysis

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func ptr[T any](v T) *T { return &v }

func TestAnalyzeDailyActivity(t *testing.T) {
	const date = "2026-12-29"
	for _, tc := range []struct {
		name string
		data *garmin.DailySummary
		want DailyActivity
	}{
		{"expected", &garmin.DailySummary{CalendarDate: date, TotalSteps: ptr(int64(7500)), DailyStepGoal: ptr(int64(10000)), TotalKilocalories: ptr(2000.5), ActiveKilocalories: ptr(500.125), BMRKilocalories: ptr(1500.375)}, DailyActivity{Date: date, SourceAvailable: true, Steps: ptr(int64(7500)), StepGoal: ptr(int64(10000)), StepGoalPercent: ptr(75.0), StepsRemaining: ptr(int64(2500)), StepGoalMet: ptr(false), TotalKilocalories: ptr(2000.5), ActiveKilocalories: ptr(500.125), BasalKilocalories: ptr(1500.375), ActiveKilocaloriesPercent: ptr(25.0)}},
		{"met", &garmin.DailySummary{CalendarDate: date, TotalSteps: ptr(int64(10000)), DailyStepGoal: ptr(int64(10000))}, DailyActivity{Date: date, SourceAvailable: true, Steps: ptr(int64(10000)), StepGoal: ptr(int64(10000)), StepGoalPercent: ptr(100.0), StepsRemaining: ptr(int64(0)), StepGoalMet: ptr(true)}},
		{"exceeded", &garmin.DailySummary{CalendarDate: date, TotalSteps: ptr(int64(12500)), DailyStepGoal: ptr(int64(10000)), TotalKilocalories: ptr(100.0), ActiveKilocalories: ptr(125.0)}, DailyActivity{Date: date, SourceAvailable: true, Steps: ptr(int64(12500)), StepGoal: ptr(int64(10000)), StepGoalPercent: ptr(125.0), StepsRemaining: ptr(int64(0)), StepGoalMet: ptr(true), TotalKilocalories: ptr(100.0), ActiveKilocalories: ptr(125.0), ActiveKilocaloriesPercent: ptr(125.0)}},
		{"measured zeros", &garmin.DailySummary{CalendarDate: date, TotalSteps: ptr(int64(0)), DailyStepGoal: ptr(int64(10000)), TotalKilocalories: ptr(100.0), ActiveKilocalories: ptr(0.0)}, DailyActivity{Date: date, SourceAvailable: true, Steps: ptr(int64(0)), StepGoal: ptr(int64(10000)), StepGoalPercent: ptr(0.0), StepsRemaining: ptr(int64(10000)), StepGoalMet: ptr(false), TotalKilocalories: ptr(100.0), ActiveKilocalories: ptr(0.0), ActiveKilocaloriesPercent: ptr(0.0)}},
		{"zero denominators", &garmin.DailySummary{CalendarDate: date, TotalSteps: ptr(int64(0)), DailyStepGoal: ptr(int64(0)), TotalKilocalories: ptr(0.0), ActiveKilocalories: ptr(0.0)}, DailyActivity{Date: date, SourceAvailable: true, Steps: ptr(int64(0)), StepGoal: ptr(int64(0)), TotalKilocalories: ptr(0.0), ActiveKilocalories: ptr(0.0)}},
		{"missing goal and total", &garmin.DailySummary{CalendarDate: date, TotalSteps: ptr(int64(25)), ActiveKilocalories: ptr(10.25)}, DailyActivity{Date: date, SourceAvailable: true, Steps: ptr(int64(25)), ActiveKilocalories: ptr(10.25)}},
		{"missing steps and active", &garmin.DailySummary{CalendarDate: date, DailyStepGoal: ptr(int64(8000)), TotalKilocalories: ptr(100.25)}, DailyActivity{Date: date, SourceAvailable: true, StepGoal: ptr(int64(8000)), TotalKilocalories: ptr(100.25)}},
		{"only basal", &garmin.DailySummary{CalendarDate: date, BMRKilocalories: ptr(1500.5)}, DailyActivity{Date: date, SourceAvailable: true, BasalKilocalories: ptr(1500.5)}},
		{"empty measurements", &garmin.DailySummary{CalendarDate: date}, DailyActivity{Date: date, SourceAvailable: true}},
		{"absent source", nil, DailyActivity{Date: date}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AnalyzeDailyActivity(date, tc.data)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, error %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestDailyActivityValidation(t *testing.T) {
	for _, date := range []string{"2024-02-29", "2026-12-31", "2027-01-01", "9999-12-31"} {
		if got, err := AnalyzeDailyActivity(date, &garmin.DailySummary{CalendarDate: date}); err != nil || got.Date != date {
			t.Fatalf("valid calendar date rejected: %s %v", date, err)
		}
	}
	for _, date := range []string{"", "2026-02-29", "2026-12-29T00:00:00Z", "2026-1-01", "../private"} {
		if _, err := AnalyzeDailyActivity(date, nil); !errors.Is(err, garmin.ErrInvalidDate) {
			t.Fatalf("invalid date accepted: %s", date)
		}
	}
	for _, data := range []*garmin.DailySummary{
		{}, {CalendarDate: "2026-12-28"},
		{CalendarDate: "2026-12-29", TotalSteps: ptr(int64(-1))},
		{CalendarDate: "2026-12-29", DailyStepGoal: ptr(int64(-1))},
		{CalendarDate: "2026-12-29", TotalKilocalories: ptr(-1.0)},
		{CalendarDate: "2026-12-29", ActiveKilocalories: ptr(math.NaN())},
		{CalendarDate: "2026-12-29", BMRKilocalories: ptr(math.Inf(1))},
		{CalendarDate: "2026-12-29", TotalKilocalories: ptr(math.SmallestNonzeroFloat64), ActiveKilocalories: ptr(math.MaxFloat64)},
	} {
		if _, err := AnalyzeDailyActivity("2026-12-29", data); !errors.Is(err, garmin.ErrInvalidResponse) {
			t.Fatalf("invalid source accepted: %+v, %v", data, err)
		}
	}
	large, err := AnalyzeDailyActivity("2026-12-29", &garmin.DailySummary{CalendarDate: "2026-12-29", TotalSteps: ptr(int64(math.MaxInt64)), DailyStepGoal: ptr(int64(1))})
	if err != nil || *large.StepsRemaining != 0 || !*large.StepGoalMet || math.IsInf(*large.StepGoalPercent, 0) {
		t.Fatal("large step count overflowed")
	}
}

func TestDailyActivityDoesNotAliasSource(t *testing.T) {
	source := &garmin.DailySummary{CalendarDate: "2026-12-29", TotalSteps: ptr(int64(100)), DailyStepGoal: ptr(int64(1000)), TotalKilocalories: ptr(2000.0), ActiveKilocalories: ptr(500.0), BMRKilocalories: ptr(1500.0)}
	out, err := AnalyzeDailyActivity(source.CalendarDate, source)
	if err != nil {
		t.Fatal(err)
	}
	*out.Steps, *out.StepGoal = 9, 9
	*out.TotalKilocalories, *out.ActiveKilocalories, *out.BasalKilocalories = 9, 9, 9
	if *source.TotalSteps != 100 || *source.DailyStepGoal != 1000 || *source.TotalKilocalories != 2000 || *source.ActiveKilocalories != 500 || *source.BMRKilocalories != 1500 {
		t.Fatal("analysis mutated the source")
	}
}
