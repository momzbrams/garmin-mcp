package analysis

import (
	"math"
	"time"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type StepStatistics struct {
	MeasuredDays int      `json:"measured_days"`
	Total        *int64   `json:"total"`
	DailyAverage *float64 `json:"daily_average"`
}

type CalorieStatistics struct {
	MeasuredDays int      `json:"measured_days"`
	Total        *float64 `json:"total"`
	DailyAverage *float64 `json:"daily_average"`
}

// ActivityPeriod reports coverage per metric. Totals cover measured days only;
// averages divide by that metric's measured days, never by missing dates.
type ActivityPeriod struct {
	StartDate          string            `json:"start_date"`
	EndDate            string            `json:"end_date"`
	CalendarDays       int               `json:"calendar_days"`
	SourceDays         int               `json:"source_days"`
	Steps              StepStatistics    `json:"steps"`
	TotalKilocalories  CalorieStatistics `json:"total_kilocalories"`
	ActiveKilocalories CalorieStatistics `json:"active_kilocalories"`
	BasalKilocalories  CalorieStatistics `json:"basal_kilocalories"`
	Days               []DailyActivity   `json:"days"`
}

// WeeklyActivity retains the period statistics contract for a seven-day week.
type WeeklyActivity = ActivityPeriod

// WeekDates returns the Monday-through-Sunday calendar dates containing date.
// A week crossing beyond four-digit years is rejected rather than truncated.
func WeekDates(date string) ([7]string, error) {
	var dates [7]string
	anchor, err := time.Parse(time.DateOnly, date)
	if err != nil || anchor.Format(time.DateOnly) != date {
		return dates, garmin.ErrInvalidDate
	}
	offset := (int(anchor.Weekday()) + 6) % 7
	monday := anchor.AddDate(0, 0, -offset)
	if monday.Year() < 0 || monday.AddDate(0, 0, 6).Year() > 9999 {
		return dates, garmin.ErrInvalidRange
	}
	for i := range dates {
		dates[i] = monday.AddDate(0, 0, i).Format(time.DateOnly)
	}
	return dates, nil
}

// AnalyzeWeeklyActivity accepts Monday-ordered daily summaries; nil means absent.
// It does no I/O, preserves the source, and rejects invalid or overflowing data.
func AnalyzeWeeklyActivity(date string, summaries [7]*garmin.DailySummary) (WeeklyActivity, error) {
	dates, err := WeekDates(date)
	if err != nil {
		return WeeklyActivity{}, err
	}
	return analyzeActivityPeriod(dates[:], summaries[:])
}

func analyzeActivityPeriod(dates []string, summaries []*garmin.DailySummary) (ActivityPeriod, error) {
	if len(dates) == 0 || len(dates) != len(summaries) {
		return ActivityPeriod{}, garmin.ErrInvalidResponse
	}
	out := ActivityPeriod{StartDate: dates[0], EndDate: dates[len(dates)-1], CalendarDays: len(dates), Days: make([]DailyActivity, 0, len(dates))}
	for i, summary := range summaries {
		day, err := AnalyzeDailyActivity(dates[i], summary)
		if err != nil {
			return ActivityPeriod{}, err
		}
		out.Days = append(out.Days, day)
		if day.SourceAvailable {
			out.SourceDays++
		}
		if err := out.Steps.add(day.Steps); err != nil {
			return ActivityPeriod{}, err
		}
		for _, metric := range []struct {
			stat  *CalorieStatistics
			value *float64
		}{
			{&out.TotalKilocalories, day.TotalKilocalories},
			{&out.ActiveKilocalories, day.ActiveKilocalories},
			{&out.BasalKilocalories, day.BasalKilocalories},
		} {
			if err := metric.stat.add(metric.value); err != nil {
				return ActivityPeriod{}, err
			}
		}
	}
	out.Steps.finish()
	for _, stat := range []*CalorieStatistics{&out.TotalKilocalories, &out.ActiveKilocalories, &out.BasalKilocalories} {
		stat.DailyAverage = stat.average()
	}
	return out, nil
}

func (s CalorieStatistics) average() *float64 {
	if s.MeasuredDays == 0 {
		return nil
	}
	value := *s.Total / float64(s.MeasuredDays)
	return &value
}

func (s *CalorieStatistics) add(value *float64) error {
	if value == nil {
		return nil
	}
	if s.Total == nil {
		s.Total = new(float64)
	}
	total := *s.Total + *value
	if math.IsInf(total, 0) || math.IsNaN(total) {
		return garmin.ErrInvalidResponse
	}
	*s.Total = total
	s.MeasuredDays++
	return nil
}

// add is shared by exact nonnegative step, duration and event-count totals.
func (s *StepStatistics) add(value *int64) error {
	if value == nil {
		return nil
	}
	if *value < 0 {
		return garmin.ErrInvalidResponse
	}
	if s.Total == nil {
		s.Total = new(int64)
	}
	if *value > math.MaxInt64-*s.Total {
		return garmin.ErrInvalidResponse
	}
	*s.Total += *value
	s.MeasuredDays++
	return nil
}

func (s *StepStatistics) finish() {
	if s.MeasuredDays > 0 {
		average := float64(*s.Total) / float64(s.MeasuredDays)
		s.DailyAverage = &average
	}
}
