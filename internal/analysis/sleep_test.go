package analysis

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func TestSleepPeriodResultsAndCoverage(t *testing.T) {
	sources := []*garmin.Sleep{
		{CalendarDate: "2024-02-28", SleepTimeSeconds: ptr(int64(0)), DeepSleepSeconds: ptr(int64(0)), AwakeCount: ptr(int64(0)), AverageSpO2Value: ptr(0.0)},
		{CalendarDate: "2024-02-29", SleepTimeSeconds: ptr(int64(28800)), DeepSleepSeconds: ptr(int64(3600)), LightSleepSeconds: ptr(int64(18000)), REMSleepSeconds: ptr(int64(7200)), AwakeSleepSeconds: ptr(int64(600)), NapTimeSeconds: ptr(int64(1200)), UnmeasurableSleepSeconds: ptr(int64(0)), AwakeCount: ptr(int64(2)), AverageSpO2Value: ptr(98.5), LowestSpO2Value: ptr(int64(95)), AverageRespirationValue: ptr(14.25), AverageHeartRate: ptr(55.5), AverageSleepStress: ptr(10.5)},
		{CalendarDate: "2024-03-01"}, nil,
	}
	original, _ := json.Marshal(sources)
	out, err := AnalyzeSleepPeriod("2024-02-28", "2024-03-02", sources)
	if err != nil || out.CalendarDays != 4 || out.SourceDays != 3 || !reflect.DeepEqual(out.SourceDates, []string{"2024-02-28", "2024-02-29", "2024-03-01"}) {
		t.Fatal("wrong source coverage", out, err)
	}
	if s := out.Durations["sleep"]; s.MeasuredDays != 2 || *s.Total != 28800 || *s.DailyAverage != 14400 {
		t.Fatal("zero or missing day counted incorrectly", s)
	}
	for key, want := range map[string]int64{"deep": 3600, "light": 18000, "rem": 7200, "awake": 600, "nap": 1200, "unmeasurable": 0} {
		if stat := out.Durations[key]; stat.Total == nil || *stat.Total != want {
			t.Fatal("duration missing", key, stat)
		}
	}
	if out.Counts["awakenings"].MeasuredDays != 2 || *out.Counts["awakenings"].Total != 2 || *out.Measurements["average_spo2"].DailyAverage != 49.25 || out.Measurements["heart_rate"].MeasuredDays != 1 || *out.Measurements["heart_rate"].DailyAverage != 55.5 {
		t.Fatal("per-metric averaging incorrect")
	}
	after, _ := json.Marshal(sources)
	if string(original) != string(after) {
		t.Fatal("source mutated")
	}
	*out.Durations["sleep"].Total = 999
	if *sources[1].SleepTimeSeconds != 28800 {
		t.Fatal("output aliases source")
	}
	empty, err := AnalyzeSleepPeriod("2024-02-28", "2024-02-28", []*garmin.Sleep{nil})
	if err != nil || empty.SourceDays != 0 || empty.Durations["sleep"].Total != nil || empty.Measurements["heart_rate"].DailyAverage != nil || empty.SourceDates == nil {
		t.Fatal("absence became zero", err)
	}
	body, _ := json.Marshal(empty)
	if !json.Valid(body) {
		t.Fatal("invalid JSON")
	}
}

