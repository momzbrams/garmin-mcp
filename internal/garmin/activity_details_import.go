package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
)

var ErrImportSource = errors.New("garmin: a completed matching activity range import is required")

// ActivityDetailsImportQuery selects a completed activity-range archive. PageSize
// selects its identity; MaxActivities (1-20) is a per-call budget, not identity.
type ActivityDetailsImportQuery struct {
	StartDate     string
	EndDate       string
	PageSize      int
	MaxActivities int
}

func (q ActivityDetailsImportQuery) Validate() error {
	return (ActivityRangeImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxPages: q.MaxActivities}).Validate()
}

// ActivityDetailRecord associates a result with its source ID even if Garmin
// omits the ID. Nil Data means a successful absent response (204/null/404).
type ActivityDetailRecord struct {
	ActivityID int64            `json:"activity_id"`
	Data       *ActivityDetails `json:"data"`
}

// ActivityDetailsImport freezes the source IDs, then atomically commits each
// record with its cursor. Checkpoints have no TTL; one process per cache applies.
type ActivityDetailsImport struct {
	StartDate           string                 `json:"start_date"`
	EndDate             string                 `json:"end_date"`
	PageSize            int                    `json:"page_size"`
	SourceIDs           []int64                `json:"source_ids"`
	ProcessedActivities int                    `json:"processed_activities"`
	Complete            bool                   `json:"complete"`
	Data                []ActivityDetailRecord `json:"data"`
}

func (c *Client) ImportActivityDetailsHistory(ctx context.Context, q ActivityDetailsImportQuery) (ActivityDetailsImport, error) {
	state := ActivityDetailsImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, SourceIDs: []int64{}, Data: []ActivityDetailRecord{}}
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
	key := c.cache.key(cacheRequest{"activity-details-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		var restored ActivityDetailsImport
		if entry.Missing || json.Unmarshal(entry.Data, &restored) != nil || !validActivityDetailsImport(restored, q) {
			return ActivityDetailsImport{}, ErrImportState
		}
		state = restored
	} else {
		if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
			return ActivityDetailsImport{}, ErrImportState
		}
		ids, err := c.loadActivityImportIDs(ctx, q.StartDate, q.EndDate, q.PageSize)
		if err != nil {
			return state, err
		}
		state.SourceIDs = ids
		state.Complete = len(ids) == 0
		// Freeze a source manifest before any detail read, including an empty source.
		if err := c.saveActivityDetailsImport(ctx, key, state); err != nil {
			return state, err
		}
	}
	for count := 0; count < q.MaxActivities && !state.Complete; count++ {
		id := state.SourceIDs[state.ProcessedActivities]
		detail, err := c.ActivityDetails(ctx, id)
		var httpErr *HTTPError
		absent := errors.Is(err, ErrNoData) || (errors.As(err, &httpErr) && httpErr.StatusCode == 404)
		if err != nil && !absent {
			return state, err
		}
		if absent {
			detail = nil
		}
		next := state
		next.Data = append(append([]ActivityDetailRecord{}, state.Data...), ActivityDetailRecord{ActivityID: id, Data: detail})
		next.ProcessedActivities++
		next.Complete = next.ProcessedActivities == len(next.SourceIDs)
		if err := c.saveActivityDetailsImport(ctx, key, next); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func (c *Client) saveActivityDetailsImport(ctx context.Context, key string, state ActivityDetailsImport) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxResponseBytes {
		return ErrImportLimit
	}
	return c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data})
}

// Caller holds importGate; source loading never starts or repeats pagination.
func (c *Client) loadActivityImportIDs(ctx context.Context, startDate, endDate string, pageSize int) ([]int64, error) {
	key := c.cache.key(cacheRequest{"activity-range-import-v1:" + strconv.Itoa(pageSize), startDate, endDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return nil, err
	}
	if !found {
		if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrImportState
		}
		return nil, ErrImportSource
	}
	var source ActivityRangeImport
	q := ActivityRangeImportQuery{StartDate: startDate, EndDate: endDate, PageSize: pageSize, MaxPages: 1}
	if entry.Missing || json.Unmarshal(entry.Data, &source) != nil || !validActivityRangeImport(source, q) {
		return nil, ErrImportState
	}
	if !source.Complete {
		return nil, ErrImportSource
	}
	ids := make([]int64, 0, len(source.Activities))
	for _, item := range source.Activities {
		ids = append(ids, *item.ActivityID)
	}
	return ids, nil
}

func validActivityDetailsImport(state ActivityDetailsImport, q ActivityDetailsImportQuery) bool {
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
		if value := record.Data; value != nil && (!validActivityDetails(*value) || (value.ActivityID != nil && *value.ActivityID != record.ActivityID)) {
			return false
		}
	}
	return true
}
