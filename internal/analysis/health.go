package analysis

import "github.com/momzbrams/garmin-mcp/internal/garmin"

type HealthDataset struct {
	SourceDays   int                          `json:"source_days"`
	SourceDates  []string                     `json:"source_dates"`
	Measurements map[string]AverageStatistics `json:"measurements"`
	Durations    map[string]CalorieStatistics `json:"durations_seconds,omitempty"`
}

type HealthPeriod struct {
	Group        string                   `json:"group"`
	StartDate    string                   `json:"start_date"`
	EndDate      string                   `json:"end_date"`
	CalendarDays int                      `json:"calendar_days"`
	Datasets     map[string]HealthDataset `json:"datasets"`
}

type HealthDatasetChanges struct {
	Measurements map[string]AverageChanges       `json:"measurements"`
	Durations    map[string]WeeklyCalorieChanges `json:"durations_seconds,omitempty"`
}

type HealthComparison struct {
	Baseline HealthPeriod                    `json:"baseline"`
	Current  HealthPeriod                    `json:"current"`
	Changes  map[string]HealthDatasetChanges `json:"changes"`
}

func CompareHealthPeriods(before, after HealthPeriod) HealthComparison {
	out := HealthComparison{Baseline: before, Current: after, Changes: make(map[string]HealthDatasetChanges, len(before.Datasets))}
	for name, baseline := range before.Datasets {
		current := after.Datasets[name]
		changes := HealthDatasetChanges{Measurements: make(map[string]AverageChanges, len(baseline.Measurements))}
		for metric, stats := range baseline.Measurements {
			changes.Measurements[metric] = averageChanges(stats, current.Measurements[metric])
		}
		if len(baseline.Durations) > 0 {
			changes.Durations = make(map[string]WeeklyCalorieChanges, len(baseline.Durations))
			for metric, stats := range baseline.Durations {
				changes.Durations[metric] = weeklyCalorieChanges(stats, current.Durations[metric])
			}
		}
		out.Changes[name] = changes
	}
	return out
}

type healthMetric[T any] struct {
	name    string
	value   func(T) *float64
	percent bool
	sum     bool
}

func analyzeHealthDataset[T any](dates []string, days map[string][]T, multiple bool, metrics []healthMetric[T]) (HealthDataset, error) {
	out := HealthDataset{SourceDates: []string{}, Measurements: make(map[string]AverageStatistics)}
	totals := make([]CalorieStatistics, len(metrics))
	for _, date := range dates {
		rows := days[date]
		if len(rows) == 0 {
			continue
		}
		if !multiple && len(rows) != 1 {
			return HealthDataset{}, garmin.ErrInvalidResponse
		}
		out.SourceDates = append(out.SourceDates, date)
		for i, metric := range metrics {
			// Average same-day samples first so each measured date has equal weight.
			var daily CalorieStatistics
			for _, row := range rows {
				value := metric.value(row)
				if value != nil && (*value < 0 || metric.percent && *value > 100) {
					return HealthDataset{}, garmin.ErrInvalidResponse
				}
				if err := daily.add(value); err != nil {
					return HealthDataset{}, err
				}
			}
			if err := totals[i].add(daily.average()); err != nil {
				return HealthDataset{}, err
			}
		}
	}
	out.SourceDays = len(out.SourceDates)
	for i, metric := range metrics {
		stat := totals[i]
		if metric.sum {
			if out.Durations == nil {
				out.Durations = make(map[string]CalorieStatistics)
			}
			stat.DailyAverage = stat.average()
			out.Durations[metric.name] = stat
		} else {
			out.Measurements[metric.name] = AverageStatistics{MeasuredDays: stat.MeasuredDays, DailyAverage: stat.average()}
		}
	}
	return out, nil
}

func asFloat(value *int64) *float64 {
	if value == nil {
		return nil
	}
	n := float64(*value)
	return &n
}

func AnalyzeHRV(dates []string, rows map[string][]garmin.HRV) (HealthDataset, error) {
	for _, items := range rows {
		for _, item := range items {
			if item.Summary == nil {
				return HealthDataset{}, garmin.ErrInvalidResponse
			}
		}
	}
	return analyzeHealthDataset(dates, rows, false, []healthMetric[garmin.HRV]{
		{name: "last_night_average", value: func(r garmin.HRV) *float64 { return asFloat(r.Summary.LastNightAverage) }},
		{name: "last_night_5_min_high", value: func(r garmin.HRV) *float64 { return asFloat(r.Summary.LastNight5MinHigh) }},
	})
}

