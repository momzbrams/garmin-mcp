package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"time"
)

// MaxVO2MaxImportDays is a local archive bound, not a guarantee of Garmin history.
const MaxVO2MaxImportDays = 3660

// VO2MaxImportQuery identifies an archive by date range. MaxBatches (1–20) is a
// per-call budget and can change on resume. Windows always span up to 31 dates.
type VO2MaxImportQuery struct {
	StartDate  string
	EndDate    string
	MaxBatches int
}

func (q VO2MaxImportQuery) Validate() error {
	if err := validateRange(q.StartDate, q.EndDate, MaxVO2MaxImportDays); err != nil {
		return err
	}
	if q.MaxBatches < 1 || q.MaxBatches > 20 {
		return ErrInvalidPagination
	}
	return nil
}

// VO2MaxImport holds filtered sport measurements grouped by date in ascending date order.
// ProcessedDays includes absent dates; absence never becomes a zero measurement.
// Like activity imports, checkpoints have no TTL and are not coordinated across
// processes. Complete means every requested window was read successfully.
type VO2MaxImport struct {
	StartDate     string          `json:"start_date"`
	EndDate       string          `json:"end_date"`
	ProcessedDays int             `json:"processed_days"`
	Complete      bool            `json:"complete"`
	Data          []VO2MaxSummary `json:"data"`
}

// ImportVO2MaxHistory retrieves bounded grouped reads using the existing client,
// retry policy and exact-request cache. Each commit saves archive and cursor
// together, allowing an uncommitted window to be replayed without duplicates.
func (c *Client) ImportVO2MaxHistory(ctx context.Context, q VO2MaxImportQuery) (VO2MaxImport, error) {
	state := VO2MaxImport{StartDate: q.StartDate, EndDate: q.EndDate, Data: []VO2MaxSummary{}}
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
	key := c.cache.key(cacheRequest{"vo2-max-import-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		var restored VO2MaxImport
		if entry.Missing || json.Unmarshal(entry.Data, &restored) != nil || !validVO2MaxImport(restored, q) {
			return VO2MaxImport{}, ErrImportState
		}
		state = restored
	} else if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
		return VO2MaxImport{}, ErrImportState
	}
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	for batch := 0; batch < q.MaxBatches && !state.Complete; batch++ {
		windowStart := start.AddDate(0, 0, state.ProcessedDays)
		windowDays := min(31, days-state.ProcessedDays)
		windowEnd := windowStart.AddDate(0, 0, windowDays-1)
		items, err := c.VO2MaxSummaries(ctx, windowStart.Format(time.DateOnly), windowEnd.Format(time.DateOnly))
		if errors.Is(err, ErrNoData) {
			items, err = nil, nil
		}
		if err != nil {
			return state, err
		}
		next := state
		byDate := make(map[string]VO2MaxSummary, len(state.Data))
		for _, item := range state.Data {
			date, _ := vo2MaxImportDate(item)
			byDate[date] = item
		}
		for _, item := range items {
			groups := []*VO2MaxMeasurement{item.Generic, item.Cycling, item.Rowing}
			hasGroup := false
			for sport, measurement := range groups {
				if measurement == nil {
					continue
				}
				hasGroup = true
				// Ordinary reads permit optional dates; imports need an identity
				// per sport. Different groups can legitimately have different dates.
				if measurement.CalendarDate == "" {
					return state, ErrInvalidResponse
				}
				row := byDate[measurement.CalendarDate]
				slots := []**VO2MaxMeasurement{&row.Generic, &row.Cycling, &row.Rowing}
				if *slots[sport] == nil {
					*slots[sport] = measurement // First occurrence per date/sport wins.
				}
				byDate[measurement.CalendarDate] = row
			}
			if !hasGroup {
				return state, ErrInvalidResponse
			}
		}
		next.Data = make([]VO2MaxSummary, 0, len(byDate))
		for _, row := range byDate {
			next.Data = append(next.Data, row)
		}
		sort.Slice(next.Data, func(i, j int) bool {
			left, _ := vo2MaxImportDate(next.Data[i])
			right, _ := vo2MaxImportDate(next.Data[j])
			return left < right
		})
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

func validVO2MaxImport(state VO2MaxImport, q VO2MaxImportQuery) bool {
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
		dateString, valid := vo2MaxImportDate(item)
		date, err := parseDate(dateString)
		if !valid || err != nil || dateString <= lastDate || date.Before(start) || !date.Before(start.AddDate(0, 0, state.ProcessedDays)) {
			return false
		}
		lastDate = dateString
	}
	return true
}

// Persisted rows are canonical: at least one sport and a single shared date.
func vo2MaxImportDate(item VO2MaxSummary) (string, bool) {
	date := ""
	for _, group := range []*VO2MaxMeasurement{item.Generic, item.Cycling, item.Rowing} {
		if group == nil {
			continue
		}
		if group.CalendarDate == "" || (date != "" && date != group.CalendarDate) {
			return "", false
		}
		date = group.CalendarDate
	}
	return date, date != ""
}
