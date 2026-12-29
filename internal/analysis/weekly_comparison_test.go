package analysis

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func comparisonWeek(t *testing.T, anchor string, steps int64, total, active, basal float64) [7]*garmin.DailySummary {
	t.Helper()
	dates, err := WeekDates(anchor)
	if err != nil {
		t.Fatal(err)
	}
	var data [7]*garmin.DailySummary
	for i, date := range dates {
		data[i] = comparisonSummary(date, steps, total, active, basal)
	}
	return data
}

func TestCompareWeeklyActivityVariations(t *testing.T) {
	baseline := comparisonWeek(t, "2026-12-29", 100, 2000.5, 500.125, 1500.375)
	current := comparisonWeek(t, "2027-01-06", 200, 3000.75, 250.0625, 0)
	out, err := CompareWeeklyActivity("2026-12-29", "2027-01-06", baseline, current)
	if err != nil {
		t.Fatal(err)
	}
	if out.Baseline.StartDate != "2026-12-28" || out.Current.StartDate != "2027-01-04" || !out.Changes.Steps.MeasuredDaysEqual || *out.Changes.Steps.Total.Absolute != 700 || !nearFloat(out.Changes.Steps.Total.Percent, ptr(100.0)) || !nearFloat(out.Changes.Steps.DailyAverage.Absolute, ptr(100.0)) || !nearFloat(out.Changes.Steps.DailyAverage.Percent, ptr(100.0)) {
		t.Fatalf("wrong weekly step changes: %+v", out.Changes.Steps)
	}
	for _, tc := range []struct {
		got                     WeeklyCalorieChanges
		total, average, percent float64
	}{
		{out.Changes.TotalKilocalories, 7001.75, 1000.25, 50},
		{out.Changes.ActiveKilocalories, -1750.4375, -250.0625, -50},
		{out.Changes.BasalKilocalories, -10502.625, -1500.375, -100},
	} {
		if !tc.got.MeasuredDaysEqual || !nearFloat(tc.got.Total.Absolute, &tc.total) || !nearFloat(tc.got.Total.Percent, &tc.percent) || !nearFloat(tc.got.DailyAverage.Absolute, &tc.average) || !nearFloat(tc.got.DailyAverage.Percent, &tc.percent) {
			t.Fatalf("wrong calorie changes: %+v", tc)
		}
	}
	reversed, err := CompareWeeklyActivity("2027-01-06", "2026-12-29", current, baseline)
	if err != nil || *reversed.Changes.Steps.Total.Absolute != -700 || !nearFloat(reversed.Changes.Steps.Total.Percent, ptr(-50.0)) || !nearFloat(reversed.Changes.ActiveKilocalories.Total.Percent, ptr(100.0)) || reversed.Changes.BasalKilocalories.Total.Percent != nil || !nearFloat(reversed.Changes.BasalKilocalories.Total.Absolute, ptr(10502.625)) {
		t.Fatal("reverse comparison or zero reference mishandled")
	}
}

func TestCompareWeeklyActivityUnequalCoverage(t *testing.T) {
	baseline := comparisonWeek(t, "2026-12-29", 100, 1000.25, 500.125, 500.125)
	current := comparisonWeek(t, "2027-01-06", 200, 2000.5, 1000.25, 1000.25)
	for i := 2; i < 7; i++ {
		current[i] = nil
	}
	current[1].ActiveKilocalories = nil
	out, err := CompareWeeklyActivity("2026-12-29", "2027-01-06", baseline, current)
	if err != nil {
		t.Fatal(err)
	}
	if out.Baseline.SourceDays != 7 || out.Current.SourceDays != 2 || out.Current.Steps.MeasuredDays != 2 || out.Current.ActiveKilocalories.MeasuredDays != 1 || out.Changes.Steps.MeasuredDaysEqual || out.Changes.TotalKilocalories.MeasuredDaysEqual || out.Changes.ActiveKilocalories.MeasuredDaysEqual {
		t.Fatal("unequal per-metric coverage hidden")
	}
	if *out.Changes.Steps.Total.Absolute != -300 || !nearFloat(out.Changes.Steps.Total.Percent, ptr(-300.0/700*100)) || !nearFloat(out.Changes.Steps.DailyAverage.Absolute, ptr(100.0)) || !nearFloat(out.Changes.Steps.DailyAverage.Percent, ptr(100.0)) {
		t.Fatal("partial totals were normalized or average used seven days")
	}
	if !nearFloat(out.Changes.ActiveKilocalories.Total.Absolute, ptr(-2500.625)) || !nearFloat(out.Changes.ActiveKilocalories.DailyAverage.Absolute, ptr(500.125)) {
		t.Fatal("calorie statistics ignored their own measured-day counts")
	}
}

