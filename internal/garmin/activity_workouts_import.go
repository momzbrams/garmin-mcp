package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
)

// ActivityWorkoutsImportQuery selects a completed activity-range archive. PageSize
// selects its identity; MaxActivities (1-20) is a per-call budget, not identity.
type ActivityWorkoutsImportQuery struct {
	StartDate     string
	EndDate       string
	PageSize      int
	MaxActivities int
}

func (q ActivityWorkoutsImportQuery) Validate() error {
	return (ActivityRangeImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxPages: q.MaxActivities}).Validate()
}

// ActivityWorkoutRecord associates workouts with the source activity ID.
// Nil Data means 204/null/404; an empty non-nil slice is a successful empty list.
type ActivityWorkoutRecord struct {
	ActivityID int64             `json:"activity_id"`
	Data       []ActivityWorkout `json:"data"`
}

// ActivityWorkoutsImport freezes the source IDs, then atomically commits each
// record with its cursor. Checkpoints have no TTL; one process per cache applies.
type ActivityWorkoutsImport struct {
	StartDate           string                  `json:"start_date"`
	EndDate             string                  `json:"end_date"`
	PageSize            int                     `json:"page_size"`
	SourceIDs           []int64                 `json:"source_ids"`
	ProcessedActivities int                     `json:"processed_activities"`
	Complete            bool                    `json:"complete"`
	Data                []ActivityWorkoutRecord `json:"data"`
}

func (c *Client) ImportActivityWorkoutsHistory(ctx context.Context, q ActivityWorkoutsImportQuery) (ActivityWorkoutsImport, error) {
	state := ActivityWorkoutsImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, SourceIDs: []int64{}, Data: []ActivityWorkoutRecord{}}
	if err := q.Validate(); err != nil {
		return state, err
	}
	select {
	case c.importGate <- struct{}{}:
		defer func() { <-c.importGate }()
	case <-ctx.Done():
		return state, ctx.Err()
	}
	if c.closed {
		return state, ErrClosed
	}
	if c.cache == nil {
		return state, ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return state, err
	}
	key := c.cache.key(cacheRequest{"activity-workouts-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		var restored ActivityWorkoutsImport
		if entry.Missing || json.Unmarshal(entry.Data, &restored) != nil || !validActivityWorkoutsImport(restored, q) {
			return ActivityWorkoutsImport{}, ErrImportState
		}
		state = restored
	} else {
		if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
			return ActivityWorkoutsImport{}, ErrImportState
		}
		ids, err := c.loadActivityImportIDs(ctx, q.StartDate, q.EndDate, q.PageSize)
		if err != nil {
			return state, err
		}
		state.SourceIDs = ids
		state.Complete = len(ids) == 0
		// Freeze a source manifest before any workouts read, including an empty source.
		if err := c.saveActivityWorkoutsImport(ctx, key, state); err != nil {
			return state, err
		}
	}
	for count := 0; count < q.MaxActivities && !state.Complete; count++ {
		id := state.SourceIDs[state.ProcessedActivities]
		workouts, err := c.ActivityWorkouts(ctx, id)
		var httpErr *HTTPError
		absent := errors.Is(err, ErrNoData) || (errors.As(err, &httpErr) && httpErr.StatusCode == 404)
		if err != nil && !absent {
			return state, err
		}
		if absent {
			workouts = nil
		}
		next := state
		next.Data = append(append([]ActivityWorkoutRecord{}, state.Data...), ActivityWorkoutRecord{ActivityID: id, Data: workouts})
		next.ProcessedActivities++
		next.Complete = next.ProcessedActivities == len(next.SourceIDs)
		if err := c.saveActivityWorkoutsImport(ctx, key, next); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func (c *Client) saveActivityWorkoutsImport(ctx context.Context, key string, state ActivityWorkoutsImport) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxResponseBytes {
		return ErrImportLimit
	}
	return c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data})
}

func validActivityWorkoutsImport(state ActivityWorkoutsImport, q ActivityWorkoutsImportQuery) bool {
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || state.PageSize != q.PageSize || state.SourceIDs == nil || len(state.SourceIDs) > maxImportRows || state.Data == nil ||
		state.ProcessedActivities < 0 || state.ProcessedActivities > len(state.SourceIDs) || len(state.Data) != state.ProcessedActivities || state.Complete != (state.ProcessedActivities == len(state.SourceIDs)) {
		return false
	}
	seen := make(map[int64]bool, len(state.SourceIDs))
	for _, id := range state.SourceIDs {
		if id <= 0 || seen[id] {
			return false
		}
		seen[id] = true
	}
	for i, record := range state.Data {
		if record.ActivityID != state.SourceIDs[i] {
			return false
		}
		if !validActivityWorkouts(record.Data) {
			return false
		}
	}
	return true
}
