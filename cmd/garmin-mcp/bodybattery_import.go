package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type bodyBatteryImporter interface {
	ImportBodyBatteryHistory(context.Context, garmin.BodyBatteryImportQuery) (garmin.BodyBatteryImport, error)
}

func runBodyBatteryImport(ctx context.Context, client bodyBatteryImporter, q garmin.BodyBatteryImportQuery, out io.Writer) error {
	state, err := client.ImportBodyBatteryHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("Body Battery import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("Body Battery import reached a local storage limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("Body Battery import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		default:
			return errors.New("Body Battery import failed; committed progress is preserved; verify private cache and retry the same arguments")
		}
	}
	if json.NewEncoder(out).Encode(struct {
		Count         int  `json:"body_battery_count"`
		ProcessedDays int  `json:"processed_days"`
		Complete      bool `json:"complete"`
	}{len(state.Data), state.ProcessedDays, state.Complete}) != nil {
		return errors.New("Body Battery import progress output failed")
	}
	return nil
}
