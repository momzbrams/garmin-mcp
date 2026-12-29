package garmin

import (
	"context"
	"strconv"
	"time"
)

// ActivityDetails retains selected ActivitySummaryDTO fields, never metadata,
// owner information, free text, GPS or routes. It differs from search results.
type ActivityDetails struct {
	ActivityID     *int64                `json:"activityId,omitempty"`
	ActivityType   *ActivityType         `json:"activityTypeDTO,omitempty"`
	Summary        *ActivityMeasurements `json:"summaryDTO,omitempty"`
	SplitSummaries []ActivitySplit       `json:"splitSummaries,omitempty"`
}

// ActivityMeasurements is the common numerical allowlist of SummaryDTO and
// SplitSummaryDTO. Local start time is validated and retained without conversion.
type ActivityMeasurements struct {
	StartTimeLocal          string   `json:"startTimeLocal,omitempty"`
	Distance                *float64 `json:"distance,omitempty"`
	Duration                *float64 `json:"duration,omitempty"`
	MovingDuration          *float64 `json:"movingDuration,omitempty"`
	ElapsedDuration         *float64 `json:"elapsedDuration,omitempty"`
	ElevationGain           *float64 `json:"elevationGain,omitempty"`
	ElevationLoss           *float64 `json:"elevationLoss,omitempty"`
	AverageSpeed            *float64 `json:"averageSpeed,omitempty"`
	MaxSpeed                *float64 `json:"maxSpeed,omitempty"`
	Calories                *float64 `json:"calories,omitempty"`
	BMRCalories             *float64 `json:"bmrCalories,omitempty"`
	AverageHR               *float64 `json:"averageHR,omitempty"`
	MaxHR                   *float64 `json:"maxHR,omitempty"`
	MinHR                   *float64 `json:"minHR,omitempty"`
	AveragePower            *float64 `json:"averagePower,omitempty"`
	MaxPower                *float64 `json:"maxPower,omitempty"`
	NormalizedPower         *float64 `json:"normalizedPower,omitempty"`
	TrainingEffect          *float64 `json:"trainingEffect,omitempty"`
	AnaerobicTrainingEffect *float64 `json:"anaerobicTrainingEffect,omitempty"`
	TrainingStressScore     *float64 `json:"trainingStressScore,omitempty"`
	IntensityFactor         *float64 `json:"intensityFactor,omitempty"`
	AverageRunCadence       *float64 `json:"averageRunCadence,omitempty"`
	MaxRunCadence           *float64 `json:"maxRunCadence,omitempty"`
	AverageBikeCadence      *float64 `json:"averageBikeCadence,omitempty"`
	AverageSwimCadence      *float64 `json:"averageSwimCadence,omitempty"`
	Steps                   *int64   `json:"steps,omitempty"`
	TotalReps               *int64   `json:"totalReps,omitempty"`
	TotalSets               *int64   `json:"totalSets,omitempty"`
	ActiveSets              *int64   `json:"activeSets,omitempty"`
}

type ActivitySplit struct {
	ActivityMeasurements
	MessageIndex *int64 `json:"messageIndex,omitempty"`
	SplitType    string `json:"splitType,omitempty"`
	NoOfSplits   *int64 `json:"noOfSplits,omitempty"`
}

func ValidateActivityID(id int64) error {
	if id <= 0 {
		return ErrInvalidActivityID
	}
	return nil
}

func (c *Client) ActivityDetails(ctx context.Context, id int64) (*ActivityDetails, error) {
	if err := ValidateActivityID(id); err != nil {
		return nil, err
	}
	key := strconv.FormatInt(id, 10)
	// An ID-only read has no requested date window. Empty bounds deliberately
	// use the recent TTL, even when the returned activity is historical.
	result, err := readHealth[ActivityDetails](ctx, c, cacheRequest{"activity-detail:" + key, "", ""},
		"/activity-service/activity/"+key, nil,
		func(value ActivityDetails) bool { return value.ActivityID == nil || *value.ActivityID == id })
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func validActivityDetails(value ActivityDetails) bool {
	if !validActivity(Activity{ActivityID: value.ActivityID, ActivityType: value.ActivityType}, "", "") {
		return false
	}
	if value.Summary != nil && !validDetailLocalTime(value.Summary.StartTimeLocal) {
		return false
	}
	// Keep a detail response bounded; no partial/truncated split data is returned.
	if len(value.SplitSummaries) > 1000 {
		return false
	}
	for _, split := range value.SplitSummaries {
		if !validDetailLocalTime(split.StartTimeLocal) || !validSplitType(split.SplitType) {
			return false
		}
		if (split.MessageIndex != nil && *split.MessageIndex < 0) || (split.NoOfSplits != nil && *split.NoOfSplits < 0) {
			return false
		}
	}
	return true
}

func validDetailLocalTime(value string) bool {
	if value == "" {
		return true
	}
	// Official ISO local timestamp: one to nine fractional second digits are
	// supported locally. No UTC suffix, offset, comma or free text is accepted.
	if len(value) < 21 || len(value) > 29 || value[19] != '.' {
		return false
	}
	for _, ch := range value[20:] {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	_, err := time.Parse("2006-01-02T15:04:05.999999999", value)
	return err == nil
}

func validSplitType(value string) bool {
	switch value {
	case "":
		return true
	case "PACE_PRO_SPLIT", "ASCENT_SPLIT", "DESCENT_SPLIT", "INTERVAL_ACTIVE",
		"INTERVAL_REST", "INTERVAL_WARMUP", "INTERVAL_COOLDOWN", "INTERVAL_RECOVERY",
		"INTERVAL_OTHER", "CLIMB_ACTIVE", "CLIMB_REST", "SURF_ACTIVE",
		"RUN_ACTIVE", "RUN_REST", "WORKOUT_ROUND", "LIVE_EVENT_SPLIT",
		"POWER_GUIDANCE_SPLIT", "RWD_RUN", "RWD_WALK", "CLIMB_PRO_CYCLING_CLIMB",
		"CLIMB_PRO_CYCLING_CLIMB_SECTION", "WINDSURF_ACTIVE", "RWD_STAND", "TRANSITION",
		"SWIM_STRAIGHTNESS", "ROUND_ACTIVE", "ROUND_REST", "SKI_LIFT_SPLIT",
		"SKI_RUN_SPLIT", "OBSTACLE", "CYCLING_GROUP_RIDE", "DIVE",
		"DIVE_SECTION", "SURFACE_TYPE_UNPAVED", "DYNAMIC_APNEA_DIVE", "DYNAMIC_APNEA_STA",
		"DYNAMIC_APNEA_REST", "MARKER_MILE", "MARKER_KILOMETER", "MARKER_HALF_MARATHON",
		"MARKER_MANUAL", "SURFACE_TYPE_PAVED", "TIMING_GATE", "TIMING_RUN",
		"VIRTUAL_ACTIVITY_SECTION", "DOWNHILL_RUN", "DOWNHILL_LIFT", "SKI_RUN_SPLIT_SECTION",
		"PROVISIONAL_END", "TRAIL_DIFFICULTY_SECTION", "SHOT_TIMER_SET", "SHOT_TIMER_SHOT",
		"DYNAMIC_APNEA_BREATHEUP", "DYNAMIC_APNEA_SURFACE", "MARKER_5K", "PACK_WEIGHT",
		"INTERVAL_WALK", "DANCE_ACTIVE", "DANCE_REST":
		return true
	}
	return false
}
