package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// MaxHeartRateImportDays is a local archive bound, not Garmin's history depth.
const MaxHeartRateImportDays = 3660

// HeartRateImportQuery identifies a durable heart rate archive. Each batch reads one date
// through the existing daily endpoint. MaxBatches (1–20) is a per-call budget
// and can change on resume.
type HeartRateImportQuery struct {
	StartDate  string
	EndDate    string
	MaxBatches int
}

func (q HeartRateImportQuery) Validate() error {
	if err := validateRange(q.StartDate, q.EndDate, MaxHeartRateImportDays); err != nil {
		return err
	}
	if q.MaxBatches < 1 || q.MaxBatches > 20 {
		return ErrInvalidPagination
	}
	return nil
}

// HeartRateImport contains filtered daily heart rate measurements in bpm, sorted by date.
// ProcessedDays includes absent dates without turning missing measurements into
// zero. Checkpoints have no TTL, as for other imports.
type HeartRateImport struct {
	StartDate     string      `json:"start_date"`
	EndDate       string      `json:"end_date"`
	ProcessedDays int         `json:"processed_days"`
	Complete      bool        `json:"complete"`
	Data          []HeartRate `json:"data"`
}

// ImportHeartRateHistory commits data and its cursor atomically after every
// successful date. Failed/cancelled dates can be replayed from the ordinary read
// cache without duplicating committed dates. Only one process may use an import
// cache at a time; imports on the same Client share the existing import gate.
func (c *Client) ImportHeartRateHistory(ctx context.Context, q HeartRateImportQuery) (HeartRateImport, error) {
	state := HeartRateImport{StartDate: q.StartDate, EndDate: q.EndDate, Data: []HeartRate{}}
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
	key := c.cache.key(cacheRequest{"heart-rate-import-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		var restored HeartRateImport
		if entry.Missing || json.Unmarshal(entry.Data, &restored) != nil || !validHeartRateImport(restored, q) {
			return HeartRateImport{}, ErrImportState
		}
		state = restored
	} else if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
		return HeartRateImport{}, ErrImportState
	}
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	for batch := 0; batch < q.MaxBatches && !state.Complete; batch++ {
		date := start.AddDate(0, 0, state.ProcessedDays).Format(time.DateOnly)
		item, err := c.DailyHeartRate(ctx, date)
		missing := errors.Is(err, ErrNoData)
		if err != nil && !missing {
			return state, err
		}
		// Daily reads allow absent dates; an archive requires a stable
		// nested calendarDate.localDate. Never infer a date or overwrite a prior day.
		if !missing && (item == nil || item.CalendarDate == nil || item.CalendarDate.LocalDate != date) {
			return state, ErrInvalidResponse
		}
		next := state
		next.Data = append([]HeartRate{}, state.Data...)
		if !missing {
			next.Data = append(next.Data, *item)
		}
		next.ProcessedDays++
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

func validHeartRateImport(state HeartRateImport, q HeartRateImportQuery) bool {
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || state.Data == nil ||
		state.ProcessedDays < 0 || state.ProcessedDays > days || len(state.Data) > state.ProcessedDays ||
		state.Complete != (state.ProcessedDays == days) {
		return false
	}
	lastDate := ""
	for _, item := range state.Data {
		if item.CalendarDate == nil {
			return false
		}
		date, err := parseDate(item.CalendarDate.LocalDate)
		if err != nil || item.CalendarDate.LocalDate <= lastDate || date.Before(start) || !date.Before(start.AddDate(0, 0, state.ProcessedDays)) {
			return false
		}
		lastDate = item.CalendarDate.LocalDate
	}
	return true
}
