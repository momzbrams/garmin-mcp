package analysis

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func comparisonMonth(t *testing.T, anchor string, steps int64, calories float64) []*garmin.DailySummary {
	t.Helper()
	dates, err := MonthDates(anchor)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]*garmin.DailySummary, len(dates))
	for i, date := range dates {
		data[i] = comparisonSummary(date, steps, calories, calories/4, calories*3/4)
	}
	return data
}

func TestCompareMonthlyActivityLengthsAndDirection(t *testing.T) {
	for _, tc := range []struct {
		before, after         string
		daysBefore, daysAfter int
	}{
		{"2027-02-14", "2027-01-31", 28, 31},
		{"2024-02-29", "2024-04-30", 29, 30},
		{"2027-04-01", "2027-02-01", 30, 28},
		{"9999-12-31", "0000-02-29", 31, 29},
	} {
		t.Run(tc.before+"/"+tc.after, func(t *testing.T) {
			before, after := comparisonMonth(t, tc.before, 100, 2.5), comparisonMonth(t, tc.after, 200, 5)
			original, _ := json.Marshal([]any{before, after})
			out, err := CompareMonthlyActivity(tc.before, tc.after, before, after)
			if err != nil {
				t.Fatal(err)
			}
			wantSteps := int64(tc.daysAfter*200 - tc.daysBefore*100)
			wantCalories := float64(tc.daysAfter)*5 - float64(tc.daysBefore)*2.5
			if out.Baseline.CalendarDays != tc.daysBefore || out.Current.CalendarDays != tc.daysAfter || *out.Changes.Steps.Total.Absolute != wantSteps || !nearFloat(out.Changes.Steps.DailyAverage.Absolute, ptr(100.0)) || out.Changes.Steps.MeasuredDaysEqual {
				t.Fatal("month lengths or averages normalized", out.Changes)
			}
			if !nearFloat(out.Changes.TotalKilocalories.Total.Absolute, &wantCalories) || !nearFloat(out.Changes.TotalKilocalories.DailyAverage.Absolute, ptr(2.5)) || !nearFloat(out.Changes.TotalKilocalories.DailyAverage.Percent, ptr(100.0)) {
				t.Fatal("wrong calorie changes")
			}
			reversed, err := CompareMonthlyActivity(tc.after, tc.before, after, before)
			if err != nil || *reversed.Changes.Steps.Total.Absolute != -wantSteps || !nearFloat(reversed.Changes.Steps.DailyAverage.Percent, ptr(-50.0)) {
				t.Fatal("reverse comparison failed", err)
			}
			mutated, _ := json.Marshal([]any{before, after})
			if string(original) != string(mutated) {
				t.Fatal("comparison changed sources")
			}
			*out.Current.Days[0].Steps = 999
			if *after[0].TotalSteps != 200 {
				t.Fatal("result aliases source")
			}
		})
	}
}

func TestCompareMonthlyActivityPartialMissingAndZero(t *testing.T) {
	before := comparisonMonth(t, "2024-02-29", 0, 0)
	after := comparisonMonth(t, "2024-03-31", 100, 20.5)
	for i := 2; i < len(after); i++ {
		after[i] = nil
	}
	after[1].ActiveKilocalories = nil
	out, err := CompareMonthlyActivity("2024-02-29", "2024-03-31", before, after)
	if err != nil || out.Current.SourceDays != 2 || out.Current.ActiveKilocalories.MeasuredDays != 1 || *out.Changes.Steps.Total.Absolute != 200 || out.Changes.Steps.Total.Percent != nil || !nearFloat(out.Changes.Steps.DailyAverage.Absolute, ptr(100.0)) || out.Changes.Steps.MeasuredDaysEqual {
		t.Fatal("zero baseline or partial coverage lost", err)
	}
	if out.Changes.ActiveKilocalories.MeasuredDaysEqual || out.Changes.ActiveKilocalories.Total.Percent != nil || !nearFloat(out.Changes.ActiveKilocalories.Total.Absolute, ptr(5.125)) {
		t.Fatal("per-metric coverage ignored")
	}
	missing := make([]*garmin.DailySummary, 31)
	empty := make([]*garmin.DailySummary, 29)
	for i, date := range mustMonthDates(t, "2024-02-29") {
		empty[i] = &garmin.DailySummary{CalendarDate: date}
	}
	for _, baseline := range [][]*garmin.DailySummary{make([]*garmin.DailySummary, 29), empty} {
		out, err := CompareMonthlyActivity("2024-02-29", "2024-03-31", baseline, missing)
		if err != nil || out.Changes.Steps.Total.Absolute != nil || out.Changes.Steps.DailyAverage.Absolute != nil || !out.Changes.Steps.MeasuredDaysEqual {
			t.Fatal("missing data became measured equality", err)
		}
		body, _ := json.Marshal(out.Changes)
		var raw map[string]any
		if json.Unmarshal(body, &raw) != nil || raw["steps"].(map[string]any)["total"].(map[string]any)["absolute"] != nil {
			t.Fatal("missing change not explicit null")
		}
	}
	// Same-month nonzero statistics compare equal; zero values have no percentage.
	out, err = CompareMonthlyActivity("2024-03-01", "2024-03-31", after, after)
	if err != nil || *out.Changes.Steps.Total.Absolute != 0 || *out.Changes.Steps.Total.Percent != 0 {
		t.Fatal("same month failed", err)
	}
}

func mustMonthDates(t *testing.T, date string) []string {
	t.Helper()
	dates, err := MonthDates(date)
	if err != nil {
		t.Fatal(err)
	}
	return dates
}

func TestCompareMonthlyActivityInvalidSources(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*[]*garmin.DailySummary)
	}{
		{"wrong length", func(p *[]*garmin.DailySummary) { *p = (*p)[:28] }},
		{"wrong source date", func(p *[]*garmin.DailySummary) { (*p)[0].CalendarDate = "2024-03-01" }},
		{"negative", func(p *[]*garmin.DailySummary) { (*p)[0].TotalSteps = ptr(int64(-1)) }},
		{"step overflow", func(p *[]*garmin.DailySummary) { (*p)[0].TotalSteps = ptr(int64(math.MaxInt64)) }},
		{"calorie overflow", func(p *[]*garmin.DailySummary) {
			(*p)[0].TotalKilocalories = ptr(math.MaxFloat64)
			(*p)[1].TotalKilocalories = ptr(math.MaxFloat64)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after := comparisonMonth(t, "2024-02-29", 1, 1), comparisonMonth(t, "2024-03-31", 1, 1)
			tc.change(&before)
			out, err := CompareMonthlyActivity("2024-02-29", "2024-03-31", before, after)
			if err == nil || !reflect.DeepEqual(out, MonthlyActivityComparison{}) {
				t.Fatal("invalid input returned comparison")
			}
		})
	}
	if _, err := CompareMonthlyActivity("2024-02-29", "2027-02-29", comparisonMonth(t, "2024-02-29", 0, 0), nil); err == nil {
		t.Fatal("invalid month accepted")
	}
}