func TestSleepPeriodComparisons(t *testing.T) {
	before := []*garmin.Sleep{{CalendarDate: "2024-02-28", SleepTimeSeconds: ptr(int64(0)), AverageHeartRate: ptr(50.0)}, nil}
	after := []*garmin.Sleep{{CalendarDate: "2024-03-01", SleepTimeSeconds: ptr(int64(28800)), AverageHeartRate: ptr(60.0)}, {CalendarDate: "2024-03-02", SleepTimeSeconds: ptr(int64(14400))}, {CalendarDate: "2024-03-03"}}
	out, err := CompareSleepPeriods("2024-02-28", "2024-02-29", "2024-03-01", "2024-03-03", before, after)
	if err != nil {
		t.Fatal(err)
	}
	s := out.Changes.Durations["sleep"]
	if s.MeasuredDaysEqual || *s.Total.Absolute != 43200 || s.Total.Percent != nil || *s.DailyAverage.Absolute != 21600 || out.Changes.Durations["deep"].Total.Absolute != nil {
		t.Fatal("coverage or zero reference lost", s)
	}
	if m := out.Changes.Measurements["heart_rate"]; !m.MeasuredDaysEqual || *m.DailyAverage.Absolute != 10 || *m.DailyAverage.Percent != 20 {
		t.Fatal("measurement average change incorrect", m)
	}
	reversed, err := CompareSleepPeriods("2024-03-01", "2024-03-03", "2024-02-28", "2024-02-29", after, before)
	if err != nil || *reversed.Changes.Durations["sleep"].Total.Absolute != -43200 || *reversed.Changes.Durations["sleep"].Total.Percent != -100 {
		t.Fatal("reverse failed", err)
	}
	same, err := CompareSleepPeriods("2024-03-01", "2024-03-03", "2024-03-01", "2024-03-03", after, after)
	if err != nil || *same.Changes.Durations["sleep"].Total.Absolute != 0 || *same.Changes.Durations["sleep"].Total.Percent != 0 {
		t.Fatal("equality lost", err)
	}
}

func TestSleepPeriodBoundsAndInvalidMeasurements(t *testing.T) {
	for _, tc := range []struct {
		start, end string
		days       int
	}{{"2023-01-01", "2023-12-31", 365}, {"2024-01-01", "2024-12-31", 366}, {"2024-02-29", "2024-02-29", 1}, {"0000-01-01", "0000-12-31", 366}, {"9999-12-31", "9999-12-31", 1}} {
		dates, err := PeriodDates(tc.start, tc.end)
		if err != nil || len(dates) != tc.days || dates[0] != tc.start || dates[len(dates)-1] != tc.end {
			t.Fatal("wrong dates", tc, err)
		}
	}
	for _, dates := range [][2]string{{"2024-01-01", "2025-01-01"}, {"2024-02-29", "2024-02-28"}, {"2023-02-29", "2023-03-01"}, {"10000-01-01", "10000-01-01"}} {
		if _, err := PeriodDates(dates[0], dates[1]); err == nil {
			t.Fatal("invalid range accepted", dates)
		}
	}
	for _, source := range []*garmin.Sleep{
		{CalendarDate: "2024-03-01"}, {CalendarDate: "2024-02-29", SleepTimeSeconds: ptr(int64(-1))}, {CalendarDate: "2024-02-29", AwakeCount: ptr(int64(-1))},
		{CalendarDate: "2024-02-29", AverageHeartRate: ptr(math.NaN())}, {CalendarDate: "2024-02-29", AverageRespirationValue: ptr(math.Inf(1))}, {CalendarDate: "2024-02-29", AverageSpO2Value: ptr(100.1)}, {CalendarDate: "2024-02-29", LowestSpO2Value: ptr(int64(-1))}, {CalendarDate: "2024-02-29", AverageSleepStress: ptr(-1.0)},
	} {
		if out, err := AnalyzeSleepPeriod("2024-02-29", "2024-02-29", []*garmin.Sleep{source}); err == nil || !reflect.DeepEqual(out, SleepPeriod{}) {
			t.Fatal("invalid data returned partial report")
		}
	}
	for _, sources := range [][]*garmin.Sleep{
		{{CalendarDate: "2024-02-28", SleepTimeSeconds: ptr(int64(math.MaxInt64))}, {CalendarDate: "2024-02-29", SleepTimeSeconds: ptr(int64(1))}},
		{{CalendarDate: "2024-02-28", AverageHeartRate: ptr(math.MaxFloat64)}, {CalendarDate: "2024-02-29", AverageHeartRate: ptr(math.MaxFloat64)}},
	} {
		if _, err := AnalyzeSleepPeriod("2024-02-28", "2024-02-29", sources); err == nil {
			t.Fatal("overflow accepted")
		}
	}
	if _, err := AnalyzeSleepPeriod("2024-02-29", "2024-02-29", nil); err == nil {
		t.Fatal("wrong number of sources accepted")
	}
}
