package analysis

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func comparisonYear(t *testing.T, anchor string, steps int64, calories float64) []*garmin.DailySummary {
	t.Helper()
	dates, err := YearDates(anchor)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]*garmin.DailySummary, len(dates))
	for i, date := range dates {
		data[i] = comparisonSummary(date, steps, calories, calories/4, calories*3/4)
	}
	return data
}

func TestYearDatesCalendarBoundaries(t *testing.T) {
	for _, tc := range []struct {
		year, days int
		leap       bool
	}{{0, 366, true}, {1900, 365, false}, {2000, 366, true}, {2023, 365, false}, {2024, 366, true}, {9999, 365, false}} {
		t.Run(fmt.Sprint(tc.year), func(t *testing.T) {
			anchor := fmt.Sprintf("%04d-12-31", tc.year)
			dates, err := YearDates(anchor)
			if err != nil || len(dates) != tc.days || dates[0] != fmt.Sprintf("%04d-01-01", tc.year) || dates[len(dates)-1] != anchor {
				t.Fatal("wrong year bounds", err)
			}
			for i, date := range dates {
				parsed, err := time.Parse(time.DateOnly, date)
				if err != nil || parsed.Year() != tc.year || parsed.YearDay() != i+1 {
					t.Fatal("unordered or invalid date", date)
				}
			}
			if (dates[59] == fmt.Sprintf("%04d-02-29", tc.year)) != tc.leap {
				t.Fatal("wrong leap-day handling")
			}
		})
	}
	for _, date := range []string{"2023-02-29", "10000-01-01", "-001-01-01", "2024-01-01T00:00:00Z", "bad"} {
		if _, err := YearDates(date); err == nil {
			t.Fatal("invalid year anchor accepted", date)
		}
	}
}

func TestCompareYearlyActivityNormalLeapAndReverse(t *testing.T) {
	before, after := comparisonYear(t, "2023-12-31", 100, 2.5), comparisonYear(t, "2024-02-29", 200, 5)
	original, _ := json.Marshal([]any{before, after})
	out, err := CompareYearlyActivity("2023-12-31", "2024-02-29", before, after)
	if err != nil || out.Baseline.CalendarDays != 365 || out.Current.CalendarDays != 366 || *out.Changes.Steps.Total.Absolute != 36700 || !nearFloat(out.Changes.Steps.DailyAverage.Absolute, ptr(100.0)) || !nearFloat(out.Changes.Steps.DailyAverage.Percent, ptr(100.0)) || out.Changes.Steps.MeasuredDaysEqual {
		t.Fatal("year lengths normalized or averages incorrect", err)
	}
	if !nearFloat(out.Changes.TotalKilocalories.Total.Absolute, ptr(917.5)) || !nearFloat(out.Changes.TotalKilocalories.DailyAverage.Absolute, ptr(2.5)) || !nearFloat(out.Changes.ActiveKilocalories.Total.Absolute, ptr(229.375)) || !nearFloat(out.Changes.BasalKilocalories.Total.Absolute, ptr(688.125)) {
		t.Fatal("calorie changes incorrect")
	}
	reversed, err := CompareYearlyActivity("2024-02-29", "2023-12-31", after, before)
	if err != nil || *reversed.Changes.Steps.Total.Absolute != -36700 || !nearFloat(reversed.Changes.Steps.DailyAverage.Percent, ptr(-50.0)) {
		t.Fatal("reverse comparison failed", err)
	}
	unchanged, _ := json.Marshal([]any{before, after})
	if string(original) != string(unchanged) {
		t.Fatal("sources mutated")
	}
	*out.Current.Days[0].Steps = 999
	if *after[0].TotalSteps != 200 {
		t.Fatal("result aliases source")
	}
}

func TestCompareYearlyActivityMissingZeroAndCoverage(t *testing.T) {
	before, after := comparisonYear(t, "2023-01-01", 0, 0), comparisonYear(t, "2024-02-29", 100, 20.5)
	for i := 2; i < len(after); i++ {
		after[i] = nil
	}
	after[1].ActiveKilocalories = nil
	out, err := CompareYearlyActivity("2023-01-01", "2024-02-29", before, after)
	if err != nil || out.Current.SourceDays != 2 || out.Current.ActiveKilocalories.MeasuredDays != 1 || *out.Changes.Steps.Total.Absolute != 200 || out.Changes.Steps.Total.Percent != nil || out.Changes.Steps.MeasuredDaysEqual || !nearFloat(out.Changes.ActiveKilocalories.Total.Absolute, ptr(5.125)) {
		t.Fatal("zero or per-metric coverage lost", err)
	}
	for _, baseline := range [][]*garmin.DailySummary{make([]*garmin.DailySummary, 365), comparisonYear(t, "2023-01-01", 0, 0)} {
		for _, item := range baseline {
			if item != nil {
				item.TotalSteps = nil
				item.TotalKilocalories = nil
				item.ActiveKilocalories = nil
				item.BMRKilocalories = nil
			}
		}
		out, err := CompareYearlyActivity("2023-01-01", "2024-02-29", baseline, make([]*garmin.DailySummary, 366))
		if err != nil || out.Changes.Steps.Total.Absolute != nil || out.Changes.Steps.DailyAverage.Absolute != nil || !out.Changes.Steps.MeasuredDaysEqual || out.Changes.TotalKilocalories.Total.Absolute != nil {
			t.Fatal("missing data became zero", err)
		}
	}
	same, err := CompareYearlyActivity("2024-01-01", "2024-12-31", after, after)
	if err != nil || *same.Changes.Steps.Total.Absolute != 0 || *same.Changes.Steps.Total.Percent != 0 {
		t.Fatal("same year failed", err)
	}
}

func TestCompareYearlyActivityInvalidSources(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*[]*garmin.DailySummary)
	}{
		{"wrong length", func(p *[]*garmin.DailySummary) { *p = (*p)[:364] }},
		{"wrong date", func(p *[]*garmin.DailySummary) { (*p)[0].CalendarDate = "2024-01-01" }},
		{"negative", func(p *[]*garmin.DailySummary) { (*p)[0].TotalSteps = ptr(int64(-1)) }},
		{"step overflow", func(p *[]*garmin.DailySummary) { (*p)[0].TotalSteps = ptr(int64(math.MaxInt64)) }},
		{"calorie overflow", func(p *[]*garmin.DailySummary) {
			(*p)[0].TotalKilocalories = ptr(math.MaxFloat64)
			(*p)[1].TotalKilocalories = ptr(math.MaxFloat64)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := comparisonYear(t, "2023-01-01", 1, 1)
			tc.change(&before)
			out, err := CompareYearlyActivity("2023-01-01", "2024-02-29", before, comparisonYear(t, "2024-02-29", 1, 1))
			if err == nil || !reflect.DeepEqual(out, YearlyActivityComparison{}) {
				t.Fatal("invalid input returned partial comparison")
			}
		})
	}
	if _, err := CompareYearlyActivity("2023-01-01", "bad", comparisonYear(t, "2023-01-01", 1, 1), nil); err == nil {
		t.Fatal("invalid current anchor accepted")
	}
}
