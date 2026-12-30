package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

func saveAnalysisImport(t *testing.T, c *Client, state SummaryImport, fetched time.Time) string {
	t.Helper()
	key := c.cache.key(cacheRequest{"daily-summary-import-v1", state.StartDate, state.EndDate})
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: fetched, Data: data}); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestArchivedSummariesCommittedCoverageRestartAndIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	handler := func(http.ResponseWriter, *http.Request) { t.Error("archive lookup used network") }
	c, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	steps := int64(0)
	old := c.now().AddDate(-2, 0, 0)
	saveAnalysisImport(t, c, SummaryImport{StartDate: "2024-02-28", EndDate: "2024-03-02", ProcessedDays: 3, Data: []DailySummary{
		{CalendarDate: "2024-02-28", TotalSteps: &steps}, {CalendarDate: "2024-02-29"},
	}}, old)
	// A different archive type with the same bounds must never be considered.
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: c.cache.key(cacheRequest{"sleep-import-v1", "2024-02-28", "2024-03-02"}), FetchedAt: old, Data: json.RawMessage(`{"start_date":"2024-02-28","end_date":"2024-03-02","processed_days":99}`)}); err != nil {
		t.Fatal(err)
	}
	check := func(client *Client) {
		t.Helper()
		got, err := client.ArchivedDailySummaries(context.Background(), "2024-02-27", "2024-03-03")
		if err != nil || len(got) != 3 || got["2024-02-28"] == nil || *got["2024-02-28"].TotalSteps != 0 || got["2024-02-29"] == nil {
			t.Fatalf("wrong snapshot: %+v %v", got, err)
		}
		if missing, found := got["2024-03-01"]; !found || missing != nil {
			t.Fatal("processed absence lost")
		}
		if _, found := got["2024-03-02"]; found {
			t.Fatal("unprocessed date marked absent")
		}
		*got["2024-02-28"].TotalSteps = 999
	}
	check(c)
	check(c)
	restarted, auth := newTestClientConfig(t, handler, Config{CacheDir: dir})
	check(restarted)
	if exchanges.Load() != 0 || auth.Load() != 0 {
		t.Fatal("archive authenticated")
	}
	for _, cfg := range []Config{{APIKey: "another-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		got, err := other.ArchivedDailySummaries(context.Background(), "2024-02-28", "2024-03-02")
		if err != nil || len(got) != 0 {
			t.Fatal("archive crossed owner or region")
		}
	}
}

