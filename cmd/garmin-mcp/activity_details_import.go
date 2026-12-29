package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type activityDetailsImporter interface {
	ImportActivityDetailsHistory(context.Context, garmin.ActivityDetailsImportQuery) (garmin.ActivityDetailsImport, error)
}

func runActivityDetailsImport(ctx context.Context, client activityDetailsImporter, q garmin.ActivityDetailsImportQuery, out io.Writer) error {
	state, err := client.ImportActivityDetailsHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrImportSource):
			return errors.New("activity details import requires a completed matching -import-activity-range archive; finish it first with the same dates and page size")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("activity details import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("activity details import reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("activity details import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("activity details import failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	missing := 0
	for _, record := range state.Data {
		if record.Data == nil {
			missing++
		}
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Count     int  `json:"detail_count"`
		Missing   int  `json:"missing_count"`
		Processed int  `json:"processed_activities"`
		Total     int  `json:"total_activities"`
		Complete  bool `json:"complete"`
	}{len(state.Data) - missing, missing, state.ProcessedActivities, len(state.SourceIDs), state.Complete}) != nil {
		return errors.New("activity details import progress output failed")
	}
	return nil
}
