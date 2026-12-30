package garmin

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
)

func savePeriodArchive(t *testing.T, client *Client, req cacheRequest, checkpoint any) {
	t.Helper()
	data, err := json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	key := client.cache.key(req)
	if err := client.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: client.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
}

func TestArchivedWeightAnalysisRetainsSameDayEntries(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "cache")
	handler := func(http.ResponseWriter, *http.Request) { t.Error("archive attempted a network read") }
	c, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	const start, end, refreshed = "2024-02-28", "2024-02-29", "2024-03-03"
	savePeriodArchive(t, c, cacheRequest{"weight-import-v1", start, end}, WeightImport{
		StartDate: start, EndDate: end, Data: []WeightEntry{{CalendarDate: end, Weight: new(50.0)}}, Complete: true, ProcessedDays: 2,
	})
	refresh := WeightRefresh{
		StartDate: start, EndDate: end, CoverageEndDate: refreshed, RefreshStartDate: refreshed, RefreshEndDate: refreshed,
		Revision: 1, SeenDates: []string{}, Data: []WeightEntry{{CalendarDate: end, Weight: new(0.0)}, {CalendarDate: end, Weight: new(80.0)}},
	}
	req := cacheRequest{"weight-refresh-v1", start, end}
	savePeriodArchive(t, c, req, refresh)
	rows, err := c.ArchivedWeight(ctx, start, refreshed)
	if err != nil || len(rows) != 2 || len(rows[end]) != 1 || *rows[end][0].Weight != 50 {
		t.Fatalf("incomplete weight refresh supplanted the import: %v %v", rows, err)
	}
	refresh.Complete, refresh.ProcessedDays = true, 1
	savePeriodArchive(t, c, req, refresh)
	rows, err = c.ArchivedWeight(ctx, start, refreshed)
	if err != nil || len(rows) != 3 || len(rows[end]) != 2 || *rows[end][0].Weight != 0 || *rows[end][1].Weight != 80 {
		t.Fatalf("completed refresh lost same-day weight entries or coverage: %v %v", rows, err)
	}
	if items, ok := rows[refreshed]; !ok || len(items) != 0 {
		t.Fatal("empty refresh date not covered")
	}
	if _, ok := rows["2024-03-01"]; ok {
		t.Fatal("refresh incorrectly established absence in a gap")
	}
	other, _ := newTestClientConfig(t, handler, Config{CacheDir: dir, APIKey: "different-synthetic-key"})
	if items, err := other.ArchivedWeight(ctx, start, refreshed); err != nil || len(items) != 0 {
		t.Fatal("weight archive leaked across owners")
	}
}

func TestArchivedSportAnalysisRequiresCompletedWindows(t *testing.T) {
	c, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("archive attempted a network read") }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	ctx := context.Background()
	const start, lastFinished, end, gap, renewed = "2024-01-01", "2024-12-31", "2025-01-01", "2025-01-02", "2025-01-03"
	first := Activity{ActivityID: new(int64(1)), StartTimeLocal: lastFinished + " 11:00:00"}
	second := Activity{ActivityID: new(int64(2)), StartTimeLocal: end + " 10:00:00"}
	savePeriodArchive(t, c, cacheRequest{"activity-range-import-v1:2", start, end}, ActivityRangeImport{
		StartDate: start, EndDate: end, PageSize: 2, ProcessedDays: 366, RawRows: 2, NextStart: 1, Activities: []Activity{first, second},
	})
	rows, err := c.ArchivedActivities(ctx, lastFinished, end)
	if err != nil || len(rows) != 1 || len(rows[lastFinished]) != 1 || *rows[lastFinished][0].ActivityID != 1 {
		t.Fatalf("partially paginated days were counted: %+v %v", rows, err)
	}
	gapActivity := Activity{ActivityID: new(int64(3)), StartTimeLocal: gap + " 11:00:00"}
	first.Duration = new(400.0)
	savePeriodArchive(t, c, cacheRequest{"activity-refresh-v1:99", start, end}, ActivityRefresh{
		StartDate: start, EndDate: end, CoverageEndDate: renewed, PageSize: 99, Revision: 2,
		RefreshStartDate: renewed, RefreshEndDate: renewed, Complete: true,
		SeenIDs: []int64{}, Activities: []Activity{first, second, gapActivity},
	})
	rows, err = c.ArchivedActivities(ctx, lastFinished, renewed)
	if err != nil || len(rows) != 3 || len(rows[lastFinished]) != 1 || rows[lastFinished][0].Duration == nil || *rows[lastFinished][0].Duration != 400 ||
		len(rows[end]) != 1 || len(rows[renewed]) != 0 {
		t.Fatalf("activity refresh did not take precedence or cover its current window: %+v %v", rows, err)
	}
	if _, covered := rows[gap]; covered {
		t.Fatal("an activity in a gap was treated as proof of complete coverage")
	}
}
