package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type stressImporter interface {
	ImportStressHistory(context.Context, garmin.StressImportQuery) (garmin.StressImport, error)
}

func runStressImport(ctx context.Context, client stressImporter, q garmin.StressImportQuery, out io.Writer) error {
	state, err := client.ImportStressHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("stress import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("stress import reached a local storage limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("stress import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		default:
			return errors.New("stress import failed; committed progress is preserved; verify private cache and retry the same arguments")
		}
	}
	if json.NewEncoder(out).Encode(struct {
		Count         int  `json:"stress_count"`
		ProcessedDays int  `json:"processed_days"`
		Complete      bool `json:"complete"`
	}{len(state.Data), state.ProcessedDays, state.Complete}) != nil {
		return errors.New("stress import progress output failed")
	}
	return nil
}
