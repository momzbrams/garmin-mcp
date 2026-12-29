package analysis

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func comparisonSummary(date string, steps int64, total, active, basal float64) *garmin.DailySummary {
	return &garmin.DailySummary{CalendarDate: date, TotalSteps: ptr(steps), TotalKilocalories: ptr(total), ActiveKilocalories: ptr(active), BMRKilocalories: ptr(basal)}
}

func TestCompareDailyActivityVariations(t *testing.T) {
	const baselineDate, date = "2026-12-31", "2027-01-01"
	baseline := comparisonSummary(baselineDate, 4000, 2000.5, 500.125, 1500.375)
	for _, tc := range []struct {
		name    string
		current *garmin.DailySummary
		want    DailyActivityChanges
	}{
		{"increases", comparisonSummary(date, 6000, 2500.625, 750.1875, 1750.4375), DailyActivityChanges{
			Steps:              StepChange{ptr(int64(2000)), ptr(50.0)},
			TotalKilocalories:  CalorieChange{ptr(500.125), ptr(25.0)},
			ActiveKilocalories: CalorieChange{ptr(250.0625), ptr(50.0)},
			BasalKilocalories:  CalorieChange{ptr(250.0625), ptr(250.0625 / 1500.375 * 100)},
		}},
		{"decreases", comparisonSummary(date, 2000, 1000.25, 0, 1000.25), DailyActivityChanges{
			Steps:              StepChange{ptr(int64(-2000)), ptr(-50.0)},
			TotalKilocalories:  CalorieChange{ptr(-1000.25), ptr(-50.0)},
			ActiveKilocalories: CalorieChange{ptr(-500.125), ptr(-100.0)},
			BasalKilocalories:  CalorieChange{ptr(-500.125), ptr(-500.125 / 1500.375 * 100)},
		}},
		{"unchanged", comparisonSummary(date, 4000, 2000.5, 500.125, 1500.375), DailyActivityChanges{
			Steps: StepChange{ptr(int64(0)), ptr(0.0)}, TotalKilocalories: CalorieChange{ptr(0.0), ptr(0.0)},
			ActiveKilocalories: CalorieChange{ptr(0.0), ptr(0.0)}, BasalKilocalories: CalorieChange{ptr(0.0), ptr(0.0)},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := CompareDailyActivity(baselineDate, date, baseline, tc.current)
			if err != nil || !changesClose(out.Changes, tc.want) {
				t.Fatalf("unexpected changes: %+v %v; want %+v", out.Changes, err, tc.want)
			}
			if out.Baseline.Date != baselineDate || out.Current.Date != date || !out.Baseline.SourceAvailable || !out.Current.SourceAvailable {
				t.Fatal("lost source metadata")
			}
		})
	}
}

func changesClose(got, want DailyActivityChanges) bool {
	if !reflect.DeepEqual(got.Steps.Absolute, want.Steps.Absolute) || !nearFloat(got.Steps.Percent, want.Steps.Percent) {
		return false
	}
	actual := []CalorieChange{got.TotalKilocalories, got.ActiveKilocalories, got.BasalKilocalories}
	expected := []CalorieChange{want.TotalKilocalories, want.ActiveKilocalories, want.BasalKilocalories}
	for i := range actual {
		if !nearFloat(actual[i].Absolute, expected[i].Absolute) || !nearFloat(actual[i].Percent, expected[i].Percent) {
			return false
		}
	}
	return true
}

func nearFloat(got, want *float64) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return math.Abs(*got-*want) <= 1e-10*math.Max(1, math.Abs(*want))
}

