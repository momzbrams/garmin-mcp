package analysis

import (
	"time"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// PeriodDates selects explicit inclusive dates for daily through yearly reports.
// The bound is local; it makes no claim about Garmin's historical availability.
func PeriodDates(startDate, endDate string) ([]string, error) {
	start, err := time.Parse(time.DateOnly, startDate)
	if err != nil || start.Format(time.DateOnly) != startDate {
		return nil, garmin.ErrInvalidDate
	}
	end, err := time.Parse(time.DateOnly, endDate)
	if err != nil || end.Format(time.DateOnly) != endDate {
		return nil, garmin.ErrInvalidDate
	}
	if end.Before(start) || end.After(start.AddDate(0, 0, 365)) {
		return nil, garmin.ErrInvalidRange
	}
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	dates := make([]string, days)
	for i := range dates {
		dates[i] = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	return dates, nil
}
