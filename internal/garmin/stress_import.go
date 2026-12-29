package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"time"
)

// MaxStressImportDays is a local archive bound, not a guarantee of Garmin history.
const MaxStressImportDays = 3660

// StressImportQuery identifies an archive by date range. MaxBatches (1–20) is a
// per-call budget and can change on resume. Windows always span up to 28 dates.
type StressImportQuery struct {
	StartDate  string
	EndDate    string
	MaxBatches int
}

func (q StressImportQuery) Validate() error {
	if err := validateRange(q.StartDate, q.EndDate, MaxStressImportDays); err != nil {
		return err
	}
	if q.MaxBatches < 1 || q.MaxBatches > 20 {
		return ErrInvalidPagination
	}
	return nil
}

// StressImport holds filtered daily stress metrics in ascending date order.
// ProcessedDays includes absent dates; absence never becomes a zero measurement.
// Like activity imports, checkpoints have no TTL and are not coordinated across
// processes. Complete means every requested window was read successfully.
type StressImport struct {
	StartDate     string          `json:"start_date"`
	EndDate       string          `json:"end_date"`
	ProcessedDays int             `json:"processed_days"`
	Complete      bool            `json:"complete"`
	Data          []StressSummary `json:"data"`
}

// ImportStressHistory retrieves bounded grouped reads using the existing client,
// retry policy and exact-request cache. Each commit saves archive and cursor
// together, allowing an uncommitted window to be replayed without duplicates.
func (c *Client) ImportStressHistory(ctx context.Context, q StressImportQuery) (StressImport, error) {
	state := StressImport{StartDate: q.StartDate, EndDate: q.EndDate, Data: []StressSummary{}}
	if err := q.Validate(); err != nil {
		return state, err
	}
	select {
	case c.importGate <- struct{}{}:
		defer func() { <-c.importGate }()
	case <-ctx.Done():
		return state, ctx.Err()
	}
	// Close takes importGate before closing the shared private cache.
	if c.closed {
		return state, ErrClosed
	}
	if c.cache == nil {
		return state, ErrInvalidConfig
	}
	key := c.cache.key(cacheRequest{"stress-import-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		var restored StressImport
		if entry.Missing || json.Unmarshal(entry.Data, &restored) != nil || !validStressImport(restored, q) {
			return StressImport{}, ErrImportState
		}
		state = restored
	} else if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
		return StressImport{}, ErrImportState
	}
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	for batch := 0; batch < q.MaxBatches && !state.Complete; batch++ {
		windowStart := start.AddDate(0, 0, state.ProcessedDays)
		windowDays := min(28, days-state.ProcessedDays)
		windowEnd := windowStart.AddDate(0, 0, windowDays-1)
		items, err := c.StressSummaries(ctx, windowStart.Format(time.DateOnly), windowEnd.Format(time.DateOnly))
		if errors.Is(err, ErrNoData) {
			items, err = nil, nil
		}
		if err != nil {
			return state, err
		}
		next := state
		next.Data = append([]StressSummary{}, state.Data...)
		seen := make(map[string]bool, len(next.Data))
		for _, item := range next.Data {
			seen[item.CalendarDate] = true
		}
		for _, item := range items {
			// Ordinary reads allow optional dates; imports require an identity
			// for deduplication. Keep the first occurrence of a repeated date.
			if item.CalendarDate == "" {
				return state, ErrInvalidResponse
			}
			if !seen[item.CalendarDate] {
				next.Data = append(next.Data, item)
				seen[item.CalendarDate] = true
			}
		}
		sort.Slice(next.Data, func(i, j int) bool { return next.Data[i].CalendarDate < next.Data[j].CalendarDate })
		next.ProcessedDays += windowDays
		next.Complete = next.ProcessedDays == days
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

func validStressImport(state StressImport, q StressImportQuery) bool {
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || state.Data == nil ||
		state.ProcessedDays < 0 || state.ProcessedDays > days || len(state.Data) > state.ProcessedDays ||
		state.Complete != (state.ProcessedDays == days) || (!state.Complete && state.ProcessedDays%28 != 0) {
		return false
	}
	lastDate := ""
	for _, item := range state.Data {
		date, err := parseDate(item.CalendarDate)
		if err != nil || item.CalendarDate <= lastDate || date.Before(start) || !date.Before(start.AddDate(0, 0, state.ProcessedDays)) {
			return false
		}
		lastDate = item.CalendarDate
	}
	return true
}
