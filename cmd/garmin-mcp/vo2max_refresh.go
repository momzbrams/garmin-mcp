package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type vo2MaxRefresher interface {
	RefreshVO2MaxHistory(context.Context, garmin.VO2MaxRefreshQuery) (garmin.VO2MaxRefresh, error)
}

func runVO2MaxRefresh(ctx context.Context, client vo2MaxRefresher, q garmin.VO2MaxRefreshQuery, out io.Writer) error {
	state, err := client.RefreshVO2MaxHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrRefreshRevision):
			return errors.New("VO2 max refresh revision conflicts with progress; resume the current revision with identical bounds; increment only after completion")
		case errors.Is(err, garmin.ErrVO2MaxRefreshSource):
			return errors.New("VO2 max refresh requires a completed matching -import-vo2-max archive")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("VO2 max refresh requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("VO2 max refresh reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("VO2 max refresh checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("VO2 max refresh failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Revision      int64 `json:"revision"`
		Count         int   `json:"vo2_max_count"`
		Added         int   `json:"added"`
		Updated       int   `json:"updated"`
		Unchanged     int   `json:"unchanged"`
		ProcessedDays int   `json:"processed_days"`
		Complete      bool  `json:"complete"`
	}{state.Revision, len(state.Data), state.Added, state.Updated, len(state.SeenMeasurements) - state.Added - state.Updated, state.ProcessedDays, state.Complete}) != nil {
		return errors.New("VO2 max refresh progress output failed")
	}
	return nil
}
