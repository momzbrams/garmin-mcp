package garmin

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"
)

// archiveSnapshot carries only validated coverage. Incomplete refreshes are
// skipped; gaps between refresh windows must never establish an absent source.
type archiveSnapshot[T any] struct {
	data         []T
	coverageEnd  string
	refreshStart string
	refreshEnd   string
	skip         bool
}

func archivedMeasurements[T any](ctx context.Context, c *Client, startDate, endDate, importDataset, refreshDataset string, decode func([]byte, string, string, bool) (archiveSnapshot[T], error), dateOf func(T) string) (map[string]*T, error) {
	if _, err := parseDate(startDate); err != nil {
		return nil, err
	}
	if _, err := parseDate(endDate); err != nil {
		return nil, err
	}
	if endDate < startDate {
		return nil, ErrInvalidRange
	}

	ctx, cancel := context.WithTimeout(ctx, c.operationTimeout)
	defer cancel()

	select {
	case c.importGate <- struct{}{}:
		defer func() { <-c.importGate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if c.closed {
		return nil, ErrClosed
	}
	out := make(map[string]*T)
	if c.cache == nil {
		return out, ctx.Err()
	}
	if err := c.cache.checkRoot(); err != nil {
		return nil, err
	}
	dir, err := c.cache.root.Open(".")
	if err != nil {
		return nil, ErrCacheIO
	}
	defer dir.Close()
	type rank struct {
		refresh bool
		fetched time.Time
		key     string
	}
	ranks := make(map[string]rank)
	for {
		files, readErr := dir.ReadDir(128)
		if readErr != nil && readErr != io.EOF {
			return nil, ErrCacheIO
		}
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name := file.Name()
			if len(name) != 69 || !strings.HasSuffix(name, ".json") {
				continue
			}
			key := strings.TrimSuffix(name, ".json")
			entry, found, err := c.cache.load(ctx, key)
			if err != nil {
				return nil, err
			}
			if !found || entry.Missing {
				continue
			}
			var bounds struct {
				StartDate string `json:"start_date"`
				EndDate   string `json:"end_date"`
			}
			if json.Unmarshal(entry.Data, &bounds) != nil || validateRange(bounds.StartDate, bounds.EndDate, MaxSummaryImportDays) != nil {
				continue
			}
			refresh := key == c.cache.key(cacheRequest{refreshDataset, bounds.StartDate, bounds.EndDate})
			if !refresh && key != c.cache.key(cacheRequest{importDataset, bounds.StartDate, bounds.EndDate}) {
				continue
			}
			snapshot, err := decode(entry.Data, bounds.StartDate, bounds.EndDate, refresh)
			if err != nil {
				return nil, err
			}
			if snapshot.skip {
				continue
			}
			data, coverageEnd := snapshot.data, snapshot.coverageEnd
			refreshStart, refreshEnd := snapshot.refreshStart, snapshot.refreshEnd
			from, to := max(startDate, bounds.StartDate), min(endDate, coverageEnd)
			if from > to {
				continue
			}
			byDate := make(map[string]*T, len(data))
			for i := range data {
				byDate[dateOf(data[i])] = &data[i]
			}
			first, _ := parseDate(from)
			for day := first; day.Format(time.DateOnly) <= to; day = day.AddDate(0, 0, 1) {
				date := day.Format(time.DateOnly)
				// CoverageEndDate can include gaps between refresh windows.
				// Only explicit records, original coverage and the current completed
				// refresh window can establish source availability or absence.
				if refresh && byDate[date] == nil && date > bounds.EndDate && (date < refreshStart || date > refreshEnd) {
					if date == to {
						break
					}
					continue
				}
				previous, exists := ranks[date]
				if exists && (previous.refresh && !refresh || previous.refresh == refresh && (previous.fetched.After(entry.FetchedAt) || previous.fetched.Equal(entry.FetchedAt) && previous.key >= key)) {
					continue
				}
				out[date] = byDate[date]
				ranks[date] = rank{refresh, entry.FetchedAt, key}
				if date == to {
					break
				}
			}
		}
		if readErr == io.EOF {
			break
		}
	}
	return out, ctx.Err()
}
