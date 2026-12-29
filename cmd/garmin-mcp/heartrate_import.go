package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type heartRateImporter interface {
	ImportHeartRateHistory(context.Context, garmin.HeartRateImportQuery) (garmin.HeartRateImport, error)
}

func runHeartRateImport(ctx context.Context, client heartRateImporter, q garmin.HeartRateImportQuery, out io.Writer) error {
	state, err := client.ImportHeartRateHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("heart rate import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("heart rate import reached a local storage limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("heart rate import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		default:
			return errors.New("heart rate import failed; committed progress is preserved; verify private cache and retry the same arguments")
		}
	}
	if json.NewEncoder(out).Encode(struct {
		Count         int  `json:"heart_rate_count"`
		ProcessedDays int  `json:"processed_days"`
		Complete      bool `json:"complete"`
	}{len(state.Data), state.ProcessedDays, state.Complete}) != nil {
		return errors.New("heart rate import progress output failed")
	}
	return nil
}
