package garmin

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// ActivitySearch requires explicit dates and pagination. Limits are local
// safeguards, not claims about Garmin's undocumented maximum page/window size.
type ActivitySearch struct {
	StartDate string
	EndDate   string
	Start     int
	Limit     int
}

const (
	MaxActivityPageSize = 99
	MaxActivityOffset   = 2147483647 - MaxActivityPageSize
)

func (q ActivitySearch) Validate() error {
	if err := validateRange(q.StartDate, q.EndDate, 366); err != nil {
		return err
	}
	if q.Start < 0 || q.Start > MaxActivityOffset || q.Limit < 1 || q.Limit > MaxActivityPageSize {
		return ErrInvalidPagination
	}
	return nil
}

// Activity retains selected SummarizedActivityDTO measurements. Activity IDs
// support subsequent detail reads; owner identifiers and user text are omitted.
type Activity struct {
	ActivityID              *int64        `json:"activityId,omitempty"`
	StartTimeLocal          string        `json:"startTimeLocal,omitempty"`
	ActivityType            *ActivityType `json:"activityType,omitempty"`
	Distance                *float64      `json:"distance,omitempty"`
	Duration                *float64      `json:"duration,omitempty"`
	ElapsedDuration         *float64      `json:"elapsedDuration,omitempty"`
	MovingDuration          *float64      `json:"movingDuration,omitempty"`
	ElevationGain           *float64      `json:"elevationGain,omitempty"`
	ElevationLoss           *float64      `json:"elevationLoss,omitempty"`
	AverageSpeed            *float64      `json:"averageSpeed,omitempty"`
	MaxSpeed                *float64      `json:"maxSpeed,omitempty"`
	Calories                *float64      `json:"calories,omitempty"`
	BMRCalories             *float64      `json:"bmrCalories,omitempty"`
	AverageHR               *float64      `json:"averageHR,omitempty"`
	MaxHR                   *float64      `json:"maxHR,omitempty"`
	Steps                   *int64        `json:"steps,omitempty"`
	AvgPower                *float64      `json:"avgPower,omitempty"`
	MaxPower                *float64      `json:"maxPower,omitempty"`
	AerobicTrainingEffect   *float64      `json:"aerobicTrainingEffect,omitempty"`
	AnaerobicTrainingEffect *float64      `json:"anaerobicTrainingEffect,omitempty"`
}

type ActivityType struct {
	TypeID       *int64 `json:"typeId,omitempty"`
	TypeKey      string `json:"typeKey,omitempty"`
	ParentTypeID *int64 `json:"parentTypeId,omitempty"`
}

// SearchActivities reads exactly one page in descending local-start order,
// excluding child activities to avoid counting multisport legs twice. It never
// follows pages automatically, so caller cancellation and work remain bounded.
func (c *Client) SearchActivities(ctx context.Context, q ActivitySearch) ([]Activity, error) {
	if err := q.Validate(); err != nil {
		return nil, err
	}
	query := activitySearchValues(q)
	// Pagination is part of the dataset key; existing health cache keys remain
	// unchanged. Dates still drive the common freshness policy.
	req := cacheRequest{"activities-page:" + query.Encode(), q.StartDate, q.EndDate}
	return readHealth[[]Activity](ctx, c, req,
		"/activitylist-service/activities/search/activities", query,
		func(items []Activity) bool { return len(items) <= q.Limit })
}

func activitySearchValues(q ActivitySearch) url.Values {
	return url.Values{
		"startDate": {q.StartDate}, "endDate": {q.EndDate},
		"start": {strconv.Itoa(q.Start)}, "limit": {strconv.Itoa(q.Limit)},
		"sortBy": {"startLocal"}, "sortOrder": {"desc"}, "excludeChildren": {"true"},
	}
}

func validActivity(item Activity, startDate, endDate string) bool {
	if item.ActivityID != nil && *item.ActivityID <= 0 {
		return false
	}
	if item.StartTimeLocal != "" {
		const layout = "2006-01-02 15:04:05"
		date, err := time.Parse(layout, item.StartTimeLocal)
		if err != nil || date.Format(layout) != item.StartTimeLocal {
			return false
		}
		localDate := date.Format(time.DateOnly)
		if localDate < startDate || localDate > endDate {
			return false
		}
	}
	if kind := item.ActivityType; kind != nil {
		if (kind.TypeID != nil && *kind.TypeID <= 0) || (kind.ParentTypeID != nil && *kind.ParentTypeID <= 0) {
			return false
		}
		return validActivityTypeKey(kind.TypeKey)
	}
	return true
}

// Retain bounded machine keys, never arbitrary free text or URLs.
func validActivityTypeKey(key string) bool {
	if len(key) > 64 {
		return false
	}
	for i, ch := range key {
		if (ch < 'a' || ch > 'z') && (i == 0 || (ch < '0' || ch > '9') && ch != '_') {
			return false
		}
	}
	return true
}
