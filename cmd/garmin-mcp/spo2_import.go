package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type spo2Importer interface {
	ImportSpO2History(context.Context, garmin.SpO2ImportQuery) (garmin.SpO2Import, error)
}

func runSpO2Import(ctx context.Context, client spo2Importer, q garmin.SpO2ImportQuery, out io.Writer) error {
	state, err := client.ImportSpO2History(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("SpO2 import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("SpO2 import reached a local storage limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("SpO2 import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		default:
			return errors.New("SpO2 import failed; committed progress is preserved; verify private cache and retry the same arguments")
		}
	}
	if json.NewEncoder(out).Encode(struct {
		Count         int  `json:"spo2_count"`
		ProcessedDays int  `json:"processed_days"`
		Complete      bool `json:"complete"`
	}{len(state.Data), state.ProcessedDays, state.Complete}) != nil {
		return errors.New("SpO2 import progress output failed")
	}
	return nil
}
