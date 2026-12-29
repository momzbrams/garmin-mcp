package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// MaxSpO2ImportDays is a local archive bound, not Garmin's history depth.
const MaxSpO2ImportDays = 3660

// SpO2ImportQuery identifies a durable SpO2 archive. Each batch reads
// one date through the existing daily endpoint. MaxBatches (1–20) is a
// per-call budget and can change on resume.
type SpO2ImportQuery struct {
	StartDate  string
	EndDate    string
	MaxBatches int
}

func (q SpO2ImportQuery) Validate() error {
	if err := validateRange(q.StartDate, q.EndDate, MaxSpO2ImportDays); err != nil {
		return err
	}
	if q.MaxBatches < 1 || q.MaxBatches > 20 {
		return ErrInvalidPagination
	}
	return nil
}

// SpO2Import contains the six filtered saturation measurements in percent,
// sorted by date. ProcessedDays includes absent dates without turning
// missing measurements into zero. Checkpoints have no TTL, as for other imports.
type SpO2Import struct {
	StartDate     string `json:"start_date"`
	EndDate       string `json:"end_date"`
	ProcessedDays int    `json:"processed_days"`
	Complete      bool   `json:"complete"`
	Data          []SpO2 `json:"data"`
}

// ImportSpO2History commits data and its cursor atomically after every
// successful date. Failed/cancelled dates can be replayed from the ordinary read
// cache without duplicating committed dates. Only one process may use an import
// cache at a time; imports on the same Client share the existing import gate.
func (c *Client) ImportSpO2History(ctx context.Context, q SpO2ImportQuery) (SpO2Import, error) {
	state := SpO2Import{StartDate: q.StartDate, EndDate: q.EndDate, Data: []SpO2{}}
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
	key := c.cache.key(cacheRequest{"spo2-import-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		var restored SpO2Import
		if entry.Missing || json.Unmarshal(entry.Data, &restored) != nil || !validSpO2Import(restored, q) {
			return SpO2Import{}, ErrImportState
		}
		state = restored
	} else if _, err := c.cache.root.Lstat(key + ".json"); !errors.Is(err, os.ErrNotExist) {
		return SpO2Import{}, ErrImportState
	}
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	for batch := 0; batch < q.MaxBatches && !state.Complete; batch++ {
		date := start.AddDate(0, 0, state.ProcessedDays).Format(time.DateOnly)
		item, err := c.DailySpO2(ctx, date)
		missing := errors.Is(err, ErrNoData)
		if err != nil && !missing {
			return state, err
		}
		// Daily reads allow optional calendarDate; an archive requires a stable
		// identity. Never infer a returned record's date or overwrite a prior day.
		if !missing && (item == nil || item.CalendarDate != date) {
			return state, ErrInvalidResponse
		}
		next := state
		next.Data = append([]SpO2{}, state.Data...)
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

func validSpO2Import(state SpO2Import, q SpO2ImportQuery) bool {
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
		date, err := parseDate(item.CalendarDate)
		if err != nil || item.CalendarDate <= lastDate || date.Before(start) || !date.Before(start.AddDate(0, 0, state.ProcessedDays)) {
			return false
		}
		lastDate = item.CalendarDate
	}
	return true
}
