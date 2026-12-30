package analysis

import "github.com/momzbrams/garmin-mcp/internal/garmin"

type SportVolume struct {
	MeasuredActivities int      `json:"measured_activities"`
	Total              *float64 `json:"total"`
	AveragePerActivity *float64 `json:"average_per_activity"`
}

type SportTotals struct {
	ActivityCount   int64       `json:"activity_count"`
	DurationSeconds SportVolume `json:"duration_seconds"`
	DistanceMeters  SportVolume `json:"distance_meters"`
	Calories        SportVolume `json:"calories_kcal"`
}

type SportPeriod struct {
	StartDate    string                 `json:"start_date"`
	EndDate      string                 `json:"end_date"`
	CalendarDays int                    `json:"calendar_days"`
	ActiveDays   int                    `json:"active_days"`
	Total        SportTotals            `json:"total"`
	ByType       map[string]SportTotals `json:"by_type"`
}

type SportVolumeChange struct {
	MeasuredActivitiesEqual bool          `json:"measured_activities_equal"`
	Total                   CalorieChange `json:"total"`
	AveragePerActivity      CalorieChange `json:"average_per_activity"`
}

type SportTotalsChange struct {
	ActivityCount   StepChange        `json:"activity_count"`
	DurationSeconds SportVolumeChange `json:"duration_seconds"`
	DistanceMeters  SportVolumeChange `json:"distance_meters"`
	Calories        SportVolumeChange `json:"calories_kcal"`
}

type SportComparison struct {
	Baseline SportPeriod                  `json:"baseline"`
	Current  SportPeriod                  `json:"current"`
	Total    SportTotalsChange            `json:"total_changes"`
	ByType   map[string]SportTotalsChange `json:"changes_by_type"`
}

type sportAccumulator struct {
	count                        int64
	duration, distance, calories CalorieStatistics
}

func (s *sportAccumulator) add(item garmin.Activity) error {
	for _, field := range []struct {
		stat  *CalorieStatistics
		value *float64
	}{
		{&s.duration, item.Duration}, {&s.distance, item.Distance}, {&s.calories, item.Calories},
	} {
		if field.value != nil && *field.value < 0 {
			return garmin.ErrInvalidResponse
		}
		if err := field.stat.add(field.value); err != nil {
			return err
		}
	}
	s.count++
	return nil
}

func (s sportAccumulator) totals() SportTotals {
	volume := func(stat CalorieStatistics) SportVolume {
		return SportVolume{MeasuredActivities: stat.MeasuredDays, Total: stat.Total, AveragePerActivity: stat.average()}
	}
	return SportTotals{ActivityCount: s.count, DurationSeconds: volume(s.duration), DistanceMeters: volume(s.distance), Calories: volume(s.calories)}
}

func AnalyzeSportPeriod(dates []string, days map[string][]garmin.Activity) (SportPeriod, error) {
	if len(dates) == 0 {
		return SportPeriod{}, garmin.ErrInvalidRange
	}
	out := SportPeriod{StartDate: dates[0], EndDate: dates[len(dates)-1], CalendarDays: len(dates), ByType: make(map[string]SportTotals)}
	var total sportAccumulator
	byType := make(map[string]sportAccumulator)
	seen := make(map[int64]string)
	for _, date := range dates {
		if len(days[date]) > 0 {
			out.ActiveDays++
		}
		for _, item := range days[date] {
			if _, err := garmin.ActivityCalendarDate(item, date, date); err != nil {
				return SportPeriod{}, err
			}
			id := *item.ActivityID
			if previous, ok := seen[id]; ok {
				if previous != date {
					return SportPeriod{}, garmin.ErrInvalidResponse
				}
				continue
			}
			seen[id] = date
			key := "unknown"
			if item.ActivityType != nil && item.ActivityType.TypeKey != "" {
				key = item.ActivityType.TypeKey
			}
			sport := byType[key]
			if err := sport.add(item); err != nil {
				return SportPeriod{}, err
			}
			byType[key] = sport
			if err := total.add(item); err != nil {
				return SportPeriod{}, err
			}
		}
	}
	for key, stat := range byType {
		out.ByType[key] = stat.totals()
	}
	out.Total = total.totals()
	return out, nil
}

func CompareSportPeriods(before, after SportPeriod) SportComparison {
	out := SportComparison{Baseline: before, Current: after, Total: sportTotalsChange(before.Total, after.Total), ByType: make(map[string]SportTotalsChange)}
	for key, stats := range before.ByType {
		out.ByType[key] = sportTotalsChange(stats, after.ByType[key])
	}
	for key, stats := range after.ByType {
		if _, ok := out.ByType[key]; !ok {
			out.ByType[key] = sportTotalsChange(SportTotals{}, stats)
		}
	}
	return out
}

func sportTotalsChange(before, after SportTotals) SportTotalsChange {
	volume := func(a, b SportVolume) SportVolumeChange {
		return SportVolumeChange{
			MeasuredActivitiesEqual: a.MeasuredActivities == b.MeasuredActivities,
			Total:                   calorieChange(a.Total, b.Total), AveragePerActivity: calorieChange(a.AveragePerActivity, b.AveragePerActivity),
		}
	}
	delta := after.ActivityCount - before.ActivityCount
	return SportTotalsChange{
		ActivityCount:   StepChange{Absolute: &delta, Percent: changePercent(float64(delta), float64(before.ActivityCount))},
		DurationSeconds: volume(before.DurationSeconds, after.DurationSeconds),
		DistanceMeters:  volume(before.DistanceMeters, after.DistanceMeters),
		Calories:        volume(before.Calories, after.Calories),
	}
}
