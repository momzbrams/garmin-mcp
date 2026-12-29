package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type vo2MaxImporter interface {
	ImportVO2MaxHistory(context.Context, garmin.VO2MaxImportQuery) (garmin.VO2MaxImport, error)
}

func runVO2MaxImport(ctx context.Context, client vo2MaxImporter, q garmin.VO2MaxImportQuery, out io.Writer) error {
	state, err := client.ImportVO2MaxHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("VO2 max import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("VO2 max import reached a local storage limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("VO2 max import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		default:
			return errors.New("VO2 max import failed; committed progress is preserved; verify private cache and retry the same arguments")
		}
	}
	if json.NewEncoder(out).Encode(struct {
		Count         int  `json:"vo2_max_count"`
		ProcessedDays int  `json:"processed_days"`
		Complete      bool `json:"complete"`
	}{len(state.Data), state.ProcessedDays, state.Complete}) != nil {
		return errors.New("VO2 max import progress output failed")
	}
	return nil
}
