package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type weightRefresher interface {
	RefreshWeightHistory(context.Context, garmin.WeightRefreshQuery) (garmin.WeightRefresh, error)
}

func runWeightRefresh(ctx context.Context, client weightRefresher, q garmin.WeightRefreshQuery, out io.Writer) error {
	state, err := client.RefreshWeightHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrRefreshRevision):
			return errors.New("weight refresh revision conflicts with progress; resume the current revision with identical bounds; increment only after completion")
		case errors.Is(err, garmin.ErrWeightRefreshSource):
			return errors.New("weight refresh requires a completed matching -import-weight archive")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("weight refresh requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("weight refresh reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("weight refresh checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("weight refresh failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Revision      int64 `json:"revision"`
		Count         int   `json:"weight_count"`
		Added         int   `json:"added"`
		Updated       int   `json:"updated"`
		Unchanged     int   `json:"unchanged"`
		ProcessedDays int   `json:"processed_days"`
		Complete      bool  `json:"complete"`
	}{state.Revision, len(state.Data), state.Added, state.Updated, len(state.SeenDates) - state.Added - state.Updated, state.ProcessedDays, state.Complete}) != nil {
		return errors.New("weight refresh progress output failed")
	}
	return nil
}
