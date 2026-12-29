package garmin

import "context"

// HRV retains only the numerical summary from Garmin's HrvChartDTO. Profile
// identifiers, individual readings, timestamps, status and feedback are omitted.
type HRV struct {
	Summary *HRVSummary `json:"hrvSummary,omitempty"`
}

type HRVSummary struct {
	CalendarDate      string       `json:"calendarDate,omitempty"`
	WeeklyAverage     *int64       `json:"weeklyAvg,omitempty"`
	LastNightAverage  *int64       `json:"lastNightAvg,omitempty"`
	LastNight5MinHigh *int64       `json:"lastNight5MinHigh,omitempty"`
	Baseline          *HRVBaseline `json:"baseline,omitempty"`
}

type HRVBaseline struct {
	LowUpper      *int64   `json:"lowUpper,omitempty"`
	BalancedLow   *int64   `json:"balancedLow,omitempty"`
	BalancedUpper *int64   `json:"balancedUpper,omitempty"`
	MarkerValue   *float64 `json:"markerValue,omitempty"`
}

// DailyHRV reads the single-date official endpoint using the existing bounded
// request, authentication and cache path. Nil measurements differ from zero.
func (c *Client) DailyHRV(ctx context.Context, date string) (*HRV, error) {
	if _, err := parseDate(date); err != nil {
		return nil, err
	}
	result, err := readHealth[HRV](ctx, c, cacheRequest{"daily-hrv", date, date},
		"/hrv-service/hrv/"+date, nil)
	if err != nil {
		return nil, err
	}
	return &result, nil
}