func AnalyzeBodyBattery(dates []string, rows map[string][]garmin.BodyBatteryReport) (HealthDataset, error) {
	return analyzeHealthDataset(dates, rows, false, []healthMetric[garmin.BodyBatteryReport]{
		{name: "charged", value: func(r garmin.BodyBatteryReport) *float64 { return asFloat(r.Charged) }},
		{name: "drained", value: func(r garmin.BodyBatteryReport) *float64 { return asFloat(r.Drained) }},
	})
}

func AnalyzeStress(dates []string, rows map[string][]garmin.StressSummary) (HealthDataset, error) {
	values := make(map[string][]garmin.StressValues)
	for date, items := range rows {
		for _, item := range items {
			value := garmin.StressValues{}
			if item.Values != nil {
				value = *item.Values
			}
			values[date] = append(values[date], value)
		}
	}
	return analyzeHealthDataset(dates, values, false, []healthMetric[garmin.StressValues]{
		{name: "overall_level", value: func(r garmin.StressValues) *float64 { return r.OverallStressLevel }},
		{name: "high", value: func(r garmin.StressValues) *float64 { return r.HighStressDuration }, sum: true},
		{name: "medium", value: func(r garmin.StressValues) *float64 { return r.MediumStressDuration }, sum: true},
		{name: "low", value: func(r garmin.StressValues) *float64 { return r.LowStressDuration }, sum: true},
		{name: "rest", value: func(r garmin.StressValues) *float64 { return r.RestStressDuration }, sum: true},
	})
}

func AnalyzeHeartRate(dates []string, rows map[string][]garmin.HeartRate) (HealthDataset, error) {
	return analyzeHealthDataset(dates, rows, false, []healthMetric[garmin.HeartRate]{
		{name: "resting_bpm", value: func(r garmin.HeartRate) *float64 { return asFloat(r.RestingHeartRate) }},
		{name: "lowest_bpm", value: func(r garmin.HeartRate) *float64 { return asFloat(r.MinHeartRate) }},
		{name: "highest_bpm", value: func(r garmin.HeartRate) *float64 { return asFloat(r.MaxHeartRate) }},
	})
}

func AnalyzeSpO2(dates []string, rows map[string][]garmin.SpO2) (HealthDataset, error) {
	return analyzeHealthDataset(dates, rows, false, []healthMetric[garmin.SpO2]{
		{name: "average_percent", value: func(r garmin.SpO2) *float64 { return r.AverageSpO2 }, percent: true},
		{name: "lowest_percent", value: func(r garmin.SpO2) *float64 { return asFloat(r.LowestSpO2) }, percent: true},
	})
}

func AnalyzeWeight(dates []string, rows map[string][]garmin.WeightEntry) (HealthDataset, error) {
	return analyzeHealthDataset(dates, rows, true, []healthMetric[garmin.WeightEntry]{
		{name: "weight_kg", value: func(r garmin.WeightEntry) *float64 { return r.Weight }},
		{name: "bmi", value: func(r garmin.WeightEntry) *float64 { return r.BMI }},
		{name: "body_fat", value: func(r garmin.WeightEntry) *float64 { return r.BodyFat }},
		{name: "body_water", value: func(r garmin.WeightEntry) *float64 { return r.BodyWater }},
		{name: "bone_mass", value: func(r garmin.WeightEntry) *float64 { return asFloat(r.BoneMass) }},
		{name: "muscle_mass", value: func(r garmin.WeightEntry) *float64 { return asFloat(r.MuscleMass) }},
		{name: "visceral_fat", value: func(r garmin.WeightEntry) *float64 { return asFloat(r.VisceralFat) }},
		{name: "metabolic_age", value: func(r garmin.WeightEntry) *float64 { return r.MetabolicAge }},
	})
}

func AnalyzeVO2Max(dates []string, rows map[string][]garmin.VO2MaxMeasurement) (HealthDataset, error) {
	return analyzeHealthDataset(dates, rows, false, []healthMetric[garmin.VO2MaxMeasurement]{
		{name: "precise_value", value: func(r garmin.VO2MaxMeasurement) *float64 { return r.VO2MaxPreciseValue }},
		{name: "reported_value", value: func(r garmin.VO2MaxMeasurement) *float64 { return r.VO2MaxValue }},
	})
}
