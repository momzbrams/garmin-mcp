package garmin

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"
)

// ArchivedDailySummaries reads a snapshot of local summary checkpoints without
// refreshing them or applying the ordinary read-cache TTL. A present nil value
// means a processed date with no source; an absent key requires an ordinary read.
// Partial imports contribute only their committed prefix. Refresh catalogs are
// used only when complete, and take precedence over original imports. Overlapping
// archives of the same kind use the newest checkpoint, then its key as a tie-break.
func (c *Client) ArchivedDailySummaries(ctx context.Context, startDate, endDate string) (map[string]*DailySummary, error) {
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
	out := make(map[string]*DailySummary)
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
			if json.Unmarshal(entry.Data, &bounds) != nil || (SummaryImportQuery{bounds.StartDate, bounds.EndDate, 1}).Validate() != nil {
				continue
			}
			refresh := key == c.cache.key(cacheRequest{"daily-summary-refresh-v1", bounds.StartDate, bounds.EndDate})
			if !refresh && key != c.cache.key(cacheRequest{"daily-summary-import-v1", bounds.StartDate, bounds.EndDate}) {
				continue
			}
			var data []DailySummary
			coverageEnd := bounds.EndDate
			refreshStart, refreshEnd := "", ""
			if refresh {
				var state SummaryRefresh
				if json.Unmarshal(entry.Data, &state) != nil || !validSummaryRefresh(state, SummaryRefreshQuery{StartDate: bounds.StartDate, EndDate: bounds.EndDate}) {
					return nil, ErrImportState
				}
				if !state.Complete {
					continue
				}
				data, coverageEnd = state.Data, state.CoverageEndDate
				refreshStart, refreshEnd = state.RefreshStartDate, state.RefreshEndDate
			} else {
				var state SummaryImport
				if json.Unmarshal(entry.Data, &state) != nil || !validSummaryImport(state, SummaryImportQuery{bounds.StartDate, bounds.EndDate, 1}) {
					return nil, ErrImportState
				}
				if state.ProcessedDays == 0 {
					continue
				}
				start, _ := parseDate(bounds.StartDate)
				coverageEnd = start.AddDate(0, 0, state.ProcessedDays-1).Format(time.DateOnly)
				data = state.Data
			}
			from, to := max(startDate, bounds.StartDate), min(endDate, coverageEnd)
			if from > to {
				continue
			}
			byDate := make(map[string]*DailySummary, len(data))
			for i := range data {
				byDate[data[i].CalendarDate] = &data[i]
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
