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

var ErrVO2MaxRefreshSource = errors.New("garmin: a completed matching VO2 max import is required")

// VO2MaxRefreshQuery identifies the completed source archive and a targeted date
// range. Revisions start at 1, resume with the same bounds, then increment by one.
type VO2MaxRefreshQuery struct {
	StartDate        string
	EndDate          string
	RefreshStartDate string
	RefreshEndDate   string
	Revision         int64
	MaxBatches       int
}

func (q VO2MaxRefreshQuery) Validate() error {
	if err := (VO2MaxImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: q.MaxBatches}).Validate(); err != nil {
		return err
	}
	if err := validateRange(q.RefreshStartDate, q.RefreshEndDate, MaxVO2MaxImportDays); err != nil {
		return err
	}
	if q.RefreshStartDate < q.StartDate {
		return ErrInvalidRange
	}
	if err := validateRange(q.StartDate, q.RefreshEndDate, MaxVO2MaxImportDays); err != nil {
		return err
	}
	if q.Revision < 1 {
		return ErrInvalidPagination
	}
	return nil
}

// VO2MaxRefresh is a rolling catalog separate from its immutable source. Dates
// and sports absent from a refresh are retained. Added and Updated count
// date/sport measurements; Data holds canonical rows grouped by date.
type VO2MaxRefresh struct {
	StartDate        string          `json:"start_date"`
	EndDate          string          `json:"end_date"`
	CoverageEndDate  string          `json:"coverage_end_date"`
	Revision         int64           `json:"revision"`
	RefreshStartDate string          `json:"refresh_start_date"`
	RefreshEndDate   string          `json:"refresh_end_date"`
	ProcessedDays    int             `json:"processed_days"`
	SeenMeasurements []string        `json:"seen_measurements"`
	Added            int             `json:"added"`
	Updated          int             `json:"updated"`
	Complete         bool            `json:"complete"`
	Data             []VO2MaxSummary `json:"data"`
}

