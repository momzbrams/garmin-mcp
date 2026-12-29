package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type activityWorkoutsRefresher interface {
	RefreshActivityWorkoutsHistory(context.Context, garmin.ActivityWorkoutsRefreshQuery) (garmin.ActivityWorkoutsRefresh, error)
}

func runActivityWorkoutsRefresh(ctx context.Context, client activityWorkoutsRefresher, q garmin.ActivityWorkoutsRefreshQuery, out io.Writer) error {
	state, err := client.RefreshActivityWorkoutsHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrRefreshRevision):
			return errors.New("activity workouts refresh revision conflicts with progress; resume with identical IDs in the same order; increment only after completion")
		case errors.Is(err, garmin.ErrActivityWorkoutsRefreshSource):
			return errors.New("activity workouts refresh requires a completed matching -import-activity-workouts archive; finish it first with the same source dates and page size")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("activity workouts refresh requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("activity workouts refresh reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("activity workouts refresh checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("activity workouts refresh failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	workoutCount, emptyCount := 0, 0
	for _, record := range state.Data {
		workoutCount += len(record.Data)
		if record.Data != nil && len(record.Data) == 0 {
			emptyCount++
		}
	}
	// Only operational counts are printed, never IDs or health measurements.
	if json.NewEncoder(out).Encode(struct {
		Revision  int64 `json:"revision"`
		Count     int   `json:"workout_count"`
		Empty     int   `json:"empty_count"`
		Added     int   `json:"added"`
		Updated   int   `json:"updated"`
		Unchanged int   `json:"unchanged"`
		Missing   int   `json:"missing_count"`
		Processed int   `json:"processed_activities"`
		Total     int   `json:"total_activities"`
		Complete  bool  `json:"complete"`
	}{state.Revision, workoutCount, emptyCount, state.Added, state.Updated, state.ProcessedActivities - state.Added - state.Updated - state.Missing, state.Missing, state.ProcessedActivities, len(state.RefreshIDs), state.Complete}) != nil {
		return errors.New("activity workouts refresh progress output failed")
	}
	return nil
}
