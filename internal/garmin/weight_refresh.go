package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"sort"
	"strconv"
	"time"
)

var ErrWeightRefreshSource = errors.New("garmin: a completed matching weight import is required")

// WeightRefreshQuery identifies the completed source archive and a targeted date
// range. Revisions start at 1, resume with the same bounds, then increment by one.
type WeightRefreshQuery struct {
	StartDate        string
	EndDate          string
	RefreshStartDate string
	RefreshEndDate   string
	Revision         int64
	MaxBatches       int
}

func (q WeightRefreshQuery) Validate() error {
	if err := (WeightImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: q.MaxBatches}).Validate(); err != nil {
		return err
	}
	if err := validateRange(q.RefreshStartDate, q.RefreshEndDate, MaxWeightImportDays); err != nil {
		return err
	}
	if q.RefreshStartDate < q.StartDate {
		return ErrInvalidRange
	}
	if err := validateRange(q.StartDate, q.RefreshEndDate, MaxWeightImportDays); err != nil {
		return err
	}
	if q.Revision < 1 {
		return ErrInvalidPagination
	}
	return nil
}

// WeightRefresh is a rolling catalog separate from its immutable source. Dates
// absent from a refresh are retained. Added and Updated count dates, not entries.
// Each returned date replaces its entire group, retaining all same-day entries.
type WeightRefresh struct {
	StartDate        string        `json:"start_date"`
	EndDate          string        `json:"end_date"`
	CoverageEndDate  string        `json:"coverage_end_date"`
	Revision         int64         `json:"revision"`
	RefreshStartDate string        `json:"refresh_start_date"`
	RefreshEndDate   string        `json:"refresh_end_date"`
	ProcessedDays    int           `json:"processed_days"`
	SeenDates        []string      `json:"seen_dates"`
	Added            int           `json:"added"`
	Updated          int           `json:"updated"`
	Complete         bool          `json:"complete"`
	Data             []WeightEntry `json:"data"`
}

