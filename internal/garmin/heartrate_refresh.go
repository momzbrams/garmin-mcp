package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strconv"
	"time"
)

var ErrHeartRateRefreshSource = errors.New("garmin: a completed matching heart rate import is required")

// HeartRateRefreshQuery identifies the completed source archive and a targeted date
// range. Revisions start at 1, resume with the same bounds, then increment by one.
type HeartRateRefreshQuery struct {
	StartDate        string
	EndDate          string
	RefreshStartDate string
	RefreshEndDate   string
	Revision         int64
	MaxBatches       int
}

func (q HeartRateRefreshQuery) Validate() error {
	if err := (HeartRateImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: q.MaxBatches}).Validate(); err != nil {
		return err
	}
	if err := validateRange(q.RefreshStartDate, q.RefreshEndDate, MaxHeartRateImportDays); err != nil {
		return err
	}
	if q.RefreshStartDate < q.StartDate {
		return ErrInvalidRange
	}
	if err := validateRange(q.StartDate, q.RefreshEndDate, MaxHeartRateImportDays); err != nil {
		return err
	}
	if q.Revision < 1 {
		return ErrInvalidPagination
	}
	return nil
}

// HeartRateRefresh is a rolling catalog separate from its immutable source. Dates
// absent from a refresh are retained; absence never fabricates a zero measurement.
type HeartRateRefresh struct {
	StartDate        string      `json:"start_date"`
	EndDate          string      `json:"end_date"`
	CoverageEndDate  string      `json:"coverage_end_date"`
	Revision         int64       `json:"revision"`
	RefreshStartDate string      `json:"refresh_start_date"`
	RefreshEndDate   string      `json:"refresh_end_date"`
	ProcessedDays    int         `json:"processed_days"`
	SeenDates        []string    `json:"seen_dates"`
	Added            int         `json:"added"`
	Updated          int         `json:"updated"`
	Complete         bool        `json:"complete"`
	Data             []HeartRate `json:"data"`
}

