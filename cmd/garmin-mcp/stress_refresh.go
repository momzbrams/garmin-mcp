package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type stressRefresher interface {
	RefreshStressHistory(context.Context, garmin.StressRefreshQuery) (garmin.StressRefresh, error)
}

func runStressRefresh(ctx context.Context, client stressRefresher, q garmin.StressRefreshQuery, out io.Writer) error {
	state, err := client.RefreshStressHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrRefreshRevision):
			return errors.New("stress refresh revision conflicts with progress; resume the current revision with identical bounds; increment only after completion")
		case errors.Is(err, garmin.ErrStressRefreshSource):
			return errors.New("stress refresh requires a completed matching -import-stress archive")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("stress refresh requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("stress refresh reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("stress refresh checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("stress refresh failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Revision      int64 `json:"revision"`
		Count         int   `json:"stress_count"`
		Added         int   `json:"added"`
		Updated       int   `json:"updated"`
		Unchanged     int   `json:"unchanged"`
		ProcessedDays int   `json:"processed_days"`
		Complete      bool  `json:"complete"`
	}{state.Revision, len(state.Data), state.Added, state.Updated, len(state.SeenDates) - state.Added - state.Updated, state.ProcessedDays, state.Complete}) != nil {
		return errors.New("stress refresh progress output failed")
	}
	return nil
}