// RefreshVO2MaxHistory commits targeted reports and their cursor atomically
// after each window. Unfinished revisions resume without rereading committed windows.
func (c *Client) RefreshVO2MaxHistory(ctx context.Context, q VO2MaxRefreshQuery) (VO2MaxRefresh, error) {
	state := VO2MaxRefresh{}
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
	key := c.cache.key(cacheRequest{"vo2-max-refresh-v1", q.StartDate, q.EndDate})
	entry, found, err := c.cache.load(ctx, key)
	if err != nil {
		return state, err
	}
	if found {
		if entry.Missing || json.Unmarshal(entry.Data, &state) != nil || !validVO2MaxRefresh(state, q) {
			return VO2MaxRefresh{}, ErrImportState
		}
		if q.Revision == state.Revision {
			if q.RefreshStartDate != state.RefreshStartDate || q.RefreshEndDate != state.RefreshEndDate {
				return state, ErrRefreshRevision
			}
		} else {
			if !state.Complete || q.Revision-1 != state.Revision {
				return state, ErrRefreshRevision
			}
			next := startVO2MaxRefresh(state, q)
			if err := c.saveVO2MaxRefresh(ctx, key, next); err != nil {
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
		sourceKey := c.cache.key(cacheRequest{"vo2-max-import-v1", q.StartDate, q.EndDate})
		sourceEntry, exists, err := c.cache.load(ctx, sourceKey)
		if err != nil {
			return state, err
		}
		if !exists {
			if _, err := c.cache.root.Lstat(sourceKey + ".json"); !errors.Is(err, os.ErrNotExist) {
				return state, ErrImportState
			}
			return state, ErrVO2MaxRefreshSource
		}
		var source VO2MaxImport
		if sourceEntry.Missing || json.Unmarshal(sourceEntry.Data, &source) != nil || !validVO2MaxImport(source, VO2MaxImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 1}) {
			return state, ErrImportState
		}
		if !source.Complete {
			return state, ErrVO2MaxRefreshSource
		}
		state = startVO2MaxRefresh(VO2MaxRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.EndDate, Data: source.Data}, q)
		if err := c.saveVO2MaxRefresh(ctx, key, state); err != nil {
			return VO2MaxRefresh{}, err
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
		dataset := "vo2-max-refresh-window-v1:" + key + ":" + strconv.FormatInt(q.Revision, 10)
		items, err := readHealth[[]VO2MaxSummary](ctx, c, cacheRequest{dataset, from, to}, "/metrics-service/metrics/maxmet/daily/"+from+"/"+to, nil, func(items []VO2MaxSummary) bool {
			for _, item := range items {
				hasGroup := false
				for _, group := range []*VO2MaxMeasurement{item.Generic, item.Cycling, item.Rowing} {
					if group != nil {
						hasGroup = true
						if group.CalendarDate == "" {
							return false
						}
					}
				}
				if !hasGroup {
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
		next.SeenMeasurements = append([]string{}, state.SeenMeasurements...)
		byDate := make(map[string]VO2MaxSummary, len(state.Data))
		for _, item := range state.Data {
			date, _ := vo2MaxImportDate(item)
			byDate[date] = item
		}
		seen := make(map[string]bool, len(state.SeenMeasurements))
		for _, identity := range state.SeenMeasurements {
			seen[identity] = true
		}
		for _, item := range items {
			for sport, measurement := range []*VO2MaxMeasurement{item.Generic, item.Cycling, item.Rowing} {
				if measurement == nil {
					continue
				}
				date := measurement.CalendarDate
				identity := date + ":" + strconv.Itoa(sport)
				if seen[identity] {
					continue // First occurrence per date/sport/revision wins.
				}
				row := byDate[date]
				slots := []**VO2MaxMeasurement{&row.Generic, &row.Cycling, &row.Rowing}
				if *slots[sport] == nil {
					next.Added++
				} else if !reflect.DeepEqual(*slots[sport], measurement) {
					next.Updated++
				}
				*slots[sport] = measurement
				byDate[date] = row
				next.SeenMeasurements = append(next.SeenMeasurements, identity)
				seen[identity] = true
			}
		}
		next.Data = make([]VO2MaxSummary, 0, len(byDate))
		for _, item := range byDate {
			next.Data = append(next.Data, item)
		}
		sort.Slice(next.Data, func(i, j int) bool {
			left, _ := vo2MaxImportDate(next.Data[i])
			right, _ := vo2MaxImportDate(next.Data[j])
			return left < right
		})
		sort.Strings(next.SeenMeasurements)
		next.ProcessedDays += windowDays
		next.Complete = next.ProcessedDays == days
		if len(next.Data) > MaxVO2MaxImportDays {
			return state, ErrImportLimit
		}
		if err := c.saveVO2MaxRefresh(ctx, key, next); err != nil {
			return state, err
		}
		state = next
	}
	return state, nil
}

func startVO2MaxRefresh(state VO2MaxRefresh, q VO2MaxRefreshQuery) VO2MaxRefresh {
	state.Revision = q.Revision
	state.RefreshStartDate = q.RefreshStartDate
	state.RefreshEndDate = q.RefreshEndDate
	state.CoverageEndDate = max(state.CoverageEndDate, q.RefreshEndDate)
	state.ProcessedDays = 0
	state.Added = 0
	state.Updated = 0
	state.SeenMeasurements = []string{}
	state.Complete = false
	return state
}
func (c *Client) saveVO2MaxRefresh(ctx context.Context, key string, state VO2MaxRefresh) error {
	data, err := json.Marshal(state)
	if err != nil || len(data) > maxResponseBytes {
		return ErrImportLimit
	}
	return c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().UTC(), Data: data})
}
func validVO2MaxRefresh(state VO2MaxRefresh, q VO2MaxRefreshQuery) bool {
	own := VO2MaxRefreshQuery{StartDate: state.StartDate, EndDate: state.EndDate, RefreshStartDate: state.RefreshStartDate, RefreshEndDate: state.RefreshEndDate, Revision: state.Revision, MaxBatches: 1}
	if state.StartDate != q.StartDate || state.EndDate != q.EndDate || own.Validate() != nil || validateRange(state.StartDate, state.CoverageEndDate, MaxVO2MaxImportDays) != nil || state.CoverageEndDate < state.EndDate || state.CoverageEndDate < state.RefreshEndDate {
		return false
	}
	start, _ := parseDate(state.RefreshStartDate)
	end, _ := parseDate(state.RefreshEndDate)
	days := int(end.Sub(start)/(24*time.Hour)) + 1
	if state.ProcessedDays < 0 || state.ProcessedDays > days || state.Complete != (state.ProcessedDays == days) || (!state.Complete && state.ProcessedDays%31 != 0) ||
		state.Data == nil || len(state.Data) > MaxVO2MaxImportDays || state.SeenMeasurements == nil || len(state.SeenMeasurements) > 3*state.ProcessedDays || state.Added < 0 || state.Updated < 0 || state.Added > len(state.SeenMeasurements) || state.Updated > len(state.SeenMeasurements)-state.Added {
		return false
	}
	measurements := make(map[string]bool, 3*len(state.Data))
	last := ""
	for _, item := range state.Data {
		date, valid := vo2MaxImportDate(item)
		if _, err := parseDate(date); !valid || err != nil || date <= last || date < state.StartDate || date > state.CoverageEndDate {
			return false
		}
		last = date
		for sport, group := range []*VO2MaxMeasurement{item.Generic, item.Cycling, item.Rowing} {
			if group != nil {
				measurements[date+":"+strconv.Itoa(sport)] = true
			}
		}
	}
	if state.Added > len(measurements) {
		return false
	}
	last = ""
	processedEnd := start.AddDate(0, 0, state.ProcessedDays)
	for _, identity := range state.SeenMeasurements {
		if len(identity) != 12 || !measurements[identity] || identity <= last {
			return false
		}
		date := identity[:10]
		parsed, err := parseDate(date)
		if err != nil || date < state.RefreshStartDate || !parsed.Before(processedEnd) {
			return false
		}
		last = identity
	}
	return true
}