// RefreshHeartRateHistory commits targeted measurements and their cursor
// atomically after every date, preserving the original historical archive.
func (c *Client) RefreshHeartRateHistory(ctx context.Context, q HeartRateRefreshQuery) (HeartRateRefresh, error) {
	state := HeartRateRefresh{}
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
	key := c.cache.key(cacheRequest{"heart-rate-refresh-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		if entry.Missing || json.Unmarshal(entry.Data, &state) != nil || !validHeartRateRefresh(state, q) {
			return HeartRateRefresh{}, ErrImportState
		}
		if q.Revision == state.Revision {
			if q.RefreshStartDate != state.RefreshStartDate || q.RefreshEndDate != state.RefreshEndDate {
				return state, ErrRefreshRevision
			}
		} else {
			if !state.Complete || q.Revision-1 != state.Revision {
				return state, ErrRefreshRevision
			}
			next := startHeartRateRefresh(state, q)
			if err := c.saveHeartRateRefresh(ctx, key, next); err != nil {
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
		sourceKey := c.cache.key(cacheRequest{"heart-rate-import-v1", q.StartDate, q.EndDate})
		sourceEntry, exists, err := c.cache.load(ctx, sourceKey)
		if err != nil {
			return state, err
		}
		if !exists {
			if _, err := c.cache.root.Lstat(sourceKey + ".json"); !errors.Is(err, os.ErrNotExist) {
				return state, ErrImportState
			}
			return state, ErrHeartRateRefreshSource
		}
		var source HeartRateImport
		if sourceEntry.Missing || json.Unmarshal(sourceEntry.Data, &source) != nil || !validHeartRateImport(source, HeartRateImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 1}) {
			return state, ErrImportState
		}
		if !source.Complete {
			return state, ErrHeartRateRefreshSource
		}
		state = startHeartRateRefresh(HeartRateRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.EndDate, Data: source.Data}, q)
		if err := c.saveHeartRateRefresh(ctx, key, state); err != nil {
			return HeartRateRefresh{}, err
		}
	}
	start, _ := parseDate(q.RefreshStartDate)
	end, _ := parseDate(q.RefreshEndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	for batch := 0; batch < q.MaxBatches && !state.Complete; batch++ {
		from := start.AddDate(0, 0, state.ProcessedDays).Format(time.DateOnly)
		// The revision-specific namespace bypasses ordinary historical cache entries,
		// while allowing same-revision replay after a failed checkpoint write.
		dataset := "heart-rate-refresh-day-v1:" + key + ":" + strconv.FormatInt(q.Revision, 10)
		item, err := readHealth[HeartRate](ctx, c, cacheRequest{dataset, from, from}, "/wellness-service/wellness/dailyHeartRate", url.Values{"date": {from}}, func(item HeartRate) bool { return item.CalendarDate != nil && item.CalendarDate.LocalDate == from })
		missing := errors.Is(err, ErrNoData)
		if missing {
			err = nil
		}
		if err != nil {
			return state, err
		}
		next := state
		next.SeenDates = append([]string{}, state.SeenDates...)
		byDate := make(map[string]HeartRate, len(state.Data))
		for _, item := range state.Data {
			byDate[item.CalendarDate.LocalDate] = item
		}
		if !missing {
			date := item.CalendarDate.LocalDate
			if date != from {
				return state, ErrInvalidResponse
			}
			if previous, exists := byDate[date]; exists {
				if !reflect.DeepEqual(previous, item) {
					byDate[date] = item
					next.Updated++
				}
			} else {
				byDate[date] = item
				next.Added++
			}
			next.SeenDates = append(next.SeenDates, date)
		}
		next.Data = make([]HeartRate, 0, len(byDate))
		for _, item := range byDate {
			next.Data = append(next.Data, item)
		}
		sort.Slice(next.Data, func(i, j int) bool { return next.Data[i].CalendarDate.LocalDate < next.Data[j].CalendarDate.LocalDate })
		sort.Strings(next.SeenDates)
		next.ProcessedDays++
		next.Complete = next.ProcessedDays == days
		if len(next.Data) > MaxHeartRateImportDays {
			return state, ErrImportLimit
		}
		if err := c.saveHeartRateRefresh(ctx, key, next); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func startHeartRateRefresh(state HeartRateRefresh, q HeartRateRefreshQuery) HeartRateRefresh {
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
func (c *Client) saveHeartRateRefresh(ctx context.Context, key string, state HeartRateRefresh) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxResponseBytes {
		return ErrImportLimit
	}
	return c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data})
}
func validHeartRateRefresh(state HeartRateRefresh, q HeartRateRefreshQuery) bool {
	own := HeartRateRefreshQuery{StartDate: state.StartDate, EndDate: state.EndDate, RefreshStartDate: state.RefreshStartDate, RefreshEndDate: state.RefreshEndDate, Revision: state.Revision, MaxBatches: 1}
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || own.Validate() != nil || validateRange(state.StartDate, state.CoverageEndDate, MaxHeartRateImportDays) != nil || state.CoverageEndDate < state.EndDate || state.CoverageEndDate < state.RefreshEndDate {
		return false
	}
	start, _ := parseDate(state.RefreshStartDate)
	end, _ := parseDate(state.RefreshEndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if state.ProcessedDays < 0 || state.ProcessedDays > days || state.Complete != (state.ProcessedDays == days) ||
		state.Data == nil || len(state.Data) > MaxHeartRateImportDays || state.SeenDates == nil || len(state.SeenDates) > state.ProcessedDays || state.Added < 0 || state.Updated < 0 || state.Added > len(state.SeenDates) || state.Updated > len(state.SeenDates)-state.Added || state.Added > len(state.Data) {
		return false
	}
	dates := make(map[string]bool, len(state.Data))
	last := ""
	for _, item := range state.Data {
		if item.CalendarDate == nil {
			return false
		}
		if _, err := parseDate(item.CalendarDate.LocalDate); err != nil || item.CalendarDate.LocalDate <= last || item.CalendarDate.LocalDate < state.StartDate || item.CalendarDate.LocalDate > state.CoverageEndDate {
			return false
		}
		last = item.CalendarDate.LocalDate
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