// RefreshWeightHistory commits targeted weight entries and their cursor atomically
// after each window. Unfinished revisions resume without rereading committed windows.
func (c *Client) RefreshWeightHistory(ctx context.Context, q WeightRefreshQuery) (WeightRefresh, error) {
	state := WeightRefresh{}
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
	key := c.cache.key(cacheRequest{"weight-refresh-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		if entry.Missing || json.Unmarshal(entry.Data, &state) != nil || !validWeightRefresh(state, q) {
			return WeightRefresh{}, ErrImportState
		}
		if q.Revision == state.Revision {
			if q.RefreshStartDate != state.RefreshStartDate || q.RefreshEndDate != state.RefreshEndDate {
				return state, ErrRefreshRevision
			}
		} else {
			if !state.Complete || q.Revision-1 != state.Revision {
				return state, ErrRefreshRevision
			}
			next := startWeightRefresh(state, q)
			if err := c.saveWeightRefresh(ctx, key, next); err != nil {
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
		sourceKey := c.cache.key(cacheRequest{"weight-import-v1", q.StartDate, q.EndDate})
		sourceEntry, exists, err := c.cache.load(ctx, sourceKey)
		if err != nil {
			return state, err
		}
		if !exists {
			if _, err := c.cache.root.Lstat(sourceKey + ".json"); !errors.Is(err, os.ErrNotExist) {
				return state, ErrImportState
			}
			return state, ErrWeightRefreshSource
		}
		var source WeightImport
		if sourceEntry.Missing || json.Unmarshal(sourceEntry.Data, &source) != nil || !validWeightImport(source, WeightImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 1}) {
			return state, ErrImportState
		}
		if !source.Complete {
			return state, ErrWeightRefreshSource
		}
		state = startWeightRefresh(WeightRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.EndDate, Data: source.Data}, q)
		if err := c.saveWeightRefresh(ctx, key, state); err != nil {
			return WeightRefresh{}, err
		}
	}
	start, _ := parseDate(q.RefreshStartDate)
	end, _ := parseDate(q.RefreshEndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	for batch := 0; batch < q.MaxBatches && !state.Complete; batch++ {
		windowStart := start.AddDate(0, 0, state.ProcessedDays)
		windowDays := min(364, days-state.ProcessedDays)
		windowEnd := windowStart.AddDate(0, 0, windowDays-1)
		from, to := windowStart.Format(time.DateOnly), windowEnd.Format(time.DateOnly)
		// The revision-specific namespace bypasses ordinary historical cache entries,
		// while allowing same-revision replay after a failed checkpoint write.
		dataset := "weight-refresh-window-v1:" + key + ":" + strconv.FormatInt(q.Revision, 10)
		items, err := readHealth[[]WeightEntry](ctx, c, cacheRequest{dataset, from, to}, "/weight-service/weight/all/"+from+"/"+to, nil, func(items []WeightEntry) bool {
			for _, item := range items {
				if item.CalendarDate == "" {
					return false
				}
			}
			return true
		})
		if errors.Is(err, ErrNoData) {
			items, err = nil, nil
		}
		if err != nil {
			return state, err
		}
		next := state
		next.SeenDates = append([]string{}, state.SeenDates...)
		// Date is the only retained identity. Replace the whole returned date's
		// group; preserve multiple weigh-ins, even identical filtered entries.
		byDate := make(map[string][]WeightEntry)
		for _, item := range state.Data {
			byDate[item.CalendarDate] = append(byDate[item.CalendarDate], item)
		}
		incoming := make(map[string][]WeightEntry)
		for _, item := range items {
			incoming[item.CalendarDate] = append(incoming[item.CalendarDate], item)
		}
		for date, group := range incoming {
			if previous, exists := byDate[date]; exists {
				if !reflect.DeepEqual(previous, group) {
					next.Updated++
				}
			} else {
				next.Added++
			}
			byDate[date] = group
			next.SeenDates = append(next.SeenDates, date)
		}
		next.Data = make([]WeightEntry, 0, len(state.Data))
		for _, group := range byDate {
			next.Data = append(next.Data, group...)
		}
		sort.SliceStable(next.Data, func(i, j int) bool { return next.Data[i].CalendarDate < next.Data[j].CalendarDate })
		sort.Strings(next.SeenDates)
		next.ProcessedDays += windowDays
		next.Complete = next.ProcessedDays == days
		if len(next.Data) > maxImportRows {
			return state, ErrImportLimit
		}
		if err := c.saveWeightRefresh(ctx, key, next); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func startWeightRefresh(state WeightRefresh, q WeightRefreshQuery) WeightRefresh {
	state.Revision = q.Revision
	state.RefreshStartDate = q.RefreshStartDate
	state.RefreshEndDate = q.RefreshEndDate
	state.CoverageEndDate = max(state.CoverageEndDate, q.RefreshEndDate)
	state.ProcessedDays = 0
	state.Added = 0
	state.Updated = 0
	state.SeenDates = []string{}
	state.Complete = false
	return state
}
func (c *Client) saveWeightRefresh(ctx context.Context, key string, state WeightRefresh) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxResponseBytes {
		return ErrImportLimit
	}
	return c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data})
}
func validWeightRefresh(state WeightRefresh, q WeightRefreshQuery) bool {
	own := WeightRefreshQuery{StartDate: state.StartDate, EndDate: state.EndDate, RefreshStartDate: state.RefreshStartDate, RefreshEndDate: state.RefreshEndDate, Revision: state.Revision, MaxBatches: 1}
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || own.Validate() != nil || validateRange(state.StartDate, state.CoverageEndDate, MaxWeightImportDays) != nil || state.CoverageEndDate < state.EndDate || state.CoverageEndDate < state.RefreshEndDate {
		return false
	}
	start, _ := parseDate(state.RefreshStartDate)
	end, _ := parseDate(state.RefreshEndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if state.ProcessedDays < 0 || state.ProcessedDays > days || state.Complete != (state.ProcessedDays == days) || (!state.Complete && state.ProcessedDays%364 != 0) ||
		state.Data == nil || len(state.Data) > maxImportRows || state.SeenDates == nil || len(state.SeenDates) > state.ProcessedDays || state.Added < 0 || state.Updated < 0 || state.Added > len(state.SeenDates) || state.Updated > len(state.SeenDates)-state.Added || state.Added > len(state.Data) {
		return false
	}
	dates := make(map[string]bool, len(state.Data))
	last := ""
	for _, item := range state.Data {
		if _, err := parseDate(item.CalendarDate); err != nil || item.CalendarDate < last || item.CalendarDate < state.StartDate || item.CalendarDate > state.CoverageEndDate {
			return false
		}
		last = item.CalendarDate
		dates[last] = true
	}
	last = ""
	processedEnd := start.AddDate(0, 0, state.ProcessedDays)
	for _, date := range state.SeenDates {
		parsed, err := parseDate(date)
		if err != nil || !dates[date] || date <= last || date < state.RefreshStartDate || !parsed.Before(processedEnd) {
			return false
		}
		last = date
	}
	return true
}
