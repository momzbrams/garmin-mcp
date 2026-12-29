package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type heartRateRefresher interface {
	RefreshHeartRateHistory(context.Context, garmin.HeartRateRefreshQuery) (garmin.HeartRateRefresh, error)
}

func runHeartRateRefresh(ctx context.Context, client heartRateRefresher, q garmin.HeartRateRefreshQuery, out io.Writer) error {
	state, err := client.RefreshHeartRateHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrRefreshRevision):
			return errors.New("heart rate refresh revision conflicts with progress; resume the current revision with identical bounds; increment only after completion")
		case errors.Is(err, garmin.ErrHeartRateRefreshSource):
			return errors.New("heart rate refresh requires a completed matching -import-heart-rate archive")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("heart rate refresh requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("heart rate refresh reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("heart rate refresh checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("heart rate refresh failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Revision      int64 `json:"revision"`
		Count         int   `json:"heart_rate_count"`
		Added         int   `json:"added"`
		Updated       int   `json:"updated"`
		Unchanged     int   `json:"unchanged"`
		ProcessedDays int   `json:"processed_days"`
		Complete      bool  `json:"complete"`
	}{state.Revision, len(state.Data), state.Added, state.Updated, len(state.SeenDates) - state.Added - state.Updated, state.ProcessedDays, state.Complete}) != nil {
		return errors.New("heart rate refresh progress output failed")
	}
	return nil
}
