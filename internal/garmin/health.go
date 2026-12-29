package garmin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"time"
)

// DailySummary is an explicit allowlist of numerical health fields in Garmin's
// UserDailySummaryDto. Unknown fields, profile identifiers, free text and GPS
// coordinates are discarded when decoding. Nil differs from a measured zero.
type DailySummary struct {
	CalendarDate               string   `json:"calendarDate,omitempty"`
	TotalSteps                 *int64   `json:"totalSteps,omitempty"`
	DailyStepGoal              *int64   `json:"dailyStepGoal,omitempty"`
	TotalKilocalories          *float64 `json:"totalKilocalories,omitempty"`
	ActiveKilocalories         *float64 `json:"activeKilocalories,omitempty"`
	BMRKilocalories            *float64 `json:"bmrKilocalories,omitempty"`
	RestingHeartRate           *int64   `json:"restingHeartRate,omitempty"`
	MinHeartRate               *int64   `json:"minHeartRate,omitempty"`
	MaxHeartRate               *int64   `json:"maxHeartRate,omitempty"`
	AverageStressLevel         *int64   `json:"averageStressLevel,omitempty"`
	MaxStressLevel             *int64   `json:"maxStressLevel,omitempty"`
	BodyBatteryChargedValue    *int64   `json:"bodyBatteryChargedValue,omitempty"`
	BodyBatteryDrainedValue    *int64   `json:"bodyBatteryDrainedValue,omitempty"`
	BodyBatteryHighestValue    *int64   `json:"bodyBatteryHighestValue,omitempty"`
	BodyBatteryLowestValue     *int64   `json:"bodyBatteryLowestValue,omitempty"`
	BodyBatteryMostRecentValue *int64   `json:"bodyBatteryMostRecentValue,omitempty"`
	BodyBatteryAtWakeTime      *int64   `json:"bodyBatteryAtWakeTime,omitempty"`
	AverageSpO2                *float64 `json:"averageSpo2,omitempty"`
	LowestSpO2                 *int64   `json:"lowestSpo2,omitempty"`
	ModerateIntensityMinutes   *int64   `json:"moderateIntensityMinutes,omitempty"`
	VigorousIntensityMinutes   *int64   `json:"vigorousIntensityMinutes,omitempty"`
}

// Sleep includes only scalar measurements from the documented DailySleepDTO.
// Durations are seconds, oxygen values are percentages, and heart rate is bpm.
type Sleep struct {
	CalendarDate             string   `json:"calendarDate,omitempty"`
	SleepTimeSeconds         *int64   `json:"sleepTimeSeconds,omitempty"`
	NapTimeSeconds           *int64   `json:"napTimeSeconds,omitempty"`
	DeepSleepSeconds         *int64   `json:"deepSleepSeconds,omitempty"`
	LightSleepSeconds        *int64   `json:"lightSleepSeconds,omitempty"`
	REMSleepSeconds          *int64   `json:"remSleepSeconds,omitempty"`
	AwakeSleepSeconds        *int64   `json:"awakeSleepSeconds,omitempty"`
	UnmeasurableSleepSeconds *int64   `json:"unmeasurableSleepSeconds,omitempty"`
	AverageSpO2Value         *float64 `json:"averageSpO2Value,omitempty"`
	LowestSpO2Value          *int64   `json:"lowestSpO2Value,omitempty"`
	AverageRespirationValue  *float64 `json:"averageRespirationValue,omitempty"`
	AverageHeartRate         *float64 `json:"avgHeartRate,omitempty"`
	AverageSleepStress       *float64 `json:"avgSleepStress,omitempty"`
	AwakeCount               *int64   `json:"awakeCount,omitempty"`
}

func (c *Client) DailySummary(ctx context.Context, date string) (*DailySummary, error) {
	if _, err := parseDate(date); err != nil {
		return nil, err
	}
	body, err := c.get(ctx, "/usersummary-service/usersummary/daily", url.Values{"calendarDate": {date}})
	if err != nil {
		return nil, err
	}
	var result DailySummary
	if err := decodeData(body, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) DailySleep(ctx context.Context, date string) (*Sleep, error) {
	if _, err := parseDate(date); err != nil {
		return nil, err
	}
	body, err := c.get(ctx, "/sleep-service/sleep/dailySleep", url.Values{"date": {date}})
	if err != nil {
		return nil, err
	}
	var result Sleep
	if err := decodeData(body, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// SleepSummaries performs one range request, with at most 31 inclusive dates.
// Larger imports must be split and checkpointed by the synchronization layer.
func (c *Client) SleepSummaries(ctx context.Context, startDate, endDate string) ([]Sleep, error) {
	if err := validateRange(startDate, endDate, 31); err != nil {
		return nil, err
	}
	body, err := c.get(ctx, "/sleep-service/sleep/dailySleepSummariesByDate",
		url.Values{"startDate": {startDate}, "endDate": {endDate}})
	if err != nil {
		return nil, err
	}
	var result []Sleep
	if err := decodeData(body, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func parseDate(value string) (time.Time, error) {
	date, err := time.Parse(time.DateOnly, value)
	if err != nil || date.Format(time.DateOnly) != value {
		return time.Time{}, ErrInvalidDate
	}
	return date, nil
}

func validateRange(startDate, endDate string, maxDays int) error {
	start, err := parseDate(startDate)
	if err != nil {
		return err
	}
	end, err := parseDate(endDate)
	if err != nil {
		return err
	}
	// AddDate avoids duration overflow for widely separated valid dates.
	if end.Before(start) || end.After(start.AddDate(0, 0, maxDays-1)) {
		return ErrInvalidRange
	}
	return nil
}

func decodeData(body []byte, result any) error {
	body = bytes.TrimSpace(body)
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		return ErrNoData
	}
	if json.Unmarshal(body, result) != nil {
		// Never propagate JSON decoding errors containing upstream field values.
		return ErrInvalidResponse
	}
	return nil
}
