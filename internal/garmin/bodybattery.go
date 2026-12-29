package garmin

import (
	"context"
	"net/url"
)

// BodyBatteryReport retains the daily charge and drain measurements from
// BodyBatteryDailyReportDTO on Garmin's 0–100 Body Battery scale. Raw readings,
// timestamps, feedback and activity events are deliberately excluded.
type BodyBatteryReport struct {
	Date    string `json:"date,omitempty"`
	Charged *int64 `json:"charged,omitempty"`
	Drained *int64 `json:"drained,omitempty"`
}

// BodyBatteryReports reads at most 31 inclusive dates. Optional chunks are
// omitted because only the daily totals, not interval readings, are retained.
func (c *Client) BodyBatteryReports(ctx context.Context, startDate, endDate string) ([]BodyBatteryReport, error) {
	if err := validateRange(startDate, endDate, 31); err != nil {
		return nil, err
	}
	return readHealth[[]BodyBatteryReport](ctx, c, cacheRequest{"body-battery-reports", startDate, endDate},
		"/wellness-service/wellness/bodyBattery/reports/daily",
		url.Values{"startDate": {startDate}, "endDate": {endDate}})
}
