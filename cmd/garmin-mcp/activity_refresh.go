package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type activityRefresher interface {
	RefreshActivityHistory(context.Context, garmin.ActivityRefreshQuery) (garmin.ActivityRefresh, error)
}

func runActivityRefresh(ctx context.Context, client activityRefresher, q garmin.ActivityRefreshQuery, out io.Writer) error {
	state, err := client.RefreshActivityHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrRefreshRevision):
			return errors.New("activity refresh revision conflicts with progress; resume the current revision with identical bounds; increment only after completion")
		case errors.Is(err, garmin.ErrImportSource):
			return errors.New("activity refresh requires a completed matching -import-activity-range archive")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("activity refresh requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("activity refresh reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("activity refresh checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("activity refresh failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Revision  int64 `json:"revision"`
		Count     int   `json:"activity_count"`
		Added     int   `json:"added"`
		Updated   int   `json:"updated"`
		Unchanged int   `json:"unchanged"`
		NextStart int   `json:"next_start"`
		Complete  bool  `json:"complete"`
	}{state.Revision, len(state.Activities), state.Added, state.Updated, len(state.SeenIDs) - state.Added - state.Updated, state.NextStart, state.Complete}) != nil {
		return errors.New("activity refresh progress output failed")
	}
	return nil
}
