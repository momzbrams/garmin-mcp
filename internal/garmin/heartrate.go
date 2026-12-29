package garmin

import (
	"context"
	"net/url"
)

// LocalCalendarDate retains only the local date from Garmin's ConnectDate.
// The UTC date-time representation is intentionally excluded.
type LocalCalendarDate struct {
	LocalDate string `json:"localDate,omitempty"`
}

// HeartRate allowlists the scalar fields of DailyHeartRateDTO, in bpm.
// Raw readings, descriptors, timestamps and profile identifiers are excluded.
type HeartRate struct {
	CalendarDate                     *LocalCalendarDate `json:"calendarDate,omitempty"`
	MaxHeartRate                     *int64             `json:"maxHeartRate,omitempty"`
	MinHeartRate                     *int64             `json:"minHeartRate,omitempty"`
	RestingHeartRate                 *int64             `json:"restingHeartRate,omitempty"`
	LastSevenDaysAvgRestingHeartRate *int64             `json:"lastSevenDaysAvgRestingHeartRate,omitempty"`
	AbnormalHrThresholdValue         *int64             `json:"abnormalHrThresholdValue,omitempty"`
	LowAbnormalHrThresholdValue      *int64             `json:"lowAbnormalHrThresholdValue,omitempty"`
}

func (c *Client) DailyHeartRate(ctx context.Context, date string) (*HeartRate, error) {
	if _, err := parseDate(date); err != nil {
		return nil, err
	}
	result, err := readHealth[HeartRate](ctx, c, cacheRequest{"daily-heart-rate", date, date},
		"/wellness-service/wellness/dailyHeartRate", url.Values{"date": {date}})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
