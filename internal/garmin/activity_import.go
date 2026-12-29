package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
)

var (
	ErrImportState = errors.New("garmin: historical import checkpoint is invalid; restore it or use a new private cache")
	ErrImportLimit = errors.New("garmin: historical import exceeds local storage or row limit; use a smaller date range")
)

// ActivityImportQuery identifies one durable import. PageSize is part of its
// identity and must remain unchanged on resume. MaxPages is a per-call budget.
// Separate processes must not import into the same cache concurrently.
type ActivityImportQuery struct {
	StartDate string
	EndDate   string
	PageSize  int
	MaxPages  int
}

// ActivityImport contains filtered, unique activities and its committed cursor.
// Complete means an empty page was observed, not that Garmin supplied a snapshot.
// Checkpoints intentionally have no TTL; repeat completed imports use a new
// private cache directory to refresh them. Ordinary read caches retain their TTLs.
type ActivityImport struct {
	StartDate  string     `json:"start_date"`
	EndDate    string     `json:"end_date"`
	PageSize   int        `json:"page_size"`
	NextStart  int        `json:"next_start"`
	Complete   bool       `json:"complete"`
	Activities []Activity `json:"activities"`
}

const maxImportRows = 10000

// ImportActivityHistory traverses up to MaxPages pages, committing the filtered
// archive and cursor together after every page. A failed or cancelled page never
// advances the durable cursor. A missing ID is an error because safe deduplication
// would be impossible. First occurrence wins when pages overlap.
func (c *Client) ImportActivityHistory(ctx context.Context, q ActivityImportQuery) (ActivityImport, error) {
	state := ActivityImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, Activities: []Activity{}}
	query := ActivitySearch{StartDate: q.StartDate, EndDate: q.EndDate, Limit: q.PageSize}
	if err := query.Validate(); err != nil {
		return state, err
	}
	if q.MaxPages < 1 || q.MaxPages > 20 {
		return state, ErrInvalidPagination
	}
	select {
	case c.importGate <- struct{}{}:
		defer func() { <-c.importGate }()
	case <-ctx.Done():
		return state, ctx.Err()
	}
	// Close acquires importGate first, keeping the cache handle alive throughout.
	if c.closed {
		return state, ErrClosed
	}
	if c.cache == nil {
		return state, ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return state, err
	}
	key := c.cache.key(cacheRequest{"activity-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		if entry.Missing || json.Unmarshal(entry.Data, &state) != nil || !validActivityImport(state, q) {
			return ActivityImport{}, ErrImportState
		}
	} else if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
		// Unlike a disposable read cache, a corrupt checkpoint cannot be silently
		// discarded: restarting at zero could hide a damaged archive.
		return ActivityImport{}, ErrImportState
	}
	seen := make(map[int64]bool, len(state.Activities))
	for _, item := range state.Activities {
		seen[*item.ActivityID] = true
	}
	for page := 0; page < q.MaxPages && !state.Complete; page++ {
		query.Start = state.NextStart
		items, err := c.SearchActivities(ctx, query)
		if errors.Is(err, ErrNoData) {
			items, err = nil, nil
		}
		if err != nil {
			return state, err
		}
		next := state
		// Copy the slice so returned progress on failure remains the last commit.
		next.Activities = append([]Activity{}, state.Activities...)
		for _, item := range items {
			if item.ActivityID == nil {
				return state, ErrInvalidResponse
			}
			if !seen[*item.ActivityID] {
				next.Activities = append(next.Activities, item)
				seen[*item.ActivityID] = true
			}
		}
		next.NextStart += len(items) // Raw rows, not unique IDs or requested limit.
		next.Complete = len(items) == 0
		if next.NextStart > maxImportRows {
			return state, ErrImportLimit
		}
		data, err := json.Marshal(next)
		if err != nil || len(data) > maxResponseBytes {
			return state, ErrImportLimit
		}
		if err := c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data}); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func validActivityImport(state ActivityImport, q ActivityImportQuery) bool {
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || state.PageSize != q.PageSize ||
		state.NextStart < 0 || state.NextStart > maxImportRows || len(state.Activities) > state.NextStart || state.Activities == nil {
		return false
	}
	seen := make(map[int64]bool)
	for _, item := range state.Activities {
		if item.ActivityID == nil || seen[*item.ActivityID] || !validActivity(item, q.StartDate, q.EndDate) {
			return false
		}
		seen[*item.ActivityID] = true
	}
	return true
}
