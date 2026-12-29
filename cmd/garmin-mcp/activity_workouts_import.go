package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type activityWorkoutsImporter interface {
	ImportActivityWorkoutsHistory(context.Context, garmin.ActivityWorkoutsImportQuery) (garmin.ActivityWorkoutsImport, error)
}

func runActivityWorkoutsImport(ctx context.Context, client activityWorkoutsImporter, q garmin.ActivityWorkoutsImportQuery, out io.Writer) error {
	state, err := client.ImportActivityWorkoutsHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrImportSource):
			return errors.New("activity workouts import requires a completed matching -import-activity-range archive; finish it first with the same dates and page size")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("activity workouts import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("activity workouts import reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("activity workouts import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("activity workouts import failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	missing, empty, workouts := 0, 0, 0
	for _, record := range state.Data {
		if record.Data == nil {
			missing++
		} else if len(record.Data) == 0 {
			empty++
		}
		workouts += len(record.Data)
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Count     int  `json:"workout_count"`
		Empty     int  `json:"empty_count"`
		Missing   int  `json:"missing_count"`
		Processed int  `json:"processed_activities"`
		Total     int  `json:"total_activities"`
		Complete  bool `json:"complete"`
	}{workouts, empty, missing, state.ProcessedActivities, len(state.SourceIDs), state.Complete}) != nil {
		return errors.New("activity workouts import progress output failed")
	}
	return nil
}
