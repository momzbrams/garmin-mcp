package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sort"
	"strconv"
)

var ErrActivityDetailsRefreshSource = errors.New("garmin: a completed matching activity details import is required")

// ActivityDetailsRefreshQuery selects an immutable source archive and explicit
// activity IDs. Their order is frozen within a revision; budgets may change.
type ActivityDetailsRefreshQuery struct {
	StartDate     string
	EndDate       string
	PageSize      int
	RefreshIDs    []int64
	Revision      int64
	MaxActivities int
}

func (q ActivityDetailsRefreshQuery) Validate() error {
	if err := (ActivityDetailsImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxActivities: q.MaxActivities}).Validate(); err != nil {
		return err
	}
	if q.Revision < 1 || len(q.RefreshIDs) == 0 || len(q.RefreshIDs) > maxImportRows {
		return ErrInvalidPagination
	}
	seen := make(map[int64]bool, len(q.RefreshIDs))
	for _, id := range q.RefreshIDs {
		if ValidateActivityID(id) != nil || seen[id] {
			return ErrInvalidActivityID
		}
		seen[id] = true
	}
	return nil
}

// ActivityDetailsRefresh holds a rolling catalog sorted by ID. Missing responses
// retain previous records; missing new IDs are counted without inventing records.
type ActivityDetailsRefresh struct {
	StartDate           string                 `json:"start_date"`
	EndDate             string                 `json:"end_date"`
	PageSize            int                    `json:"page_size"`
	Revision            int64                  `json:"revision"`
	RefreshIDs          []int64                `json:"refresh_ids"`
	ProcessedActivities int                    `json:"processed_activities"`
	Added               int                    `json:"added"`
	Updated             int                    `json:"updated"`
	Missing             int                    `json:"missing"`
	Complete            bool                   `json:"complete"`
	Data                []ActivityDetailRecord `json:"data"`
}

