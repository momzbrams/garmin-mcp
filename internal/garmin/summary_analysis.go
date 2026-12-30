package garmin

import (
	"context"
	"encoding/json"
	"time"
)

// ArchivedDailySummaries reads local checkpoints without a freshness guarantee.
// Present nil values are processed absences; absent keys require ordinary reads.
// Completed refreshes outrank imports, then newest timestamp and key break ties.
func (c *Client) ArchivedDailySummaries(ctx context.Context, startDate, endDate string) (map[string]*DailySummary, error) {
	return archivedMeasurements(ctx, c, startDate, endDate, "daily-summary-import-v1", "daily-summary-refresh-v1", decodeSummaryArchive, func(item DailySummary) string { return item.CalendarDate })
}

func decodeSummaryArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[DailySummary], error) {
	if refresh {
		var state SummaryRefresh
		if json.Unmarshal(data, &state) != nil || !validSummaryRefresh(state, SummaryRefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[DailySummary]{}, ErrImportState
		}
		return archiveSnapshot[DailySummary]{data: state.Data, coverageEnd: state.CoverageEndDate, refreshStart: state.RefreshStartDate, refreshEnd: state.RefreshEndDate, skip: !state.Complete}, nil
	}
	var state SummaryImport
	if json.Unmarshal(data, &state) != nil || !validSummaryImport(state, SummaryImportQuery{StartDate: startDate, EndDate: endDate, MaxBatches: 1}) {
		return archiveSnapshot[DailySummary]{}, ErrImportState
	}
	start, _ := parseDate(startDate)
	return archiveSnapshot[DailySummary]{data: state.Data, coverageEnd: start.AddDate(0, 0, state.ProcessedDays-1).Format(time.DateOnly), skip: state.ProcessedDays == 0}, nil
}
