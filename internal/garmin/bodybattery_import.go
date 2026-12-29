package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"time"
)

// MaxBodyBatteryImportDays is a local archive bound, not a guarantee of Garmin history.
const MaxBodyBatteryImportDays = 3660

// BodyBatteryImportQuery identifies an archive by date range. MaxBatches (1–20) is a
// per-call budget and can change on resume. Windows always span up to 31 dates.
type BodyBatteryImportQuery struct {
	StartDate  string
	EndDate    string
	MaxBatches int
}

func (q BodyBatteryImportQuery) Validate() error {
	if err := validateRange(q.StartDate, q.EndDate, MaxBodyBatteryImportDays); err != nil {
		return err
	}
	if q.MaxBatches < 1 || q.MaxBatches > 20 {
		return ErrInvalidPagination
	}
	return nil
}

// BodyBatteryImport holds filtered daily charge/drain in ascending date order.
// ProcessedDays includes absent dates; absence never becomes a zero measurement.
// Like activity imports, checkpoints have no TTL and are not coordinated across
// processes. Complete means every requested window was read successfully.
type BodyBatteryImport struct {
	StartDate     string              `json:"start_date"`
	EndDate       string              `json:"end_date"`
	ProcessedDays int                 `json:"processed_days"`
	Complete      bool                `json:"complete"`
	Data          []BodyBatteryReport `json:"data"`
}

// ImportBodyBatteryHistory retrieves bounded grouped reads using the existing client,
// retry policy and exact-request cache. Each commit saves archive and cursor
// together, allowing an uncommitted window to be replayed without duplicates.
func (c *Client) ImportBodyBatteryHistory(ctx context.Context, q BodyBatteryImportQuery) (BodyBatteryImport, error) {
	state := BodyBatteryImport{StartDate: q.StartDate, EndDate: q.EndDate, Data: []BodyBatteryReport{}}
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
	key := c.cache.key(cacheRequest{"body-battery-import-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		var restored BodyBatteryImport
		if entry.Missing || json.Unmarshal(entry.Data, &restored) != nil || !validBodyBatteryImport(restored, q) {
			return BodyBatteryImport{}, ErrImportState
		}
		state = restored
	} else if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
		return BodyBatteryImport{}, ErrImportState
	}
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	for batch := 0; batch < q.MaxBatches && !state.Complete; batch++ {
		windowStart := start.AddDate(0, 0, state.ProcessedDays)
		windowDays := min(31, days-state.ProcessedDays)
		windowEnd := windowStart.AddDate(0, 0, windowDays-1)
		items, err := c.BodyBatteryReports(ctx, windowStart.Format(time.DateOnly), windowEnd.Format(time.DateOnly))
		if errors.Is(err, ErrNoData) {
			items, err = nil, nil
		}
		if err != nil {
			return state, err
		}
		next := state
		next.Data = append([]BodyBatteryReport{}, state.Data...)
		seen := make(map[string]bool, len(next.Data))
		for _, item := range next.Data {
			seen[item.Date] = true
		}
		for _, item := range items {
			// Ordinary reads allow optional dates; imports require an identity
			// for deduplication. Keep the first occurrence of a repeated date.
			if item.Date == "" {
				return state, ErrInvalidResponse
			}
			if !seen[item.Date] {
				next.Data = append(next.Data, item)
				seen[item.Date] = true
			}
		}
		sort.Slice(next.Data, func(i, j int) bool { return next.Data[i].Date < next.Data[j].Date })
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

func validBodyBatteryImport(state BodyBatteryImport, q BodyBatteryImportQuery) bool {
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || state.Data == nil ||
		state.ProcessedDays < 0 || state.ProcessedDays > days || len(state.Data) > state.ProcessedDays ||
		state.Complete != (state.ProcessedDays == days) || (!state.Complete && state.ProcessedDays%31 != 0) {
		return false
	}
	lastDate := ""
	for _, item := range state.Data {
		date, err := parseDate(item.Date)
		if err != nil || item.Date <= lastDate || date.Before(start) || !date.Before(start.AddDate(0, 0, state.ProcessedDays)) {
			return false
		}
		lastDate = item.Date
	}
	return true
}
