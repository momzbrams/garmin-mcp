package garmin

import "context"

// VO2MaxSummary is the allowlist of Garmin's MaxMetDTO. The nested sport
// measurements retain their original grouping; absent sports differ from zero.
type VO2MaxSummary struct {
	Generic *VO2MaxMeasurement `json:"generic,omitempty"`
	Cycling *VO2MaxMeasurement `json:"cycling,omitempty"`
	Rowing  *VO2MaxMeasurement `json:"rowing,omitempty"`
}

// VO2MaxMeasurement retains only the date and numeric values in VO2MaxDTO.
// The pinned schema does not specify units, so values are not converted.
type VO2MaxMeasurement struct {
	CalendarDate       string   `json:"calendarDate,omitempty"`
	VO2MaxPreciseValue *float64 `json:"vo2MaxPreciseValue,omitempty"`
	VO2MaxValue        *float64 `json:"vo2MaxValue,omitempty"`
}

// VO2MaxSummaries requests all available sport groups. The 31-date limit is a
// local request bound, not a claim about Garmin's undocumented maximum window.
func (c *Client) VO2MaxSummaries(ctx context.Context, startDate, endDate string) ([]VO2MaxSummary, error) {
	if err := validateRange(startDate, endDate, 31); err != nil {
		return nil, err
	}
	return readHealth[[]VO2MaxSummary](ctx, c, cacheRequest{"vo2-max-summaries", startDate, endDate},
		"/metrics-service/metrics/maxmet/daily/"+startDate+"/"+endDate, nil)
}
