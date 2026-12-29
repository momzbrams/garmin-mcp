package garmin

import "context"

// SpO2 allowlists the six saturation measurements in DailySpO2AndAcclimationDTO,
// in percent. Raw readings, descriptors, timestamps and identifiers are omitted.
type SpO2 struct {
	CalendarDate         string   `json:"calendarDate,omitempty"`
	AverageSpO2          *float64 `json:"averageSpO2,omitempty"`
	LowestSpO2           *int64   `json:"lowestSpO2,omitempty"`
	LastSevenDaysAvgSpO2 *float64 `json:"lastSevenDaysAvgSpO2,omitempty"`
	LatestSpO2           *int64   `json:"latestSpO2,omitempty"`
	AvgSleepSpO2         *float64 `json:"avgSleepSpO2,omitempty"`
	AvgTomorrowSleepSpO2 *float64 `json:"avgTomorrowSleepSpO2,omitempty"`
}

func (c *Client) DailySpO2(ctx context.Context, date string) (*SpO2, error) {
	if _, err := parseDate(date); err != nil {
		return nil, err
	}
	result, err := readHealth[SpO2](ctx, c, cacheRequest{"daily-spo2", date, date},
		"/wellness-service/wellness/daily/spo2acclimation/"+date, nil)
	if err != nil {
		return nil, err
	}
	return &result, nil
}
