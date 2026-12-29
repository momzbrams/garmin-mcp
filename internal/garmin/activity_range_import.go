package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"time"
)

// ActivityRangeImportQuery identifies one durable import. PageSize is part of its
// identity and must remain unchanged on resume. MaxPages is a per-call budget.
// Separate processes must not import into the same cache concurrently.
type ActivityRangeImportQuery struct {
	StartDate string
	EndDate   string
	PageSize  int
	MaxPages  int
}

// ActivityRangeImport contains filtered, unique activities and its committed cursor.
// ProcessedDays counts finished 366-date windows; NextStart is the current window
// offset. RawRows counts all returned rows across windows. Complete requires an
// empty page in every window, not a Garmin snapshot.
// Checkpoints intentionally have no TTL; repeat completed imports use a new
// private cache directory to refresh them. Ordinary read caches retain their TTLs.
type ActivityRangeImport struct {
	StartDate     string     `json:"start_date"`
	EndDate       string     `json:"end_date"`
	PageSize      int        `json:"page_size"`
	ProcessedDays int        `json:"processed_days"`
	RawRows       int        `json:"raw_rows"`
	NextStart     int        `json:"next_start"`
	Complete      bool       `json:"complete"`
	Activities    []Activity `json:"activities"`
}

// MaxActivityRangeImportDays is a local archive bound, not Garmin history depth.
const MaxActivityRangeImportDays = 3660

func (q ActivityRangeImportQuery) Validate() error {
	if err := validateRange(q.StartDate, q.EndDate, MaxActivityRangeImportDays); err != nil {
		return err
	}
	if q.PageSize < 1 || q.PageSize > MaxActivityPageSize || q.MaxPages < 1 || q.MaxPages > 20 {
		return ErrInvalidPagination
	}
	return nil
}

// ImportActivityRangeHistory traverses disjoint windows of up to 366 dates,
// spending at most MaxPages reads across all windows per call, committing the filtered
// archive and cursor together after every page. A failed or cancelled page never
// advances the durable cursor. A missing ID is an error because safe deduplication
// would be impossible. First occurrence wins when pages overlap.
func (c *Client) ImportActivityRangeHistory(ctx context.Context, q ActivityRangeImportQuery) (ActivityRangeImport, error) {
	state := ActivityRangeImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, Activities: []Activity{}}
	if err := q.Validate(); err != nil {
		return state, err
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
	key := c.cache.key(cacheRequest{"activity-range-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		if entry.Missing || json.Unmarshal(entry.Data, &state) != nil || !validActivityRangeImport(state, q) {
			return ActivityRangeImport{}, ErrImportState
		}
	} else if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
		// Unlike a disposable read cache, a corrupt checkpoint cannot be silently
		// discarded: restarting at zero could hide a damaged archive.
		return ActivityRangeImport{}, ErrImportState
	}
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	seen := make(map[int64]bool, len(state.Activities))
	for _, item := range state.Activities {
		seen[*item.ActivityID] = true
	}
	for page := 0; page < q.MaxPages && !state.Complete; page++ {
		windowStart := start.AddDate(0, 0, state.ProcessedDays)
		windowDays := min(366, days-state.ProcessedDays)
		query := ActivitySearch{
			StartDate: windowStart.Format(time.DateOnly), EndDate: windowStart.AddDate(0, 0, windowDays-1).Format(time.DateOnly),
			Start: state.NextStart, Limit: q.PageSize,
		}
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
		next.RawRows += len(items)
		if len(items) == 0 {
			next.ProcessedDays += windowDays
			next.NextStart = 0
		}
		next.Complete = next.ProcessedDays == days
		if next.RawRows > maxImportRows {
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

func validActivityRangeImport(state ActivityRangeImport, q ActivityRangeImportQuery) bool {
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || state.PageSize != q.PageSize ||
		state.ProcessedDays < 0 || state.ProcessedDays > days || state.Complete != (state.ProcessedDays == days) ||
		(!state.Complete && state.ProcessedDays%366 != 0) || (state.Complete && state.NextStart != 0) ||
		state.RawRows < 0 || state.RawRows > maxImportRows || state.NextStart < 0 || state.NextStart > state.RawRows ||
		(state.ProcessedDays == 0 && state.NextStart != state.RawRows) || len(state.Activities) > state.RawRows || state.Activities == nil ||
		(state.RawRows == 0) != (len(state.Activities) == 0) {
		return false
	}
	lastReadDays := state.ProcessedDays
	if state.NextStart > 0 {
		lastReadDays = min(days, lastReadDays+366)
	}
	lastReadDate := start.AddDate(0, 0, lastReadDays-1).Format(time.DateOnly)
	seen := make(map[int64]bool)
	for _, item := range state.Activities {
		if item.ActivityID == nil || seen[*item.ActivityID] || !validActivity(item, q.StartDate, lastReadDate) {
			return false
		}
		seen[*item.ActivityID] = true
	}
	return true
}
