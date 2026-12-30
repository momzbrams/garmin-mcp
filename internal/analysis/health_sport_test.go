package analysis

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func TestHealthAnalysisWeightAndStressCoverage(t *testing.T) {
	dates, _ := PeriodDates("2024-02-27", "2024-03-01")
	weight, err := AnalyzeWeight(dates, map[string][]garmin.WeightEntry{
		dates[0]: {{Weight: new(60.0), BMI: new(0.0)}, {Weight: new(80.0)}, {Weight: new(70.0)}},
		dates[2]: {{Weight: new(90.0), BodyFat: new(10.0)}},
		dates[3]: {{}},
	})
	if err != nil || weight.SourceDays != 3 || !reflect.DeepEqual(weight.SourceDates, []string{dates[0], dates[2], dates[3]}) {
		t.Fatalf("weight source coverage: %+v, %v", weight, err)
	}
	for name, want := range map[string]AverageStatistics{
		"weight_kg":  {MeasuredDays: 2, DailyAverage: new(80.0)},
		"bmi":        {MeasuredDays: 1, DailyAverage: new(0.0)},
		"body_fat":   {MeasuredDays: 1, DailyAverage: new(10.0)},
		"body_water": {},
	} {
		if !reflect.DeepEqual(weight.Measurements[name], want) {
			t.Errorf("incorrect weight metric %s: %+v", name, weight.Measurements[name])
		}
	}
	before, err := AnalyzeStress(dates[:2], map[string][]garmin.StressSummary{
		dates[0]: {{Values: &garmin.StressValues{OverallStressLevel: new(0.0), HighStressDuration: new(60.0), LowStressDuration: new(0.0)}}},
		dates[1]: {{}},
	})
	if err != nil || before.SourceDays != 2 {
		t.Fatalf("stress baseline: %+v, %v", before, err)
	}
	after, err := AnalyzeStress(dates[1:], map[string][]garmin.StressSummary{
		dates[1]: {{Values: &garmin.StressValues{OverallStressLevel: new(30.0), HighStressDuration: new(30.0)}}},
		dates[3]: {{Values: &garmin.StressValues{HighStressDuration: new(90.0), RestStressDuration: new(90.0)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := CompareHealthPeriods(HealthPeriod{Datasets: map[string]HealthDataset{"stress": before}}, HealthPeriod{Datasets: map[string]HealthDataset{"stress": after}})
	changes := out.Changes["stress"]
	if level := changes.Measurements["overall_level"]; !reflect.DeepEqual(level, AverageChanges{DailyAverage: FloatChange{Absolute: new(30.0)}, MeasuredDaysEqual: true}) {
		t.Fatalf("zero baseline comparison: %+v", level)
	}
	if high := changes.Durations["high"]; !reflect.DeepEqual(high, WeeklyCalorieChanges{
		Total: CalorieChange{Absolute: new(60.0), Percent: new(100.0)}, DailyAverage: FloatChange{Absolute: new(0.0), Percent: new(0.0)},
	}) || changes.Durations["low"].Total.Absolute != nil || changes.Durations["rest"].Total.Absolute != nil {
		t.Fatalf("stress duration comparison: %+v", changes.Durations)
	}
}

func TestHealthAnalysisRejectsInvalidMeasurements(t *testing.T) {
	dates, _ := PeriodDates("2024-02-28", "2024-02-29")
	_, hrv := AnalyzeHRV(dates, map[string][]garmin.HRV{dates[0]: {{Summary: &garmin.HRVSummary{LastNightAverage: new(int64(-1))}}}})
	_, battery := AnalyzeBodyBattery(dates, map[string][]garmin.BodyBatteryReport{dates[0]: {{Drained: new(int64(-1))}}})
	_, stress := AnalyzeStress(dates, map[string][]garmin.StressSummary{dates[0]: {{Values: &garmin.StressValues{LowStressDuration: new(math.Inf(1))}}}})
	_, rate := AnalyzeHeartRate(dates, map[string][]garmin.HeartRate{dates[0]: {{MaxHeartRate: new(int64(-1))}}})
	_, spo2 := AnalyzeSpO2(dates, map[string][]garmin.SpO2{dates[0]: {{AverageSpO2: new(100.1)}}})
	_, weight := AnalyzeWeight(dates, map[string][]garmin.WeightEntry{dates[0]: {{Weight: new(math.NaN())}}})
	_, vo2 := AnalyzeVO2Max(dates, map[string][]garmin.VO2MaxMeasurement{
		dates[0]: {{VO2MaxValue: new(math.MaxFloat64)}},
		dates[1]: {{VO2MaxValue: new(math.MaxFloat64)}},
	})
	_, duplicates := AnalyzeSpO2(dates, map[string][]garmin.SpO2{dates[0]: {{}, {}}})
	for name, err := range map[string]error{"hrv": hrv, "battery": battery, "stress": stress, "rate": rate, "spo2": spo2, "weight": weight, "vo2": vo2, "duplicates": duplicates} {
		if !errors.Is(err, garmin.ErrInvalidResponse) {
			t.Errorf("%s accepted invalid data: %v", name, err)
		}
	}
}

func TestSportAnalysisVolumeAndComparison(t *testing.T) {
	dates, _ := PeriodDates("2024-02-28", "2024-03-01")
	run := garmin.Activity{ActivityID: new(int64(1)), StartTimeLocal: dates[0] + " 07:00:00",
		ActivityType: &garmin.ActivityType{TypeKey: "running"}, Duration: new(120.0), Distance: new(0.0)}
	ride := garmin.Activity{ActivityID: new(int64(2)), StartTimeLocal: dates[1] + " 08:00:00",
		ActivityType: &garmin.ActivityType{TypeKey: "cycling"}, Duration: new(40.0), Calories: new(25.0)}
	baseline, err := AnalyzeSportPeriod(dates[:2], map[string][]garmin.Activity{dates[0]: {run, run}, dates[1]: {ride}})
	if err != nil || baseline.ActiveDays != 2 || baseline.Total.ActivityCount != 2 ||
		!reflect.DeepEqual(baseline.Total.DurationSeconds, SportVolume{MeasuredActivities: 2, Total: new(160.0), AveragePerActivity: new(80.0)}) ||
		!reflect.DeepEqual(baseline.Total.DistanceMeters, SportVolume{MeasuredActivities: 1, Total: new(0.0), AveragePerActivity: new(0.0)}) {
		t.Fatalf("invalid sport baseline: %+v, %v", baseline, err)
	}
	current, err := AnalyzeSportPeriod(dates[1:], map[string][]garmin.Activity{dates[1]: {ride}})
	if err != nil {
		t.Fatal(err)
	}
	out := CompareSportPeriods(baseline, current)
	if !reflect.DeepEqual(out.Total.ActivityCount, StepChange{Absolute: new(int64(-1)), Percent: new(-50.0)}) ||
		!reflect.DeepEqual(out.Total.DurationSeconds.Total, CalorieChange{Absolute: new(-120.0), Percent: new(-75.0)}) ||
		out.ByType["running"].DurationSeconds.Total.Absolute != nil {
		t.Fatalf("invalid sport comparison: %+v", out)
	}
	empty, err := AnalyzeSportPeriod(dates, nil)
	newActivity := CompareSportPeriods(empty, baseline).ByType["running"].ActivityCount
	if err != nil || empty.Total.ActivityCount != 0 || empty.Total.DurationSeconds.Total != nil ||
		!reflect.DeepEqual(newActivity, StepChange{Absolute: new(int64(1))}) {
		t.Fatalf("empty sport period or zero baseline mishandled: %+v, %v", empty, err)
	}
	for _, bad := range []garmin.Activity{
		{ActivityID: new(int64(1))},
		{StartTimeLocal: run.StartTimeLocal},
		{ActivityID: run.ActivityID, StartTimeLocal: run.StartTimeLocal, Distance: new(-1.0)},
		{ActivityID: run.ActivityID, StartTimeLocal: run.StartTimeLocal, Duration: new(math.Inf(1))},
	} {
		if _, err := AnalyzeSportPeriod(dates, map[string][]garmin.Activity{dates[0]: {bad}}); !errors.Is(err, garmin.ErrInvalidResponse) {
			t.Errorf("invalid activity accepted: %+v", bad)
		}
	}
	run.StartTimeLocal = dates[1] + " 07:00:00"
	ride.ActivityID = run.ActivityID
	ride.StartTimeLocal = dates[0] + " 08:00:00"
	if _, err := AnalyzeSportPeriod(dates, map[string][]garmin.Activity{dates[0]: {ride}, dates[1]: {run}}); !errors.Is(err, garmin.ErrInvalidResponse) {
		t.Fatal("conflicting archived dates for the same activity were accepted")
	}
}
