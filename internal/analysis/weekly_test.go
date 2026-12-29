package analysis

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func TestWeekDates(t *testing.T) {
	for _, tc := range []struct{ anchor, start, end string }{
		{"2026-12-28", "2026-12-28", "2027-01-03"},
		{"2027-01-03", "2026-12-28", "2027-01-03"},
		{"2024-02-29", "2024-02-26", "2024-03-03"},
		{"2027-01-01", "2026-12-28", "2027-01-03"},
		{"0001-01-01", "0001-01-01", "0001-01-07"},
		{"9999-12-26", "9999-12-20", "9999-12-26"},
	} {
		dates, err := WeekDates(tc.anchor)
		if err != nil || dates[0] != tc.start || dates[6] != tc.end {
			t.Fatalf("wrong week for %s: %v %v", tc.anchor, dates, err)
		}
	}
	for _, date := range []string{"", "2026-02-29", "2026-1-01", "2026-12-29T00:00:00Z", "../private"} {
		if _, err := WeekDates(date); !errors.Is(err, garmin.ErrInvalidDate) {
			t.Fatalf("invalid date accepted: %s", date)
		}
	}
	for _, date := range []string{"9999-12-31", "0000-01-01"} {
		if _, err := WeekDates(date); !errors.Is(err, garmin.ErrInvalidRange) {
			t.Fatalf("week beyond four-digit years accepted: %s", date)
		}
	}
}

func TestAnalyzeWeeklyActivitySparse(t *testing.T) {
	summaries := [7]*garmin.DailySummary{
		nil,
		comparisonSummary("2026-12-29", 1000, 2000.5, 500.125, 1500.375),
		comparisonSummary("2026-12-30", 0, 0, 0, 0),
		{CalendarDate: "2026-12-31", TotalKilocalories: ptr(1000.25), BMRKilocalories: ptr(1000.25)},
		{CalendarDate: "2027-01-01"},
		{CalendarDate: "2027-01-02", TotalSteps: ptr(int64(3000)), ActiveKilocalories: ptr(250.125)},
		nil,
	}
	summaries[1].DailyStepGoal = ptr(int64(8000))
	out, err := AnalyzeWeeklyActivity("2027-01-01", summaries)
	if err != nil {
		t.Fatal(err)
	}
	if out.StartDate != "2026-12-28" || out.EndDate != "2027-01-03" || out.CalendarDays != 7 || out.SourceDays != 5 || len(out.Days) != 7 {
		t.Fatalf("wrong week coverage: %+v", out)
	}
	if out.Steps.MeasuredDays != 3 || out.Steps.Total == nil || *out.Steps.Total != 4000 || !nearFloat(out.Steps.DailyAverage, ptr(4000.0/3)) {
		t.Fatalf("wrong step statistics: %+v", out.Steps)
	}
	for _, tc := range []struct {
		got   CalorieStatistics
		days  int
		total float64
	}{
		{out.TotalKilocalories, 3, 3000.75}, {out.ActiveKilocalories, 3, 750.25}, {out.BasalKilocalories, 3, 2500.625},
	} {
		if tc.got.MeasuredDays != tc.days || !nearFloat(tc.got.Total, &tc.total) || !nearFloat(tc.got.DailyAverage, ptr(tc.total/float64(tc.days))) {
			t.Fatalf("wrong calorie coverage or statistics: %+v", tc)
		}
	}
	if out.Days[0].SourceAvailable || out.Days[6].SourceAvailable || !out.Days[4].SourceAvailable || out.Days[4].Steps != nil || *out.Days[1].StepGoal != 8000 {
		t.Fatal("daily source/goal information changed")
	}
	*out.Days[1].Steps, *out.Days[1].TotalKilocalories, *out.Days[1].StepGoal = 9, 9, 9
	*out.Steps.Total = 9
	if *summaries[1].TotalSteps != 1000 || *summaries[1].TotalKilocalories != 2000.5 || *summaries[1].DailyStepGoal != 8000 {
		t.Fatal("weekly analysis mutated input")
	}
}

