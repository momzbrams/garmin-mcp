package garmin

import (
	"context"
	"encoding/json"
	"time"
)

func importedSnapshot[T any](items []T, startDate string, days int) archiveSnapshot[T] {
	start, _ := parseDate(startDate)
	return archiveSnapshot[T]{data: items, coverageEnd: start.AddDate(0, 0, days-1).Format(time.DateOnly), skip: days == 0}
}

func refreshedSnapshot[T any](items []T, coverageEnd, refreshStart, refreshEnd string, complete bool) archiveSnapshot[T] {
	return archiveSnapshot[T]{data: items, coverageEnd: coverageEnd, refreshStart: refreshStart, refreshEnd: refreshEnd, skip: !complete}
}

func (c *Client) ArchivedHRV(ctx context.Context, startDate, endDate string) (map[string][]HRV, error) {
	return archivedRows(ctx, c, startDate, endDate, "hrv-import-v1", "hrv-refresh-v1", false, decodeHRVArchive, func(item HRV) string { return item.Summary.CalendarDate })
}

func decodeHRVArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[HRV], error) {
	if refresh {
		var state HRVRefresh
		if json.Unmarshal(data, &state) != nil || !validHRVRefresh(state, HRVRefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[HRV]{}, ErrImportState
		}
		return refreshedSnapshot(state.Data, state.CoverageEndDate, state.RefreshStartDate, state.RefreshEndDate, state.Complete), nil
	}
	var state HRVImport
	if json.Unmarshal(data, &state) != nil || !validHRVImport(state, HRVImportQuery{StartDate: startDate, EndDate: endDate}) {
		return archiveSnapshot[HRV]{}, ErrImportState
	}
	return importedSnapshot(state.Data, startDate, state.ProcessedDays), nil
}

func (c *Client) ArchivedBodyBattery(ctx context.Context, startDate, endDate string) (map[string][]BodyBatteryReport, error) {
	return archivedRows(ctx, c, startDate, endDate, "body-battery-import-v1", "body-battery-refresh-v1", false, decodeBodyBatteryArchive, func(item BodyBatteryReport) string { return item.Date })
}

func decodeBodyBatteryArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[BodyBatteryReport], error) {
	if refresh {
		var state BodyBatteryRefresh
		if json.Unmarshal(data, &state) != nil || !validBodyBatteryRefresh(state, BodyBatteryRefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[BodyBatteryReport]{}, ErrImportState
		}
		return refreshedSnapshot(state.Data, state.CoverageEndDate, state.RefreshStartDate, state.RefreshEndDate, state.Complete), nil
	}
	var state BodyBatteryImport
	if json.Unmarshal(data, &state) != nil || !validBodyBatteryImport(state, BodyBatteryImportQuery{StartDate: startDate, EndDate: endDate}) {
		return archiveSnapshot[BodyBatteryReport]{}, ErrImportState
	}
	return importedSnapshot(state.Data, startDate, state.ProcessedDays), nil
}

func (c *Client) ArchivedStress(ctx context.Context, startDate, endDate string) (map[string][]StressSummary, error) {
	return archivedRows(ctx, c, startDate, endDate, "stress-import-v1", "stress-refresh-v1", false, decodeStressArchive, func(item StressSummary) string { return item.CalendarDate })
}

func decodeStressArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[StressSummary], error) {
	if refresh {
		var state StressRefresh
		if json.Unmarshal(data, &state) != nil || !validStressRefresh(state, StressRefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[StressSummary]{}, ErrImportState
		}
		return refreshedSnapshot(state.Data, state.CoverageEndDate, state.RefreshStartDate, state.RefreshEndDate, state.Complete), nil
	}
	var state StressImport
	if json.Unmarshal(data, &state) != nil || !validStressImport(state, StressImportQuery{StartDate: startDate, EndDate: endDate}) {
		return archiveSnapshot[StressSummary]{}, ErrImportState
	}
	return importedSnapshot(state.Data, startDate, state.ProcessedDays), nil
}

func (c *Client) ArchivedHeartRate(ctx context.Context, startDate, endDate string) (map[string][]HeartRate, error) {
	return archivedRows(ctx, c, startDate, endDate, "heart-rate-import-v1", "heart-rate-refresh-v1", false, decodeHeartRateArchive, func(item HeartRate) string { return item.CalendarDate.LocalDate })
}

func decodeHeartRateArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[HeartRate], error) {
	if refresh {
		var state HeartRateRefresh
		if json.Unmarshal(data, &state) != nil || !validHeartRateRefresh(state, HeartRateRefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[HeartRate]{}, ErrImportState
		}
		return refreshedSnapshot(state.Data, state.CoverageEndDate, state.RefreshStartDate, state.RefreshEndDate, state.Complete), nil
	}
	var state HeartRateImport
	if json.Unmarshal(data, &state) != nil || !validHeartRateImport(state, HeartRateImportQuery{StartDate: startDate, EndDate: endDate}) {
		return archiveSnapshot[HeartRate]{}, ErrImportState
	}
	return importedSnapshot(state.Data, startDate, state.ProcessedDays), nil
}

func (c *Client) ArchivedSpO2(ctx context.Context, startDate, endDate string) (map[string][]SpO2, error) {
	return archivedRows(ctx, c, startDate, endDate, "spo2-import-v1", "spo2-refresh-v1", false, decodeSpO2Archive, func(item SpO2) string { return item.CalendarDate })
}

func decodeSpO2Archive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[SpO2], error) {
	if refresh {
		var state SpO2Refresh
		if json.Unmarshal(data, &state) != nil || !validSpO2Refresh(state, SpO2RefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[SpO2]{}, ErrImportState
		}
		return refreshedSnapshot(state.Data, state.CoverageEndDate, state.RefreshStartDate, state.RefreshEndDate, state.Complete), nil
	}
	var state SpO2Import
	if json.Unmarshal(data, &state) != nil || !validSpO2Import(state, SpO2ImportQuery{StartDate: startDate, EndDate: endDate}) {
		return archiveSnapshot[SpO2]{}, ErrImportState
	}
	return importedSnapshot(state.Data, startDate, state.ProcessedDays), nil
}

func (c *Client) ArchivedWeight(ctx context.Context, startDate, endDate string) (map[string][]WeightEntry, error) {
	return archivedRows(ctx, c, startDate, endDate, "weight-import-v1", "weight-refresh-v1", false, decodeWeightArchive, func(item WeightEntry) string { return item.CalendarDate })
}

func decodeWeightArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[WeightEntry], error) {
	if refresh {
		var state WeightRefresh
		if json.Unmarshal(data, &state) != nil || !validWeightRefresh(state, WeightRefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[WeightEntry]{}, ErrImportState
		}
		return refreshedSnapshot(state.Data, state.CoverageEndDate, state.RefreshStartDate, state.RefreshEndDate, state.Complete), nil
	}
	var state WeightImport
	if json.Unmarshal(data, &state) != nil || !validWeightImport(state, WeightImportQuery{StartDate: startDate, EndDate: endDate}) {
		return archiveSnapshot[WeightEntry]{}, ErrImportState
	}
	return importedSnapshot(state.Data, startDate, state.ProcessedDays), nil
}

func (c *Client) ArchivedVO2Max(ctx context.Context, startDate, endDate string) (map[string][]VO2MaxSummary, error) {
	return archivedRows(ctx, c, startDate, endDate, "vo2-max-import-v1", "vo2-max-refresh-v1", false, decodeVO2MaxArchive, func(item VO2MaxSummary) string { date, _ := vo2MaxImportDate(item); return date })
}

func decodeVO2MaxArchive(data []byte, startDate, endDate string, refresh bool) (archiveSnapshot[VO2MaxSummary], error) {
	if refresh {
		var state VO2MaxRefresh
		if json.Unmarshal(data, &state) != nil || !validVO2MaxRefresh(state, VO2MaxRefreshQuery{StartDate: startDate, EndDate: endDate}) {
			return archiveSnapshot[VO2MaxSummary]{}, ErrImportState
		}
		return refreshedSnapshot(state.Data, state.CoverageEndDate, state.RefreshStartDate, state.RefreshEndDate, state.Complete), nil
	}
	var state VO2MaxImport
	if json.Unmarshal(data, &state) != nil || !validVO2MaxImport(state, VO2MaxImportQuery{StartDate: startDate, EndDate: endDate}) {
		return archiveSnapshot[VO2MaxSummary]{}, ErrImportState
	}
	return importedSnapshot(state.Data, startDate, state.ProcessedDays), nil
}
