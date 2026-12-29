package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type activityRangeImporter interface {
	ImportActivityRangeHistory(context.Context, garmin.ActivityRangeImportQuery) (garmin.ActivityRangeImport, error)
}

func runActivityRangeImport(ctx context.Context, client activityRangeImporter, q garmin.ActivityRangeImportQuery, out io.Writer) error {
	state, err := client.ImportActivityRangeHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("activity range import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("activity range import reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("activity range import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("activity range import failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Count         int  `json:"activity_count"`
		ProcessedDays int  `json:"processed_days"`
		NextStart     int  `json:"next_start"`
		RawRows       int  `json:"raw_rows"`
		Complete      bool `json:"complete"`
	}{len(state.Activities), state.ProcessedDays, state.NextStart, state.RawRows, state.Complete}) != nil {
		return errors.New("activity range import progress output failed")
	}
	return nil
}