func TestAnalyzeWeeklyActivityCoverage(t *testing.T) {
	dates, _ := WeekDates("2024-02-29")
	for _, mode := range []string{"absent", "empty", "zero", "full"} {
		t.Run(mode, func(t *testing.T) {
			var summaries [7]*garmin.DailySummary
			for i, date := range dates {
				switch mode {
				case "empty":
					summaries[i] = &garmin.DailySummary{CalendarDate: date}
				case "zero":
					summaries[i] = comparisonSummary(date, 0, 0, 0, 0)
				case "full":
					summaries[i] = comparisonSummary(date, 100, 2000.5, 500.125, 1500.375)
				}
			}
			out, err := AnalyzeWeeklyActivity("2024-02-29", summaries)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "absent" || mode == "empty" {
				if !reflect.DeepEqual(out.Steps, StepStatistics{}) || !reflect.DeepEqual(out.TotalKilocalories, CalorieStatistics{}) || !reflect.DeepEqual(out.ActiveKilocalories, CalorieStatistics{}) || !reflect.DeepEqual(out.BasalKilocalories, CalorieStatistics{}) {
					t.Fatal("invented missing metrics")
				}
				if mode == "absent" && out.SourceDays != 0 || mode == "empty" && out.SourceDays != 7 {
					t.Fatal("empty source confused with absent source")
				}
			} else {
				if out.SourceDays != 7 || out.Steps.MeasuredDays != 7 || out.TotalKilocalories.MeasuredDays != 7 || out.ActiveKilocalories.MeasuredDays != 7 || out.BasalKilocalories.MeasuredDays != 7 {
					t.Fatal("measured dates lost")
				}
				wantSteps, wantCalories := int64(700), 14003.5
				if mode == "zero" {
					wantSteps, wantCalories = 0, 0
				}
				if *out.Steps.Total != wantSteps || *out.TotalKilocalories.Total != wantCalories || *out.Steps.DailyAverage != float64(wantSteps)/7 {
					t.Fatal("wrong totals/average")
				}
			}
			if _, err := json.Marshal(out); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAnalyzeWeeklyActivityInvalidDataAndOverflow(t *testing.T) {
	dates, _ := WeekDates("2027-01-01")
	for _, bad := range []*garmin.DailySummary{
		{}, {CalendarDate: dates[1]}, {CalendarDate: dates[0], TotalSteps: ptr(int64(-1))},
		{CalendarDate: dates[0], TotalKilocalories: ptr(math.NaN())}, {CalendarDate: dates[0], BMRKilocalories: ptr(-1.0)},
	} {
		data := [7]*garmin.DailySummary{bad}
		out, err := AnalyzeWeeklyActivity("2027-01-01", data)
		if !errors.Is(err, garmin.ErrInvalidResponse) || len(out.Days) != 0 {
			t.Fatal("invalid data returned partial statistics")
		}
	}
	for _, mode := range []string{"steps", "total", "active", "basal"} {
		var data [7]*garmin.DailySummary
		for i := range 2 {
			data[i] = &garmin.DailySummary{CalendarDate: dates[i]}
			switch mode {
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
		if _, err := AnalyzeWeeklyActivity("2027-01-01", data); !errors.Is(err, garmin.ErrInvalidResponse) {
			t.Fatalf("%s overflow accepted", mode)
		}
	}
	data := [7]*garmin.DailySummary{{CalendarDate: dates[0], TotalSteps: ptr(int64(math.MaxInt64 - 1))}, {CalendarDate: dates[1], TotalSteps: ptr(int64(1))}}
	out, err := AnalyzeWeeklyActivity("2027-01-01", data)
	if err != nil || *out.Steps.Total != math.MaxInt64 {
		t.Fatal("exact int64 total lost precision")
	}
}
