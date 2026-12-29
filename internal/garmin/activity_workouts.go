package garmin

import (
	"context"
	"strconv"
)

// ActivityWorkout allowlists structured ActivityWorkoutDTO fields. Workout names,
// creation times, manufacturers, coaching phrases and unknown data are omitted.
type ActivityWorkout struct {
	Index         *int64        `json:"index,omitempty"`
	Sport         string        `json:"sport,omitempty"`
	MultisportSet *int64        `json:"multisportSet,omitempty"`
	Steps         []WorkoutStep `json:"steps,omitempty"`
}

// WorkoutStep retains machine identifiers and numeric WorkoutStepDTO values.
// End conditions, targets and repeats remain encoded as supplied by Garmin;
// values must be interpreted with durationType and targetType, never as generic
// durations or heart-rate/power measurements. User names and notes are excluded.
type WorkoutStep struct {
	StepIndex           *int64   `json:"stepIndex,omitempty"`
	Intensity           string   `json:"intensity,omitempty"`
	DurationType        string   `json:"durationType,omitempty"`
	DurationValue       *float64 `json:"durationValue,omitempty"`
	TargetType          string   `json:"targetType,omitempty"`
	TargetValue         *float64 `json:"targetValue,omitempty"`
	TargetValueLow      *float64 `json:"targetValueLow,omitempty"`
	TargetValueHigh     *float64 `json:"targetValueHigh,omitempty"`
	EquipmentType       string   `json:"equipmentType,omitempty"`
	ExerciseCategory    string   `json:"exerciseCategory,omitempty"`
	ExerciseName        string   `json:"exerciseName,omitempty"`
	ExerciseWeightValue *float64 `json:"exerciseWeightValue,omitempty"`
	WeightDisplayUnit   string   `json:"weightDisplayUnit,omitempty"`
}

func (c *Client) ActivityWorkouts(ctx context.Context, id int64) ([]ActivityWorkout, error) {
	if err := ValidateActivityID(id); err != nil {
		return nil, err
	}
	key := strconv.FormatInt(id, 10)
	return readHealth[[]ActivityWorkout](ctx, c, cacheRequest{"activity-workouts:" + key, "", ""},
		"/activity-service/activity/"+key+"/workouts", nil)
}

func validActivityWorkouts(items []ActivityWorkout) bool {
	// Local response bounds; reject oversized arrays rather than truncate them.
	if len(items) > 100 {
		return false
	}
	totalSteps := 0
	validIndex := func(index *int64) bool { return index == nil || *index >= 0 && *index <= 2147483647 }
	for _, item := range items {
		if !validIndex(item.Index) || !validWorkoutCode(item.Sport) {
			return false
		}
		if item.MultisportSet != nil && (*item.MultisportSet < 0 || *item.MultisportSet > 255) {
			return false
		}
		totalSteps += len(item.Steps)
		if totalSteps > 1000 {
			return false
		}
		for _, step := range item.Steps {
			if !validIndex(step.StepIndex) {
				return false
			}
			for _, code := range []string{step.Intensity, step.DurationType, step.TargetType, step.EquipmentType, step.ExerciseCategory, step.ExerciseName, step.WeightDisplayUnit} {
				if !validWorkoutCode(code) {
					return false
				}
			}
		}
	}
	return true
}

func validWorkoutCode(value string) bool {
	if len(value) > 64 {
		return false
	}
	for i, ch := range value {
		if (ch < 'A' || ch > 'Z') && (i == 0 || (ch < '0' || ch > '9') && ch != '_') {
			return false
		}
	}
	return true
}
