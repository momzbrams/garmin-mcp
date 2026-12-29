package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
)

var ErrRefreshRevision = errors.New("garmin: refresh revision or bounds conflict with committed progress")

// ActivityRefreshQuery selects an original completed activity-range archive and
// a targeted refresh of at most 366 dates. Revision starts at 1; resume it with
// identical bounds, then increment by one only after completion.
type ActivityRefreshQuery struct {
	StartDate        string
	EndDate          string
	RefreshStartDate string
	RefreshEndDate   string
	Revision         int64
	PageSize         int
	MaxPages         int
}

func (q ActivityRefreshQuery) Validate() error {
	if err := (ActivityRangeImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxPages: q.MaxPages}).Validate(); err != nil {
		return err
	}
	if err := validateRange(q.RefreshStartDate, q.RefreshEndDate, 366); err != nil {
		return err
	}
	if q.RefreshStartDate < q.StartDate {
		return ErrInvalidRange
	}
	if err := validateRange(q.StartDate, q.RefreshEndDate, MaxActivityRangeImportDays); err != nil {
		return err
	}
	if q.Revision < 1 {
		return ErrInvalidPagination
	}
	return nil
}

// ActivityRefresh is a separate rolling catalog, never an in-place modification
// of a historical archive. Missing IDs in a page do not prove deletion.
type ActivityRefresh struct {
	StartDate        string     `json:"start_date"`
	EndDate          string     `json:"end_date"`
	CoverageEndDate  string     `json:"coverage_end_date"`
	PageSize         int        `json:"page_size"`
	Revision         int64      `json:"revision"`
	RefreshStartDate string     `json:"refresh_start_date"`
	RefreshEndDate   string     `json:"refresh_end_date"`
	NextStart        int        `json:"next_start"`
	LastPageSize     int        `json:"last_page_size"`
	SeenIDs          []int64    `json:"seen_ids"`
	Added            int        `json:"added"`
	Updated          int        `json:"updated"`
	Complete         bool       `json:"complete"`
	Activities       []Activity `json:"activities"`
}