func TestCompareDailyActivityMissingAndZero(t *testing.T) {
	const before, after = "2024-02-29", "2024-03-01"
	full := comparisonSummary(after, 100, 200.5, 100.25, 100.25)
	for _, tc := range []struct {
		name              string
		baseline, current *garmin.DailySummary
		want              DailyActivityChanges
	}{
		{"zero baseline", comparisonSummary(before, 0, 0, 0, 0), full, DailyActivityChanges{
			Steps: StepChange{Absolute: ptr(int64(100))}, TotalKilocalories: CalorieChange{Absolute: ptr(200.5)},
			ActiveKilocalories: CalorieChange{Absolute: ptr(100.25)}, BasalKilocalories: CalorieChange{Absolute: ptr(100.25)},
		}},
		{"both zero", comparisonSummary(before, 0, 0, 0, 0), comparisonSummary(after, 0, 0, 0, 0), DailyActivityChanges{
			Steps: StepChange{Absolute: ptr(int64(0))}, TotalKilocalories: CalorieChange{Absolute: ptr(0.0)},
			ActiveKilocalories: CalorieChange{Absolute: ptr(0.0)}, BasalKilocalories: CalorieChange{Absolute: ptr(0.0)},
		}},
		{"missing baseline", nil, full, DailyActivityChanges{}},
		{"missing current", comparisonSummary(before, 50, 100, 50, 50), nil, DailyActivityChanges{}},
		{"both absent", nil, nil, DailyActivityChanges{}},
		{"empty baseline", &garmin.DailySummary{CalendarDate: before}, full, DailyActivityChanges{}},
		{"partial measurements", &garmin.DailySummary{CalendarDate: before, TotalSteps: ptr(int64(50)), TotalKilocalories: ptr(100.25)}, &garmin.DailySummary{CalendarDate: after, TotalSteps: ptr(int64(100)), ActiveKilocalories: ptr(50.0)}, DailyActivityChanges{Steps: StepChange{ptr(int64(50)), ptr(100.0)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := CompareDailyActivity(before, after, tc.baseline, tc.current)
			if err != nil || !reflect.DeepEqual(out.Changes, tc.want) {
				t.Fatalf("missing/zero changes incorrect: %+v, %v", out, err)
			}
			if out.Baseline.SourceAvailable != (tc.baseline != nil) || out.Current.SourceAvailable != (tc.current != nil) {
				t.Fatal("lost source availability")
			}
		})
	}
}

func TestCompareDailyActivityValidationAndBounds(t *testing.T) {
	for _, dates := range [][2]string{{"2026-12-29", "2026-12-29"}, {"2027-01-01", "2026-12-31"}, {"2024-02-29", "9999-12-31"}} {
		if _, err := CompareDailyActivity(dates[0], dates[1], nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, dates := range [][2]string{{"2026-02-29", "2026-12-29"}, {"2026-12-29", "2026-02-29"}} {
		if _, err := CompareDailyActivity(dates[0], dates[1], nil, nil); !errors.Is(err, garmin.ErrInvalidDate) {
			t.Fatal("invalid date accepted")
		}
	}
	for _, bad := range []*garmin.DailySummary{{}, {CalendarDate: "2026-12-28"}, {CalendarDate: "2026-12-29", TotalSteps: ptr(int64(-1))}, {CalendarDate: "2026-12-29", ActiveKilocalories: ptr(math.Inf(1))}} {
		for i := range 2 {
			data := [2]*garmin.DailySummary{}
			data[i] = bad
			if _, err := CompareDailyActivity("2026-12-29", "2026-12-29", data[0], data[1]); !errors.Is(err, garmin.ErrInvalidResponse) {
				t.Fatal("invalid source accepted")
			}
		}
	}
	for _, counts := range [][2]int64{{0, math.MaxInt64}, {math.MaxInt64, 0}, {math.MaxInt64 - 1, math.MaxInt64}} {
		out, err := CompareDailyActivity("2026-12-28", "2026-12-29", comparisonSummary("2026-12-28", counts[0], 0, 0, 0), comparisonSummary("2026-12-29", counts[1], 0, 0, 0))
		if err != nil || *out.Changes.Steps.Absolute != counts[1]-counts[0] {
			t.Fatal("step difference lost precision or overflowed")
		}
	}
	out, err := CompareDailyActivity("2026-12-28", "2026-12-29", comparisonSummary("2026-12-28", 1, math.SmallestNonzeroFloat64, 0, 0), comparisonSummary("2026-12-29", 1, math.MaxFloat64, 0, 0))
	if err != nil || out.Changes.TotalKilocalories.Percent != nil || *out.Changes.TotalKilocalories.Absolute != math.MaxFloat64 {
		t.Fatal("nonrepresentable percentage lost absolute change")
	}
	if _, err := json.Marshal(out); err != nil {
		t.Fatalf("result is not valid JSON: %v", err)
	}
}

func TestCompareDailyActivitySourceIndependence(t *testing.T) {
	baseline := comparisonSummary("2026-12-28", 100, 100, 25, 75)
	current := comparisonSummary("2026-12-29", 200, 200, 50, 150)
	baseline.DailyStepGoal, current.DailyStepGoal = ptr(int64(1000)), ptr(int64(2000))
	out, err := CompareDailyActivity(baseline.CalendarDate, current.CalendarDate, baseline, current)
	if err != nil {
		t.Fatal(err)
	}
	if *out.Baseline.StepGoal != 1000 || *out.Current.StepGoal != 2000 {
		t.Fatal("goals mixed between dates")
	}
	*out.Baseline.Steps, *out.Current.Steps, *out.Changes.Steps.Absolute = 999, 999, 999
	*out.Baseline.TotalKilocalories, *out.Current.TotalKilocalories = 999, 999
	if *baseline.TotalSteps != 100 || *current.TotalSteps != 200 || *baseline.TotalKilocalories != 100 || *current.TotalKilocalories != 200 {
		t.Fatal("comparison mutated sources")
	}
}