func (c *Client) RefreshActivityDetailsHistory(ctx context.Context, q ActivityDetailsRefreshQuery) (ActivityDetailsRefresh, error) {
	state := ActivityDetailsRefresh{}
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
	key := c.cache.key(cacheRequest{"activity-details-refresh-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		if entry.Missing || json.Unmarshal(entry.Data, &state) != nil || !validActivityDetailsRefresh(state, q) {
			return ActivityDetailsRefresh{}, ErrImportState
		}
		if q.Revision == state.Revision {
			if !reflect.DeepEqual(q.RefreshIDs, state.RefreshIDs) {
				return state, ErrRefreshRevision
			}
		} else {
			if !state.Complete || q.Revision-1 != state.Revision {
				return state, ErrRefreshRevision
			}
			next := startActivityDetailsRefresh(state, q)
			if err := c.saveActivityDetailsRefresh(ctx, key, next); err != nil {
				return state, err
			}
			state = next
		}
	} else {
		if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
			return state, ErrImportState
		}
		if q.Revision != 1 {
			return state, ErrRefreshRevision
		}
		sourceKey := c.cache.key(cacheRequest{"activity-details-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
		sourceEntry, exists, err := c.cache.load(ctx, sourceKey)
		if err != nil {
			return state, err
		}
		if !exists {
			if _, err := c.cache.root.Lstat(sourceKey + ".json"); !errors.Is(err, os.ErrNotExist) {
				return state, ErrImportState
			}
			return state, ErrActivityDetailsRefreshSource
		}
		var source ActivityDetailsImport
		sourceQuery := ActivityDetailsImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxActivities: 1}
		if sourceEntry.Missing || json.Unmarshal(sourceEntry.Data, &source) != nil || !validActivityDetailsImport(source, sourceQuery) {
			return state, ErrImportState
		}
		if !source.Complete {
			return state, ErrActivityDetailsRefreshSource
		}
		state = startActivityDetailsRefresh(ActivityDetailsRefresh{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, Data: source.Data}, q)
		sort.Slice(state.Data, func(i, j int) bool { return state.Data[i].ActivityID < state.Data[j].ActivityID })
		if err := c.saveActivityDetailsRefresh(ctx, key, state); err != nil {
			return ActivityDetailsRefresh{}, err
		}
	}
	for count := 0; count < q.MaxActivities && !state.Complete; count++ {
		id := state.RefreshIDs[state.ProcessedActivities]
		idString := strconv.FormatInt(id, 10)
		// Fresh reads per revision; successful uncommitted reads can be replayed.
		dataset := "activity-details-refresh-item-v1:" + key + ":" + strconv.FormatInt(q.Revision, 10) + ":" + idString
		detail, err := readHealth[ActivityDetails](ctx, c, cacheRequest{dataset, "", ""}, "/activity-service/activity/"+idString, nil,
			func(value ActivityDetails) bool { return value.ActivityID == nil || *value.ActivityID == id })
		var httpErr *HTTPError
		absent := errors.Is(err, ErrNoData) || (errors.As(err, &httpErr) && httpErr.StatusCode == 404)
		if err != nil && !absent {
			return state, err
		}
		next := state
		next.Data = append([]ActivityDetailRecord{}, state.Data...)
		if absent {
			next.Missing++
		} else {
			pos := sort.Search(len(next.Data), func(i int) bool { return next.Data[i].ActivityID >= id })
			if pos < len(next.Data) && next.Data[pos].ActivityID == id {
				if !reflect.DeepEqual(next.Data[pos].Data, &detail) {
					next.Data[pos].Data = &detail
					next.Updated++
				}
			} else {
				next.Data = append(next.Data, ActivityDetailRecord{ActivityID: id, Data: &detail})
				sort.Slice(next.Data, func(i, j int) bool { return next.Data[i].ActivityID < next.Data[j].ActivityID })
				next.Added++
			}
		}
		next.ProcessedActivities++
		next.Complete = next.ProcessedActivities == len(next.RefreshIDs)
		if len(next.Data) > maxImportRows {
			return state, ErrImportLimit
		}
		if err := c.saveActivityDetailsRefresh(ctx, key, next); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func startActivityDetailsRefresh(state ActivityDetailsRefresh, q ActivityDetailsRefreshQuery) ActivityDetailsRefresh {
	state.Revision = q.Revision
	state.RefreshIDs = append([]int64{}, q.RefreshIDs...)
	state.ProcessedActivities = 0
	state.Added, state.Updated, state.Missing = 0, 0, 0
	state.Complete = false
	return state
}

func (c *Client) saveActivityDetailsRefresh(ctx context.Context, key string, state ActivityDetailsRefresh) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxResponseBytes {
		return ErrImportLimit
	}
	return c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data})
}

func validActivityDetailsRefresh(state ActivityDetailsRefresh, q ActivityDetailsRefreshQuery) bool {
	own := ActivityDetailsRefreshQuery{StartDate: state.StartDate, EndDate: state.EndDate, PageSize: state.PageSize, RefreshIDs: state.RefreshIDs, Revision: state.Revision, MaxActivities: 1}
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || state.PageSize != q.PageSize || own.Validate() != nil || state.Data == nil || len(state.Data) > maxImportRows ||
		state.ProcessedActivities < 0 || state.ProcessedActivities > len(state.RefreshIDs) || state.Complete != (state.ProcessedActivities == len(state.RefreshIDs)) ||
		state.Added < 0 || state.Updated < 0 || state.Missing < 0 || state.Added > state.ProcessedActivities || state.Updated > state.ProcessedActivities-state.Added || state.Missing > state.ProcessedActivities-state.Added-state.Updated {
		return false
	}
	present := make(map[int64]bool, len(state.Data))
	last := int64(0)
	for _, record := range state.Data {
		if record.ActivityID <= last {
			return false
		}
		if value := record.Data; value != nil && (!validActivityDetails(*value) || (value.ActivityID != nil && *value.ActivityID != record.ActivityID)) {
			return false
		}
		present[record.ActivityID] = record.Data != nil
		last = record.ActivityID
	}
	// Every successful read must leave a non-missing record in the catalog.
	successful := 0
	for _, id := range state.RefreshIDs[:state.ProcessedActivities] {
		if present[id] {
			successful++
		}
	}
	return successful >= state.ProcessedActivities-state.Missing
}
