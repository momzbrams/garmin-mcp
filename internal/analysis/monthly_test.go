package analysis

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func TestMonthDates(t *testing.T) {
	for _, tc := range []struct {
		anchor, start, end string
		days               int
	}{
		{"2027-01-15", "2027-01-01", "2027-01-31", 31},
		{"2027-02-28", "2027-02-01", "2027-02-28", 28},
		{"2024-02-29", "2024-02-01", "2024-02-29", 29},
		{"1900-02-01", "1900-02-01", "1900-02-28", 28},
		{"2000-02-29", "2000-02-01", "2000-02-29", 29},
		{"2027-04-01", "2027-04-01", "2027-04-30", 30},
		{"2026-12-31", "2026-12-01", "2026-12-31", 31},
		{"0000-02-29", "0000-02-01", "0000-02-29", 29},
		{"9999-12-31", "9999-12-01", "9999-12-31", 31},
	} {
		dates, err := MonthDates(tc.anchor)
		if err != nil || len(dates) != tc.days || dates[0] != tc.start || dates[len(dates)-1] != tc.end {
			t.Fatalf("wrong month for %s: %v %v", tc.anchor, dates, err)
		}
		for i := 1; i < len(dates); i++ {
			if dates[i] <= dates[i-1] {
				t.Fatal("dates are not chronological")
			}
		}
	}
	for _, date := range []string{"", "2026-02-29", "1900-02-29", "2027-04-31", "2027-1-01", "2027-01-01T00:00:00Z", "10000-01-01", "../private"} {
		if _, err := MonthDates(date); !errors.Is(err, garmin.ErrInvalidDate) {
			t.Fatalf("invalid month anchor accepted: %s", date)
		}
	}
}