func TestArchivedSummariesRefreshPriorityGapsAndOverlap(t *testing.T) {
	c, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network") }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	ctx := context.Background()
	old, newer := c.now().Add(-time.Hour), c.now()
	one, two, three := int64(1), int64(2), int64(3)
	source := SummaryImport{StartDate: "2024-02-28", EndDate: "2024-02-29", ProcessedDays: 2, Complete: true, Data: []DailySummary{{CalendarDate: "2024-02-28", TotalSteps: &one}}}
	saveAnalysisImport(t, c, source, old)
	// A newer, overlapping import wins until a completed refresh exists.
	saveAnalysisImport(t, c, SummaryImport{StartDate: "2024-02-27", EndDate: "2024-02-29", ProcessedDays: 3, Complete: true, Data: []DailySummary{{CalendarDate: "2024-02-28", TotalSteps: &two}}}, newer)
	got, err := c.ArchivedDailySummaries(ctx, "2024-02-28", "2024-03-05")
	if err != nil || *got["2024-02-28"].TotalSteps != 2 {
		t.Fatal("newest import not selected", err)
	}
	refresh := SummaryRefresh{StartDate: source.StartDate, EndDate: source.EndDate, CoverageEndDate: "2024-03-05", Revision: 1, RefreshStartDate: "2024-03-04", RefreshEndDate: "2024-03-05", ProcessedDays: 1, SeenDates: []string{}, Data: []DailySummary{{CalendarDate: "2024-02-28", TotalSteps: &three}}}
	key := c.cache.key(cacheRequest{"daily-summary-refresh-v1", source.StartDate, source.EndDate})
	if err := c.saveSummaryRefresh(ctx, key, refresh); err != nil {
		t.Fatal(err)
	}
	got, err = c.ArchivedDailySummaries(ctx, "2024-02-28", "2024-03-05")
	if err != nil || *got["2024-02-28"].TotalSteps != 2 {
		t.Fatal("incomplete catalog was used", err)
	}
	refresh.Complete, refresh.ProcessedDays = true, 2
	if err := c.saveSummaryRefresh(ctx, key, refresh); err != nil {
		t.Fatal(err)
	}
	got, err = c.ArchivedDailySummaries(ctx, "2024-02-28", "2024-03-05")
	if err != nil || *got["2024-02-28"].TotalSteps != 3 {
		t.Fatal("refresh not preferred", err)
	}
	for _, date := range []string{"2024-02-29", "2024-03-04", "2024-03-05"} {
		if v, ok := got[date]; !ok || v != nil {
			t.Fatal("known absence lost", date)
		}
	}
	for _, date := range []string{"2024-03-01", "2024-03-02", "2024-03-03"} {
		if _, ok := got[date]; ok {
			t.Fatal("gap became known absence", date)
		}
	}
	// Arbitrarily distant comparison dates remain supported.
	if _, err := c.ArchivedDailySummaries(ctx, "0000-01-01", "9999-12-31"); err != nil {
		t.Fatal(err)
	}
}

func TestArchivedSummariesValidationCancellationAndCorruption(t *testing.T) {
	c, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network") }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	for _, dates := range [][2]string{{"bad", "2024-02-29"}, {"2024-02-29", "bad"}, {"2024-03-01", "2024-02-29"}} {
		if _, err := c.ArchivedDailySummaries(context.Background(), dates[0], dates[1]); err == nil {
			t.Fatal("invalid range accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ArchivedDailySummaries(ctx, "2024-02-28", "2024-02-29"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	saveAnalysisImport(t, c, SummaryImport{StartDate: "2024-02-28", EndDate: "2024-02-29", ProcessedDays: 3, Complete: true, Data: []DailySummary{}}, c.now())
	if _, err := c.ArchivedDailySummaries(context.Background(), "2024-02-28", "2024-02-29"); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt archive accepted", err)
	}
}

func TestArchivedSummariesIgnoreDisjointInvalidCheckpoints(t *testing.T) {
	c, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network") }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	ctx := context.Background()
	const date = "2024-02-29"
	for _, bounds := range [][2]string{{"2020-01-01", "2020-01-02"}, {"2025-01-01", "2025-01-02"}} {
		saveAnalysisImport(t, c, SummaryImport{StartDate: bounds[0], EndDate: bounds[1], ProcessedDays: 3, Complete: true, Data: []DailySummary{}}, c.now())
	}
	// A refresh can extend a source range forward, so only a later start
	// safely excludes it without knowing the catalog's coverage end.
	if err := c.saveSummaryRefresh(ctx, c.cache.key(cacheRequest{"daily-summary-refresh-v1", "2025-01-01", "2025-01-02"}), SummaryRefresh{
		StartDate: "2025-01-01", EndDate: "2025-01-02",
	}); err != nil {
		t.Fatal(err)
	}
	saveAnalysisImport(t, c, SummaryImport{StartDate: date, EndDate: date, ProcessedDays: 1, Complete: true,
		Data: []DailySummary{{CalendarDate: date, TotalSteps: new(int64(1234))}}}, c.now())

	rows, err := c.ArchivedDailySummaries(ctx, date, date)
	if err != nil || len(rows) != 1 || rows[date] == nil || *rows[date].TotalSteps != 1234 {
		t.Fatalf("unrelated archive prevented reading the requested date: %v", err)
	}
}
