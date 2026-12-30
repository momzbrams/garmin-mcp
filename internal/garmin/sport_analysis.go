package garmin

import (
	"context"
	"encoding/json"
	"strings"
)

// ActivityCalendarDate requires the identity and local date needed for
// deduplication and aggregation. Search and import retain their more permissive contracts.
func ActivityCalendarDate(item Activity, startDate, endDate string) (string, error) {
	if item.ActivityID == nil || item.StartTimeLocal == "" || !validActivity(item, startDate, endDate) {
		return "", ErrInvalidResponse
	}
	date, _, _ := strings.Cut(item.StartTimeLocal, " ")
	return date, nil
}

// ArchivedActivities uses finished import windows and completed refresh catalogs.
// A checkpoint for an in-progress page sequence cannot cover its current window.
func (c *Client) ArchivedActivities(ctx context.Context, startDate, endDate string) (map[string][]Activity, error) {
	return archivedRows(ctx, c, startDate, endDate, "activity-range-import-v1", "activity-refresh-v1", true, decodeSportArchive, func(item Activity) string {
		date, _, _ := strings.Cut(item.StartTimeLocal, " ")
		return date
	})
}

func decodeSportArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[Activity], error) {
	if refresh {
		var state ActivityRefresh
		if json.Unmarshal(data, &state) != nil || !validActivityRefresh(state, ActivityRefreshQuery{
			StartDate: startDate, EndDate: endDate, PageSize: state.PageSize,
		}) {
			return archiveSnapshot[Activity]{}, ErrImportState
		}
		return refreshedSnapshot(state.Activities, state.CoverageEndDate, state.RefreshStartDate, state.RefreshEndDate, state.Complete), nil
	}
	var state ActivityRangeImport
	if json.Unmarshal(data, &state) != nil || !validActivityRangeImport(state, ActivityRangeImportQuery{
		StartDate: startDate, EndDate: endDate, PageSize: state.PageSize,
	}) {
		return archiveSnapshot[Activity]{}, ErrImportState
	}
	return importedSnapshot(state.Activities, startDate, state.ProcessedDays), nil
}