func TestAnalyzeMonthlyActivityCoverage(t *testing.T) {
	for _, anchor := range []string{"2027-02-14", "2024-02-29", "2027-04-30", "2027-01-31"} {
		dates, _ := MonthDates(anchor)
		for _, mode := range []string{"full", "zero", "absent", "empty"} {
			t.Run(anchor+"/"+mode, func(t *testing.T) {
				data := make([]*garmin.DailySummary, len(dates))
				for i, date := range dates {
					switch mode {
					case "full":
						data[i] = comparisonSummary(date, 100, 2000.5, 500.125, 1500.375)
					case "zero":
						data[i] = comparisonSummary(date, 0, 0, 0, 0)
						data[i].DailyStepGoal = ptr(int64(0))
					case "empty":
						data[i] = &garmin.DailySummary{CalendarDate: date}
					}
				}
				out, err := AnalyzeMonthlyActivity(anchor, data)
				if err != nil || out.CalendarDays != len(dates) || out.StartDate != dates[0] || out.EndDate != dates[len(dates)-1] || len(out.Days) != len(dates) {
					t.Fatalf("wrong monthly metadata: %+v %v", out, err)
				}
				if mode == "absent" || mode == "empty" {
					if !reflect.DeepEqual(out.Steps, StepStatistics{}) || !reflect.DeepEqual(out.TotalKilocalories, CalorieStatistics{}) || !reflect.DeepEqual(out.ActiveKilocalories, CalorieStatistics{}) || !reflect.DeepEqual(out.BasalKilocalories, CalorieStatistics{}) {
						t.Fatal("missing measurements became zero")
					}
					if mode == "absent" && out.SourceDays != 0 || mode == "empty" && out.SourceDays != len(dates) {
						t.Fatal("absent source confused with empty measurements")
					}
				} else {
					steps, total, active, basal := int64(100), 2000.5, 500.125, 1500.375
					if mode == "zero" {
						steps, total, active, basal = 0, 0, 0, 0
					}
					if out.SourceDays != len(dates) || out.Steps.MeasuredDays != len(dates) || *out.Steps.Total != steps*int64(len(dates)) || !nearFloat(out.Steps.DailyAverage, ptr(float64(steps))) {
						t.Fatal("wrong monthly step statistics")
					}
					for i, stat := range []CalorieStatistics{out.TotalKilocalories, out.ActiveKilocalories, out.BasalKilocalories} {
						average := []float64{total, active, basal}[i]
						if stat.MeasuredDays != len(dates) || !nearFloat(stat.Total, ptr(average*float64(len(dates)))) || !nearFloat(stat.DailyAverage, &average) {
							t.Fatal("wrong monthly calorie statistics")
						}
					}
					if mode == "zero" && (out.Days[0].StepGoalPercent != nil || out.Days[0].StepGoalMet != nil || out.Days[0].ActiveKilocaloriesPercent != nil) {
						t.Fatal("zero denominator fabricated a daily percentage")
					}
				}
				if _, err := json.Marshal(out); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

func TestAnalyzeMonthlyActivityIncomplete(t *testing.T) {
	dates, _ := MonthDates("2024-02-29")
	data := make([]*garmin.DailySummary, len(dates))
	data[0] = comparisonSummary(dates[0], 1000, 2000.5, 500.125, 1500.375)
	data[0].DailyStepGoal = ptr(int64(8000))
	data[1] = comparisonSummary(dates[1], 0, 0, 0, 0)
	data[2] = &garmin.DailySummary{CalendarDate: dates[2], TotalKilocalories: ptr(1000.25), BMRKilocalories: ptr(1000.25)}
	data[3] = &garmin.DailySummary{CalendarDate: dates[3]}
	data[4] = &garmin.DailySummary{CalendarDate: dates[4], TotalSteps: ptr(int64(3000)), ActiveKilocalories: ptr(250.125)}
	out, err := AnalyzeMonthlyActivity("2024-02-29", data)
	if err != nil || out.CalendarDays != 29 || out.SourceDays != 5 || out.Steps.MeasuredDays != 3 || *out.Steps.Total != 4000 || !nearFloat(out.Steps.DailyAverage, ptr(4000.0/3)) {
		t.Fatalf("incomplete-month steps were extrapolated: %+v %v", out, err)
	}
	for _, tc := range []struct {
		stat  CalorieStatistics
		total float64
	}{{out.TotalKilocalories, 3000.75}, {out.ActiveKilocalories, 750.25}, {out.BasalKilocalories, 2500.625}} {
		if tc.stat.MeasuredDays != 3 || !nearFloat(tc.stat.Total, &tc.total) || !nearFloat(tc.stat.DailyAverage, ptr(tc.total/3)) {
			t.Fatal("wrong metric denominator")
		}
	}
	if !out.Days[3].SourceAvailable || out.Days[3].Steps != nil || out.Days[28].SourceAvailable || out.Days[28].Date != "2024-02-29" {
		t.Fatal("lost empty/missing or leap-day information")
	}
	*out.Days[0].Steps, *out.Days[0].StepGoal, *out.Days[0].TotalKilocalories = 9, 9, 9
	*out.Steps.Total, *out.TotalKilocalories.Total = 9, 9
	if *data[0].TotalSteps != 1000 || *data[0].DailyStepGoal != 8000 || *data[0].TotalKilocalories != 2000.5 {
		t.Fatal("monthly result aliases source")
	}
}

func TestAnalyzeMonthlyActivityValidation(t *testing.T) {
	dates, _ := MonthDates("2027-01-31")
	for _, n := range []int{0, 28, 30, 32} {
		if _, err := AnalyzeMonthlyActivity("2027-01-31", make([]*garmin.DailySummary, n)); !errors.Is(err, garmin.ErrInvalidResponse) {
			t.Fatal("wrong number of source slots accepted")
		}
	}
	if _, err := AnalyzeMonthlyActivity("2027-02-29", nil); !errors.Is(err, garmin.ErrInvalidDate) {
		t.Fatal("invalid anchor accepted")
	}
	for _, bad := range []*garmin.DailySummary{{}, {CalendarDate: "2027-02-01"}, {CalendarDate: dates[0], TotalSteps: ptr(int64(-1))}, {CalendarDate: dates[0], TotalKilocalories: ptr(math.NaN())}, {CalendarDate: dates[0], ActiveKilocalories: ptr(math.Inf(1))}} {
		data := make([]*garmin.DailySummary, len(dates))
		data[0] = bad
		out, err := AnalyzeMonthlyActivity("2027-01-31", data)
		if !errors.Is(err, garmin.ErrInvalidResponse) || len(out.Days) != 0 {
			t.Fatal("invalid source returned partial monthly data")
		}
	}
	for _, metric := range []string{"steps", "total", "active", "basal"} {
		data := make([]*garmin.DailySummary, len(dates))
		for _, i := range []int{0, len(dates) - 1} {
			data[i] = &garmin.DailySummary{CalendarDate: dates[i]}
			switch metric {
			case "steps":
				data[i].TotalSteps = ptr(int64(math.MaxInt64))
			case "total":
				data[i].TotalKilocalories = ptr(math.MaxFloat64)
			case "active":
				data[i].ActiveKilocalories = ptr(math.MaxFloat64)
			case "basal":
				data[i].BMRKilocalories = ptr(math.MaxFloat64)
			}
		}
		if _, err := AnalyzeMonthlyActivity("2027-01-31", data); !errors.Is(err, garmin.ErrInvalidResponse) {
			t.Fatalf("monthly %s overflow accepted", metric)
		}
	}
	data := make([]*garmin.DailySummary, len(dates))
	data[0] = &garmin.DailySummary{CalendarDate: dates[0], TotalSteps: ptr(int64(math.MaxInt64 - 1))}
	data[30] = &garmin.DailySummary{CalendarDate: dates[30], TotalSteps: ptr(int64(1))}
	if out, err := AnalyzeMonthlyActivity("2027-01-31", data); err != nil || *out.Steps.Total != math.MaxInt64 {
		t.Fatal("monthly step total lost integer precision")
	}
}
