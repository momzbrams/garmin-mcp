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

func TestArchivedSleepSnapshotsAndIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cache")
	handler := func(http.ResponseWriter, *http.Request) { t.Error("archive used network") }
	c, auth := newTestClientConfig(t, handler, Config{CacheDir: dir})
	ctx := context.Background()
	zero := int64(0)
	state := SleepImport{StartDate: "2024-02-01", EndDate: "2024-03-03", ProcessedDays: 31, Data: []Sleep{{CalendarDate: "2024-02-29", SleepTimeSeconds: &zero}}}
	key := c.cache.key(cacheRequest{"sleep-import-v1", state.StartDate, state.EndDate})
	data, _ := json.Marshal(state)
	if err := c.cache.save(ctx, cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now().AddDate(-2, 0, 0), Data: data}); err != nil {
		t.Fatal(err)
	}
	check := func(client *Client) {
		t.Helper()
		out, err := client.ArchivedSleepSummaries(ctx, "2024-02-28", "2024-03-03")
		if err != nil || len(out) != 4 || out["2024-02-29"] == nil || *out["2024-02-29"].SleepTimeSeconds != 0 {
			t.Fatal("wrong partial snapshot", out, err)
		}
		if value, ok := out["2024-03-02"]; !ok || value != nil {
			t.Fatal("committed absence lost")
		}
		if _, ok := out["2024-03-03"]; ok {
			t.Fatal("unprocessed date marked absent")
		}
		*out["2024-02-29"].SleepTimeSeconds = 123
	}
	check(c)
	check(c)
	restarted, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	check(restarted)
	if auth.Load() != 0 || exchanges.Load() != 0 {
		t.Fatal("archive authenticated")
	}
	for _, cfg := range []Config{{APIKey: "another-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		out, err := other.ArchivedSleepSummaries(ctx, "2024-02-28", "2024-03-03")
		if err != nil || len(out) != 0 {
			t.Fatal("archive crossed owner/region")
		}
	}
	// A summary archive under the same bounds cannot become sleep measurements.
	summaryClient, _ := newTestClientConfig(t, handler, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	saveAnalysisImport(t, summaryClient, SummaryImport{StartDate: "2024-02-29", EndDate: "2024-02-29", ProcessedDays: 1, Complete: true, Data: []DailySummary{{CalendarDate: "2024-02-29"}}}, summaryClient.now())
	if out, err := summaryClient.ArchivedSleepSummaries(ctx, "2024-02-29", "2024-02-29"); err != nil || len(out) != 0 {
		t.Fatal("archive crossed dataset")
	}
}

func TestArchivedSleepRefreshPriorityAndGaps(t *testing.T) {
	c, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("network") }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	q := SleepRefreshQuery{StartDate: "2024-02-28", EndDate: "2024-02-29", RefreshStartDate: "2024-03-03", RefreshEndDate: "2024-03-03", Revision: 1, MaxBatches: 1}
	one, two := int64(1), int64(2)
	seedSleepRefreshSource(t, c, q, Sleep{CalendarDate: "2024-02-29", SleepTimeSeconds: &one})
	state := SleepRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.RefreshEndDate, Revision: 1, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, SeenDates: []string{}, Data: []Sleep{{CalendarDate: "2024-02-29", SleepTimeSeconds: &two}}}
	key := sleepRefreshKey(c, q)
	if err := c.saveSleepRefresh(context.Background(), key, state); err != nil {
		t.Fatal(err)
	}
	out, err := c.ArchivedSleepSummaries(context.Background(), q.StartDate, q.RefreshEndDate)
	if err != nil || *out["2024-02-29"].SleepTimeSeconds != 1 {
		t.Fatal("incomplete refresh used", err)
	}
	state.Complete = true
	state.ProcessedDays = 1
	if err := c.saveSleepRefresh(context.Background(), key, state); err != nil {
		t.Fatal(err)
	}
	out, err = c.ArchivedSleepSummaries(context.Background(), q.StartDate, q.RefreshEndDate)
	if err != nil || *out["2024-02-29"].SleepTimeSeconds != 2 {
		t.Fatal("completed refresh not preferred", err)
	}
	for _, date := range []string{"2024-03-01", "2024-03-02"} {
		if _, ok := out[date]; ok {
			t.Fatal("gap became absence", date)
		}
	}
	if v, ok := out["2024-03-03"]; !ok || v != nil {
		t.Fatal("completed refresh absence lost")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ArchivedSleepSummaries(ctx, q.StartDate, q.EndDate); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	data, _ := json.Marshal(SleepImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: 3, Complete: true, Data: []Sleep{}})
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: c.cache.key(cacheRequest{"sleep-import-v1", q.StartDate, q.EndDate}), FetchedAt: time.Now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ArchivedSleepSummaries(context.Background(), q.StartDate, q.EndDate); !errors.Is(err, ErrImportState) {
		t.Fatal("invalid checkpoint accepted", err)
	}
}