func TestCompareWeeklyActivityMissingAndZero(t *testing.T) {
	const before, after = "2026-12-29", "2027-01-06"
	full := comparisonWeek(t, after, 100, 2000.5, 500.125, 1500.375)
	empty := comparisonWeek(t, before, 0, 0, 0, 0)
	for i := range empty {
		empty[i] = &garmin.DailySummary{CalendarDate: empty[i].CalendarDate}
	}
	for _, tc := range []struct {
		name              string
		baseline, current [7]*garmin.DailySummary
		sourceDays        int
		equal             bool
	}{
		{"absent baseline", [7]*garmin.DailySummary{}, full, 0, false},
		{"empty measurements", empty, full, 7, false},
		{"both absent", [7]*garmin.DailySummary{}, [7]*garmin.DailySummary{}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := CompareWeeklyActivity(before, after, tc.baseline, tc.current)
			if err != nil || out.Baseline.SourceDays != tc.sourceDays || out.Changes.Steps.MeasuredDaysEqual != tc.equal || out.Changes.Steps.Total.Absolute != nil || out.Changes.Steps.Total.Percent != nil || out.Changes.Steps.DailyAverage.Absolute != nil || out.Changes.Steps.DailyAverage.Percent != nil {
				t.Fatal("missing steps fabricated changes")
			}
			for _, change := range []WeeklyCalorieChanges{out.Changes.TotalKilocalories, out.Changes.ActiveKilocalories, out.Changes.BasalKilocalories} {
				if change.MeasuredDaysEqual != tc.equal || change.Total.Absolute != nil || change.Total.Percent != nil || change.DailyAverage.Absolute != nil || change.DailyAverage.Percent != nil {
					t.Fatal("missing calories fabricated changes")
				}
			}
		})
	}
	zero := comparisonWeek(t, before, 0, 0, 0, 0)
	for _, current := range [][7]*garmin.DailySummary{full, comparisonWeek(t, after, 0, 0, 0, 0)} {
		out, err := CompareWeeklyActivity(before, after, zero, current)
		if err != nil || out.Changes.Steps.Total.Absolute == nil || out.Changes.Steps.DailyAverage.Absolute == nil || out.Changes.Steps.Total.Percent != nil || out.Changes.Steps.DailyAverage.Percent != nil || !out.Changes.Steps.MeasuredDaysEqual {
			t.Fatal("zero step reference lost absolute change")
		}
		for _, change := range []WeeklyCalorieChanges{out.Changes.TotalKilocalories, out.Changes.ActiveKilocalories, out.Changes.BasalKilocalories} {
			if change.Total.Absolute == nil || change.DailyAverage.Absolute == nil || change.Total.Percent != nil || change.DailyAverage.Percent != nil {
				t.Fatal("zero calorie reference lost absolute change")
			}
		}
	}
	// Missing current measurements are independent of missing baseline data.
	out, err := CompareWeeklyActivity(after, before, full, empty)
	if err != nil || out.Changes.Steps.Total.Absolute != nil || out.Current.SourceDays != 7 {
		t.Fatal("empty current source treated as zero")
	}
}

func TestCompareWeeklyActivityValidationAndIndependence(t *testing.T) {
	data := comparisonWeek(t, "2024-02-29", 100, 2000.5, 500.125, 1500.375)
	out, err := CompareWeeklyActivity("2024-02-26", "2024-03-03", data, data)
	if err != nil || *out.Changes.Steps.Total.Absolute != 0 || *out.Changes.Steps.Total.Percent != 0 || *out.Changes.TotalKilocalories.DailyAverage.Absolute != 0 {
		t.Fatal("same-week equality changed")
	}
	*out.Baseline.Days[0].Steps, *out.Baseline.Steps.Total = 9, 9
	if *out.Current.Days[0].Steps != 100 || *data[0].TotalSteps != 100 || *out.Current.Steps.Total != 700 {
		t.Fatal("comparison aliases source or other week")
	}
	for _, anchors := range [][2]string{{"2026-02-29", "2027-01-06"}, {"2026-12-29", "2026-02-29"}, {"9999-12-31", "2027-01-06"}, {"2026-12-29", "0000-01-01"}} {
		if _, err := CompareWeeklyActivity(anchors[0], anchors[1], [7]*garmin.DailySummary{}, [7]*garmin.DailySummary{}); err == nil {
			t.Fatal("invalid week accepted")
		}
	}
	for i := range 2 {
		var weeks [2][7]*garmin.DailySummary
		weeks[i][0] = &garmin.DailySummary{CalendarDate: "2026-12-29"}
		if out, err := CompareWeeklyActivity("2026-12-29", "2027-01-06", weeks[0], weeks[1]); !errors.Is(err, garmin.ErrInvalidResponse) || len(out.Baseline.Days) != 0 {
			t.Fatal("invalid source returned partial comparison")
		}
	}
	beforeDates, _ := WeekDates("2026-12-29")
	afterDates, _ := WeekDates("2027-01-06")
	before := [7]*garmin.DailySummary{{CalendarDate: beforeDates[0], TotalSteps: ptr(int64(math.MaxInt64)), TotalKilocalories: ptr(math.SmallestNonzeroFloat64)}}
	after := [7]*garmin.DailySummary{{CalendarDate: afterDates[0], TotalSteps: ptr(int64(math.MaxInt64 - 1)), TotalKilocalories: ptr(math.MaxFloat64)}}
	out, err = CompareWeeklyActivity("2026-12-29", "2027-01-06", before, after)
	if err != nil || *out.Changes.Steps.Total.Absolute != -1 || out.Changes.TotalKilocalories.Total.Percent != nil || *out.Changes.TotalKilocalories.Total.Absolute != math.MaxFloat64 {
		t.Fatal("numeric limits lost exact change or produced infinite percentage")
	}
	if _, err := json.Marshal(out); err != nil {
		t.Fatal(err)
	}
	before[1] = &garmin.DailySummary{CalendarDate: beforeDates[1], TotalSteps: ptr(int64(1))}
	if _, err := CompareWeeklyActivity("2026-12-29", "2027-01-06", before, after); !errors.Is(err, garmin.ErrInvalidResponse) {
		t.Fatal("overflowing aggregate accepted")
	}
}
