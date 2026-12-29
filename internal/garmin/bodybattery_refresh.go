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

var ErrBodyBatteryRefreshSource = errors.New("garmin: a completed matching Body Battery import is required")

// BodyBatteryRefreshQuery identifies the completed source archive and a targeted date
// range. Revisions start at 1, resume with the same bounds, then increment by one.
type BodyBatteryRefreshQuery struct {
	StartDate        string
	EndDate          string
	RefreshStartDate string
	RefreshEndDate   string
	Revision         int64
	MaxBatches       int
}

func (q BodyBatteryRefreshQuery) Validate() error {
	if err := (BodyBatteryImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: q.MaxBatches}).Validate(); err != nil {
		return err
	}
	if err := validateRange(q.RefreshStartDate, q.RefreshEndDate, MaxBodyBatteryImportDays); err != nil {
		return err
	}
	if q.RefreshStartDate < q.StartDate {
		return ErrInvalidRange
	}
	if err := validateRange(q.StartDate, q.RefreshEndDate, MaxBodyBatteryImportDays); err != nil {
		return err
	}
	if q.Revision < 1 {
		return ErrInvalidPagination
	}
	return nil
}

// BodyBatteryRefresh is a rolling catalog separate from its immutable source. Dates
// absent from a refresh are retained; absence never fabricates a zero measurement.
type BodyBatteryRefresh struct {
	StartDate        string              `json:"start_date"`
	EndDate          string              `json:"end_date"`
	CoverageEndDate  string              `json:"coverage_end_date"`
	Revision         int64               `json:"revision"`
	RefreshStartDate string              `json:"refresh_start_date"`
	RefreshEndDate   string              `json:"refresh_end_date"`
	ProcessedDays    int                 `json:"processed_days"`
	SeenDates        []string            `json:"seen_dates"`
	Added            int                 `json:"added"`
	Updated          int                 `json:"updated"`
	Complete         bool                `json:"complete"`
	Data             []BodyBatteryReport `json:"data"`
}