func (c *Client) RefreshActivityHistory(ctx context.Context, q ActivityRefreshQuery) (ActivityRefresh, error) {
	state := ActivityRefresh{}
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
	key := c.cache.key(cacheRequest{"activity-refresh-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		if entry.Missing || json.Unmarshal(entry.Data, &state) != nil || !validActivityRefresh(state, q) {
			return ActivityRefresh{}, ErrImportState
		}
		if q.Revision == state.Revision {
			if q.RefreshStartDate != state.RefreshStartDate || q.RefreshEndDate != state.RefreshEndDate {
				return state, ErrRefreshRevision
			}
		} else {
			if !state.Complete || q.Revision-1 != state.Revision {
				return state, ErrRefreshRevision
			}
			previous := state
			state = startActivityRefresh(state, q)
			if err := c.saveActivityRefresh(ctx, key, state); err != nil {
				return previous, err
			}
		}
	} else {
		if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
			return state, ErrImportState
		}
		if q.Revision != 1 {
			return state, ErrRefreshRevision
		}
		sourceKey := c.cache.key(cacheRequest{"activity-range-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
		sourceEntry, exists, err := c.cache.load(ctx, sourceKey)
		if err != nil {
			return state, err
		}
		if !exists {
			if _, err := c.cache.root.Lstat(sourceKey + ".json"); !errors.Is(err, os.ErrNotExist) {
				return state, ErrImportState
			}
			return state, ErrImportSource
		}
		var source ActivityRangeImport
		sourceQuery := ActivityRangeImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxPages: 1}
		if sourceEntry.Missing || json.Unmarshal(sourceEntry.Data, &source) != nil || !validActivityRangeImport(source, sourceQuery) {
			return state, ErrImportState
		}
		if !source.Complete {
			return state, ErrImportSource
		}
		state = startActivityRefresh(ActivityRefresh{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, CoverageEndDate: q.EndDate, Activities: source.Activities}, q)
		if err := c.saveActivityRefresh(ctx, key, state); err != nil {
			return ActivityRefresh{}, err
		}
	}
	positions := make(map[int64]int, len(state.Activities))
	for i, item := range state.Activities {
		positions[*item.ActivityID] = i
	}
	seen := make(map[int64]bool, len(state.SeenIDs))
	for _, id := range state.SeenIDs {
		seen[id] = true
	}
	for page := 0; page < q.MaxPages && !state.Complete; page++ {
		search := ActivitySearch{StartDate: q.RefreshStartDate, EndDate: q.RefreshEndDate, Start: state.NextStart, Limit: q.PageSize}
		query := activitySearchValues(search)
		// New revisions use a distinct page-cache namespace, guaranteeing fresh first
		// reads even when ordinary historical search pages are still within their TTL.
		dataset := "activity-refresh-page-v1:" + key + ":" + strconv.FormatInt(q.Revision, 10) + ":" + query.Encode()
		items, err := readHealth[[]Activity](ctx, c, cacheRequest{dataset, search.StartDate, search.EndDate}, "/activitylist-service/activities/search/activities", query, func(items []Activity) bool { return len(items) <= search.Limit })
		if errors.Is(err, ErrNoData) {
			items, err = nil, nil
		}
		if err != nil {
			return state, err
		}
		next := state
		next.Activities = append([]Activity{}, state.Activities...)
		next.SeenIDs = append([]int64{}, state.SeenIDs...)
		for _, item := range items {
			if item.ActivityID == nil {
				return state, ErrInvalidResponse
			}
			id := *item.ActivityID
			if seen[id] {
				continue
			} // First occurrence in this revision wins across pages.
			if pos, exists := positions[id]; exists {
				if !reflect.DeepEqual(next.Activities[pos], item) {
					next.Activities[pos] = item
					next.Updated++
				}
			} else {
				positions[id] = len(next.Activities)
				next.Activities = append(next.Activities, item)
				next.Added++
			}
			next.SeenIDs = append(next.SeenIDs, id)
			seen[id] = true
		}
		next.NextStart += len(items)
		next.LastPageSize = len(items)
		next.Complete = len(items) == 0
		if next.NextStart > maxImportRows || len(next.Activities) > maxImportRows {
			return state, ErrImportLimit
		}
		if err := c.saveActivityRefresh(ctx, key, next); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func startActivityRefresh(state ActivityRefresh, q ActivityRefreshQuery) ActivityRefresh {
	state.Revision = q.Revision
	state.RefreshStartDate = q.RefreshStartDate
	state.RefreshEndDate = q.RefreshEndDate
	state.CoverageEndDate = max(state.CoverageEndDate, q.RefreshEndDate)
	state.LastPageSize = -1
	state.NextStart = 0
	state.Added = 0
	state.Updated = 0
	state.SeenIDs = []int64{}
	state.Complete = false
	return state
}
func (c *Client) saveActivityRefresh(ctx context.Context, key string, state ActivityRefresh) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxResponseBytes {
		return ErrImportLimit
	}
	return c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data})
}
func validActivityRefresh(state ActivityRefresh, q ActivityRefreshQuery) bool {
	own := ActivityRefreshQuery{StartDate: state.StartDate, EndDate: state.EndDate, RefreshStartDate: state.RefreshStartDate, RefreshEndDate: state.RefreshEndDate, Revision: state.Revision, PageSize: state.PageSize, MaxPages: 1}
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || state.PageSize != q.PageSize || own.Validate() != nil ||
		validateRange(state.StartDate, state.CoverageEndDate, MaxActivityRangeImportDays) != nil || state.CoverageEndDate < state.EndDate || state.CoverageEndDate < state.RefreshEndDate ||
		state.LastPageSize < -1 || state.LastPageSize > state.PageSize || state.Complete != (state.LastPageSize == 0) ||
		(state.LastPageSize == -1 && state.NextStart != 0) || state.LastPageSize > state.NextStart || state.Activities == nil || len(state.Activities) > maxImportRows || state.SeenIDs == nil || state.NextStart < 0 || state.NextStart > maxImportRows || len(state.SeenIDs) > state.NextStart ||
		(state.NextStart == 0) != (len(state.SeenIDs) == 0) || state.Added < 0 || state.Updated < 0 || state.Added > len(state.SeenIDs) || state.Updated > len(state.SeenIDs)-state.Added || state.Added > len(state.Activities) {
		return false
	}
	ids := make(map[int64]Activity, len(state.Activities))
	for _, item := range state.Activities {
		if item.ActivityID == nil || !validActivity(item, state.StartDate, state.CoverageEndDate) {
			return false
		}
		id := *item.ActivityID
		if _, exists := ids[id]; exists {
			return false
		}
		ids[id] = item
	}
	seen := make(map[int64]bool, len(state.SeenIDs))
	for _, id := range state.SeenIDs {
		item, exists := ids[id]
		if id <= 0 || !exists || seen[id] || !validActivity(item, state.RefreshStartDate, state.RefreshEndDate) {
			return false
		}
		seen[id] = true
	}
	return true
}
