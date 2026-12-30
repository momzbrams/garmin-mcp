package garmin

import (
	"context"
	"encoding/json"
	"time"
)

// ArchivedSleepSummaries uses the same scoped snapshot selection as summaries.
// Only committed import dates or completed refresh catalogs establish coverage.
func (c *Client) ArchivedSleepSummaries(ctx context.Context, startDate, endDate string) (map[string]*Sleep, error) {
	return archivedMeasurements(ctx, c, startDate, endDate, "sleep-import-v1", "sleep-refresh-v1", decodeSleepArchive, func(item Sleep) string { return item.CalendarDate })
}

func decodeSleepArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[Sleep], error) {
	if refresh {
		var state SleepRefresh
		if json.Unmarshal(data, &state) != nil || !validSleepRefresh(state, SleepRefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[Sleep]{}, ErrImportState
		}
		return archiveSnapshot[Sleep]{data: state.Data, coverageEnd: state.CoverageEndDate, refreshStart: state.RefreshStartDate, refreshEnd: state.RefreshEndDate, skip: !state.Complete}, nil
	}
	var state SleepImport
	if json.Unmarshal(data, &state) != nil || !validSleepImport(state, SleepImportQuery{StartDate: startDate, EndDate: endDate, MaxBatches: 1}) {
		return archiveSnapshot[Sleep]{}, ErrImportState
	}
	start, _ := parseDate(startDate)
	return archiveSnapshot[Sleep]{data: state.Data, coverageEnd: start.AddDate(0, 0, state.ProcessedDays-1).Format(time.DateOnly), skip: state.ProcessedDays == 0}, nil
}
