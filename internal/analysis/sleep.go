package analysis

import (
	"math"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// AverageStatistics deliberately omits sums for physiological measurements.
type AverageStatistics struct {
	MeasuredDays int      `json:"measured_days"`
	DailyAverage *float64 `json:"daily_average"`
}

type SleepPeriod struct {
	StartDate    string                       `json:"start_date"`
	EndDate      string                       `json:"end_date"`
	CalendarDays int                          `json:"calendar_days"`
	SourceDays   int                          `json:"source_days"`
	SourceDates  []string                     `json:"source_dates"`
	Durations    map[string]StepStatistics    `json:"durations_seconds"`
	Counts       map[string]StepStatistics    `json:"counts"`
	Measurements map[string]AverageStatistics `json:"measurements"`
}

var sleepDurations = []string{"sleep", "nap", "deep", "light", "rem", "awake", "unmeasurable"}
var sleepMeasurements = []string{"average_spo2", "lowest_spo2", "respiration", "heart_rate", "stress"}

// AnalyzeSleepPeriod aggregates filtered fields without inferring stage sums,
// time in bed, sleep efficiency or diagnostic thresholds. Nil sources and fields
// stay unavailable, distinct from measured zero. Source dates must match exactly.
func AnalyzeSleepPeriod(startDate, endDate string, sources []*garmin.Sleep) (SleepPeriod, error) {
	dates, err := PeriodDates(startDate, endDate)
	if err != nil {
		return SleepPeriod{}, err
	}
	if len(dates) != len(sources) {
		return SleepPeriod{}, garmin.ErrInvalidResponse
	}
	out := SleepPeriod{StartDate: startDate, EndDate: endDate, CalendarDays: len(dates), SourceDates: []string{}, Durations: make(map[string]StepStatistics), Counts: map[string]StepStatistics{"awakenings": {}}, Measurements: make(map[string]AverageStatistics)}
	for _, key := range sleepDurations {
		out.Durations[key] = StepStatistics{}
	}
	averages := make(map[string]CalorieStatistics)
	for _, key := range sleepMeasurements {
		averages[key] = CalorieStatistics{}
	}
	for i, source := range sources {
		if source == nil {
			continue
		}
		if source.CalendarDate != dates[i] {
			return SleepPeriod{}, garmin.ErrInvalidResponse
		}
		out.SourceDays++
		out.SourceDates = append(out.SourceDates, dates[i])
		for index, value := range []*int64{source.SleepTimeSeconds, source.NapTimeSeconds, source.DeepSleepSeconds, source.LightSleepSeconds, source.REMSleepSeconds, source.AwakeSleepSeconds, source.UnmeasurableSleepSeconds} {
			stat := out.Durations[sleepDurations[index]]
			if err := stat.add(value); err != nil {
				return SleepPeriod{}, err
			}
			out.Durations[sleepDurations[index]] = stat
		}
		count := out.Counts["awakenings"]
		if err := count.add(source.AwakeCount); err != nil {
			return SleepPeriod{}, err
		}
		out.Counts["awakenings"] = count
		var lowest *float64
		if source.LowestSpO2Value != nil {
			v := float64(*source.LowestSpO2Value)
			lowest = &v
		}
		for index, value := range []*float64{source.AverageSpO2Value, lowest, source.AverageRespirationValue, source.AverageHeartRate, source.AverageSleepStress} {
			if value != nil && (*value < 0 || math.IsNaN(*value) || math.IsInf(*value, 0) || index < 2 && *value > 100) {
				return SleepPeriod{}, garmin.ErrInvalidResponse
			}
			stat := averages[sleepMeasurements[index]]
			if err := stat.add(value); err != nil {
				return SleepPeriod{}, err
			}
			averages[sleepMeasurements[index]] = stat
		}
	}
	for key, stat := range out.Durations {
		stat.finish()
		out.Durations[key] = stat
	}
	for key, stat := range out.Counts {
		stat.finish()
		out.Counts[key] = stat
	}
	for key, stat := range averages {
		var average *float64
		if stat.MeasuredDays > 0 {
			v := *stat.Total / float64(stat.MeasuredDays)
			average = &v
		}
		out.Measurements[key] = AverageStatistics{MeasuredDays: stat.MeasuredDays, DailyAverage: average}
	}
	return out, nil
}
