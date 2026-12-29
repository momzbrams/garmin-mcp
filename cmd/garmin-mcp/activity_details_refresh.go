package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type activityDetailsRefresher interface {
	RefreshActivityDetailsHistory(context.Context, garmin.ActivityDetailsRefreshQuery) (garmin.ActivityDetailsRefresh, error)
}

func runActivityDetailsRefresh(ctx context.Context, client activityDetailsRefresher, q garmin.ActivityDetailsRefreshQuery, out io.Writer) error {
	state, err := client.RefreshActivityDetailsHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrRefreshRevision):
			return errors.New("activity details refresh revision conflicts with progress; resume with identical IDs in the same order; increment only after completion")
		case errors.Is(err, garmin.ErrActivityDetailsRefreshSource):
			return errors.New("activity details refresh requires a completed matching -import-activity-details archive; finish it first with the same source dates and page size")
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("activity details refresh requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("activity details refresh reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("activity details refresh checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("activity details refresh failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	available := 0
	for _, record := range state.Data {
		if record.Data != nil {
			available++
		}
	}
	// Only operational counts are printed, never IDs or health measurements.
	if json.NewEncoder(out).Encode(struct {
		Revision  int64 `json:"revision"`
		Count     int   `json:"detail_count"`
		Added     int   `json:"added"`
		Updated   int   `json:"updated"`
		Unchanged int   `json:"unchanged"`
		Missing   int   `json:"missing_count"`
		Processed int   `json:"processed_activities"`
		Total     int   `json:"total_activities"`
		Complete  bool  `json:"complete"`
	}{state.Revision, available, state.Added, state.Updated, state.ProcessedActivities - state.Added - state.Updated - state.Missing, state.Missing, state.ProcessedActivities, len(state.RefreshIDs), state.Complete}) != nil {
		return errors.New("activity details refresh progress output failed")
	}
	return nil
}

func parseActivityRefreshIDs(value string) ([]int64, error) {
	if len(value) == 0 || len(value) > 20*10000 {
		return nil, garmin.ErrInvalidActivityID
	}
	parts := strings.Split(value, ",")
	if len(parts) > 10000 {
		return nil, garmin.ErrInvalidActivityID
	}
	ids := make([]int64, 0, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != part {
			return nil, garmin.ErrInvalidActivityID
		}
		ids = append(ids, id)
	}
	return ids, nil
}
