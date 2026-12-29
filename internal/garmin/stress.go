package garmin

import "context"

// StressSummary allowlists the documented metrics in Garmin's
// MultiValueWellnessChartItemDTO rather than persisting arbitrary map keys.
type StressSummary struct {
	CalendarDate string        `json:"calendarDate,omitempty"`
	Values       *StressValues `json:"values,omitempty"`
}

// StressValues preserves measured zero separately from absent/null values.
// Durations are seconds; overallStressLevel retains Garmin's numeric value.
type StressValues struct {
	OverallStressLevel   *float64 `json:"overallStressLevel,omitempty"`
	HighStressDuration   *float64 `json:"highStressDuration,omitempty"`
	MediumStressDuration *float64 `json:"mediumStressDuration,omitempty"`
	LowStressDuration    *float64 `json:"lowStressDuration,omitempty"`
	RestStressDuration   *float64 `json:"restStressDuration,omitempty"`
}

func (c *Client) StressSummaries(ctx context.Context, startDate, endDate string) ([]StressSummary, error) {
	if err := validateRange(startDate, endDate, 28); err != nil {
		return nil, err
	}
	return readHealth[[]StressSummary](ctx, c, cacheRequest{"stress-summaries", startDate, endDate},
		"/usersummary-service/stats/stress/daily/"+startDate+"/"+endDate, nil)
}