// RefreshBodyBatteryHistory commits targeted reports and their cursor atomically
// after each window. Unfinished revisions resume without rereading committed windows.
func (c *Client) RefreshBodyBatteryHistory(ctx context.Context, q BodyBatteryRefreshQuery) (BodyBatteryRefresh, error) {
	state := BodyBatteryRefresh{}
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
	key := c.cache.key(cacheRequest{"body-battery-refresh-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		if entry.Missing || json.Unmarshal(entry.Data, &state) != nil || !validBodyBatteryRefresh(state, q) {
			return BodyBatteryRefresh{}, ErrImportState
		}
		if q.Revision == state.Revision {
			if q.RefreshStartDate != state.RefreshStartDate || q.RefreshEndDate != state.RefreshEndDate {
				return state, ErrRefreshRevision
			}
		} else {
			if !state.Complete || q.Revision-1 != state.Revision {
				return state, ErrRefreshRevision
			}
			next := startBodyBatteryRefresh(state, q)
			if err := c.saveBodyBatteryRefresh(ctx, key, next); err != nil {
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
		sourceKey := c.cache.key(cacheRequest{"body-battery-import-v1", q.StartDate, q.EndDate})
		sourceEntry, exists, err := c.cache.load(ctx, sourceKey)
		if err != nil {
			return state, err
		}
		if !exists {
			if _, err := c.cache.root.Lstat(sourceKey + ".json"); !errors.Is(err, os.ErrNotExist) {
				return state, ErrImportState
			}
			return state, ErrBodyBatteryRefreshSource
		}
		var source BodyBatteryImport
		if sourceEntry.Missing || json.Unmarshal(sourceEntry.Data, &source) != nil || !validBodyBatteryImport(source, BodyBatteryImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 1}) {
			return state, ErrImportState
		}
		if !source.Complete {
			return state, ErrBodyBatteryRefreshSource
		}
		state = startBodyBatteryRefresh(BodyBatteryRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.EndDate, Data: source.Data}, q)
		if err := c.saveBodyBatteryRefresh(ctx, key, state); err != nil {
			return BodyBatteryRefresh{}, err
		}
	}
	start, _ := parseDate(q.RefreshStartDate)
	end, _ := parseDate(q.RefreshEndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	for batch := 0; batch < q.MaxBatches && !state.Complete; batch++ {
		windowStart := start.AddDate(0, 0, state.ProcessedDays)
		windowDays := min(31, days-state.ProcessedDays)
		windowEnd := windowStart.AddDate(0, 0, windowDays-1)
		from, to := windowStart.Format(time.DateOnly), windowEnd.Format(time.DateOnly)
		// The revision-specific namespace bypasses ordinary historical cache entries,
		// while allowing same-revision replay after a failed checkpoint write.
		dataset := "body-battery-refresh-window-v1:" + key + ":" + strconv.FormatInt(q.Revision, 10)
		items, err := readHealth[[]BodyBatteryReport](ctx, c, cacheRequest{dataset, from, to}, "/wellness-service/wellness/bodyBattery/reports/daily", url.Values{"startDate": {from}, "endDate": {to}}, func(items []BodyBatteryReport) bool {
			for _, item := range items {
				if item.Date == "" {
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
		byDate := make(map[string]BodyBatteryReport, len(state.Data))
		for _, item := range state.Data {
			byDate[item.Date] = item
		}
		seen := make(map[string]bool, len(state.SeenDates))
		for _, date := range state.SeenDates {
			seen[date] = true
		}
		for _, item := range items {
			date := item.Date
			if date == "" {
				return state, ErrInvalidResponse
			}
			if seen[date] {
				continue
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
			seen[date] = true
		}
		next.Data = make([]BodyBatteryReport, 0, len(byDate))
		for _, item := range byDate {
			next.Data = append(next.Data, item)
		}
		sort.Slice(next.Data, func(i, j int) bool { return next.Data[i].Date < next.Data[j].Date })
		sort.Strings(next.SeenDates)
		next.ProcessedDays += windowDays
		next.Complete = next.ProcessedDays == days
		if len(next.Data) > MaxBodyBatteryImportDays {
			return state, ErrImportLimit
		}
		if err := c.saveBodyBatteryRefresh(ctx, key, next); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func startBodyBatteryRefresh(state BodyBatteryRefresh, q BodyBatteryRefreshQuery) BodyBatteryRefresh {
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
func (c *Client) saveBodyBatteryRefresh(ctx context.Context, key string, state BodyBatteryRefresh) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxResponseBytes {
		return ErrImportLimit
	}
	return c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data})
}
func validBodyBatteryRefresh(state BodyBatteryRefresh, q BodyBatteryRefreshQuery) bool {
	own := BodyBatteryRefreshQuery{StartDate: state.StartDate, EndDate: state.EndDate, RefreshStartDate: state.RefreshStartDate, RefreshEndDate: state.RefreshEndDate, Revision: state.Revision, MaxBatches: 1}
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || own.Validate() != nil || validateRange(state.StartDate, state.CoverageEndDate, MaxBodyBatteryImportDays) != nil || state.CoverageEndDate < state.EndDate || state.CoverageEndDate < state.RefreshEndDate {
		return false
	}
	start, _ := parseDate(state.RefreshStartDate)
	end, _ := parseDate(state.RefreshEndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if state.ProcessedDays < 0 || state.ProcessedDays > days || state.Complete != (state.ProcessedDays == days) || (!state.Complete && state.ProcessedDays%31 != 0) ||
		state.Data == nil || len(state.Data) > MaxBodyBatteryImportDays || state.SeenDates == nil || len(state.SeenDates) > state.ProcessedDays || state.Added < 0 || state.Updated < 0 || state.Added > len(state.SeenDates) || state.Updated > len(state.SeenDates)-state.Added || state.Added > len(state.Data) {
		return false
	}
	dates := make(map[string]bool, len(state.Data))
	last := ""
	for _, item := range state.Data {
		if _, err := parseDate(item.Date); err != nil || item.Date <= last || item.Date < state.StartDate || item.Date > state.CoverageEndDate {
			return false
		}
		last = item.Date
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
