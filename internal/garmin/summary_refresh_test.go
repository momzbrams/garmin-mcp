package garmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func summaryRefreshQuery() SummaryRefreshQuery {
	return SummaryRefreshQuery{StartDate: "2024-02-27", EndDate: "2024-02-28", RefreshStartDate: "2024-02-27", RefreshEndDate: "2024-03-01", Revision: 1, MaxBatches: 20}
}
func summaryRefreshKey(c *Client, q SummaryRefreshQuery) string {
	return c.cache.key(cacheRequest{"daily-summary-refresh-v1", q.StartDate, q.EndDate})
}
func seedSummaryRefreshSource(t *testing.T, c *Client, q SummaryRefreshQuery, items ...DailySummary) string {
	t.Helper()
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	state := SummaryImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: int(end.Sub(start)/(24*time.Hour)) + 1, Complete: true, Data: append([]DailySummary{}, items...)}
	key := c.cache.key(cacheRequest{"daily-summary-import-v1", q.StartDate, q.EndDate})
	data, _ := json.Marshal(state)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestSummaryRefreshRevisionsUpsertsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := summaryRefreshQuery()
	var phase atomic.Int32
	var requests [][2]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		date := r.URL.Query().Get("calendarDate")
		if r.URL.Path != "/usersummary-service/usersummary/daily" || len(r.URL.Query()) != 1 {
			t.Error("incorrect daily summary request")
		}
		requests = append(requests, [2]string{fmt.Sprint(phase.Load()), date})
		if phase.Load() == 0 {
			fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":100}`, date)
			return
		}
		switch date {
		case "2024-02-27":
			fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":200,"activeKilocalories":null}`, date)
		case "2024-02-28":
			if phase.Load() == 2 {
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":60}`, date)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
		case "2024-02-29":
			fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0,"totalKilocalories":2000.25,"activeKilocalories":0,"gps":{"latitude":45},"userProfileId":123,"description":"private"}`, date)
		case "2024-03-01":
			fmt.Fprint(w, `null`)
		default:
			t.Error("unexpected day")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	a, b := int64(100), int64(30)
	oldCalories := 1800.5
	source := seedSummaryRefreshSource(t, client, q, DailySummary{CalendarDate: q.StartDate, TotalSteps: &a, TotalKilocalories: &oldCalories}, DailySummary{CalendarDate: q.EndDate, TotalSteps: &b})
	original, _ := os.ReadFile(source)
	if _, err := client.DailySummary(context.Background(), q.StartDate); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	q.MaxBatches = 1
	state, err := client.RefreshDailySummaryHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 || state.Updated != 1 || state.Added != 0 || *state.Data[0].TotalSteps != 200 || state.Data[0].TotalKilocalories != nil {
		t.Fatalf("first day: %+v %v", state, err)
	}
	other := q
	other.Revision = 2
	if _, err := client.RefreshDailySummaryHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("unfinished revision replaced")
	}
	other = q
	other.RefreshEndDate = "2024-03-02"
	if _, err := client.RefreshDailySummaryHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("changed resume bounds accepted")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("source modified")
	}
	*state.Data[0].TotalSteps = 999
	state.SeenDates[0] = "2023-01-01"
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.RefreshDailySummaryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 4 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 3 || len(state.SeenDates) != 2 || *state.Data[0].TotalSteps != 200 || *state.Data[1].TotalSteps != 30 || *state.Data[2].TotalSteps != 0 || *state.Data[2].TotalKilocalories != 2000.25 || *state.Data[2].ActiveKilocalories != 0 {
		t.Fatalf("resume: %+v %v", state, err)
	}
	if _, err := resumed.RefreshDailySummaryHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshDailySummaryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 0 || state.Updated != 1 || len(state.SeenDates)-state.Updated != 2 || len(state.Data) != 3 || *state.Data[1].TotalSteps != 60 {
		t.Fatalf("fresh revision: %+v %v", state, err)
	}
	for _, rev := range []int64{1, 4} {
		other = q
		other.Revision = rev
		if _, err := resumed.RefreshDailySummaryHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
			t.Fatal("old/skipped revision accepted")
		}
	}
	q.Revision = 3
	q.RefreshEndDate = q.StartDate
	state, err = resumed.RefreshDailySummaryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.CoverageEndDate != "2024-03-01" || len(state.Data) != 3 || state.Updated != 0 || !validSummaryRefresh(state, q) {
		t.Fatal("old correction lost newer dates")
	}
	want := [][2]string{{"0", "2024-02-27"}, {"1", "2024-02-27"}, {"1", "2024-02-28"}, {"1", "2024-02-29"}, {"1", "2024-03-01"}, {"2", "2024-02-27"}, {"2", "2024-02-28"}, {"2", "2024-02-29"}, {"2", "2024-03-01"}, {"2", "2024-02-27"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("freshness/targeted requests: %v", requests)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed refresh fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.RefreshDailySummaryHistory(context.Background(), q)
	if err != nil || !state.Complete || exchanges.Load() != 0 {
		t.Fatal("completed refresh not durable")
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private catalog")
		}
		body, _ := os.ReadFile(path)
		for _, word := range []string{"gps", "latitude", "userProfileId", "description", "private"} {
			if strings.Contains(string(body), word) {
				t.Fatalf("private field retained: %s", word)
			}
		}
	}
}

func TestSummaryRefreshFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "wrong-type", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			q := summaryRefreshQuery()
			q.RefreshEndDate = "2024-02-29"
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checkpoint string
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := r.URL.Query().Get("calendarDate")
				if date == q.StartDate {
					fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0}`, date)
					return
				}
				switch failure {
				case "403":
					w.WriteHeader(http.StatusForbidden)
				case "429":
					w.Header().Set("Retry-After", "3600")
					w.WriteHeader(http.StatusTooManyRequests)
				case "json":
					fmt.Fprint(w, `{`)
				case "missing-date":
					fmt.Fprint(w, `{"totalSteps":300}`)
				case "wrong-date":
					fmt.Fprintf(w, `{"calendarDate":%q}`, q.StartDate)
				case "wrong-type":
					fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":"private"}`, date)
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0}`, date)
				}
			}, Config{CacheDir: dir})
			old := int64(100)
			seedSummaryRefreshSource(t, client, q, DailySummary{CalendarDate: q.StartDate, TotalSteps: &old})
			checkpoint = filepath.Join(dir, summaryRefreshKey(client, q)+".json")
			state, err := client.RefreshDailySummaryHistory(ctx, q)
			if err == nil || state.Complete || state.ProcessedDays != 1 || state.Updated != 1 || state.Added != 0 || len(state.Data) != 1 {
				t.Fatalf("failure advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := r.URL.Query().Get("calendarDate")
				if date == q.StartDate {
					t.Error("committed day repeated")
				}
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0}`, date)
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshDailySummaryHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 3 || state.Added != 2 || state.Updated != 1 || len(state.Data) != 3 || !validSummaryRefresh(state, q) {
				t.Fatalf("resume: %+v %v", state, err)
			}
			want := int32(4)
			if failure == "storage" {
				want = 3
			}
			if reads.Load() != want {
				t.Fatalf("replay requests %d want %d", reads.Load(), want)
			}
		})
	}
}

func TestSummaryRefreshValidationSourcesIsolationAndConcurrency(t *testing.T) {
	t.Parallel()
	q := summaryRefreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.WriteHeader(http.StatusNoContent) }, Config{CacheDir: dir})
	for _, edit := range []func(*SummaryRefreshQuery){func(q *SummaryRefreshQuery) { q.Revision = 0 }, func(q *SummaryRefreshQuery) { q.MaxBatches = 0 }, func(q *SummaryRefreshQuery) { q.MaxBatches = 21 }, func(q *SummaryRefreshQuery) { q.RefreshStartDate = "2023-12-31" }, func(q *SummaryRefreshQuery) { q.RefreshEndDate = "2024-02-30" }, func(q *SummaryRefreshQuery) { q.RefreshEndDate = "9999-12-31" }, func(q *SummaryRefreshQuery) { q.EndDate = "2023-12-31" }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshDailySummaryHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid refresh accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshDailySummaryHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled/invalid refresh fetched")
	}
	if _, err := client.RefreshDailySummaryHistory(context.Background(), q); !errors.Is(err, ErrSummaryRefreshSource) {
		t.Fatal("missing source accepted")
	}
	source := seedSummaryRefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshDailySummaryHistory(context.Background(), q)
			if err != nil || !state.Complete || state.Data == nil {
				t.Errorf("concurrent refresh: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 4 {
		t.Fatal("concurrent refresh repeated windows")
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("isolated refresh fetched") }, cfg)
		if _, err := other.RefreshDailySummaryHistory(context.Background(), q); !errors.Is(err, ErrSummaryRefreshSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	other := q
	other.EndDate = "2024-02-27"
	if _, err := client.RefreshDailySummaryHistory(context.Background(), other); !errors.Is(err, ErrSummaryRefreshSource) {
		t.Fatal("source-range isolation failed")
	}
	checkpoint := filepath.Join(dir, summaryRefreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	other = q
	other.Revision = 2
	if _, err := client.RefreshDailySummaryHistory(context.Background(), other); err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	state, err := client.RefreshDailySummaryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Revision != 1 {
		t.Fatal("failed revision reset changed progress")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete SummaryImport
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.Complete = false
	incomplete.ProcessedDays = 0
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshDailySummaryHistory(context.Background(), q); !errors.Is(err, ErrSummaryRefreshSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshDailySummaryHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshDailySummaryHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.RefreshDailySummaryHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestSummaryRefreshCorruptionAndDateBounds(t *testing.T) {
	t.Parallel()
	q := summaryRefreshQuery()
	for _, failure := range []string{"envelope", "duplicate-date", "missing-date", "seen", "cursor", "counter", "complete", "revision", "coverage", "future-seen", "nil-data", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt catalog fetched") }, Config{CacheDir: dir})
			state := SummaryRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.RefreshEndDate, Revision: 1, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, ProcessedDays: 1, SeenDates: []string{"2024-02-27"}, Updated: 1, Data: []DailySummary{{CalendarDate: "2024-02-27"}}}
			switch failure {
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].CalendarDate = ""
			case "seen":
				state.SeenDates = []string{"2024-02-28"}
			case "cursor":
				state.ProcessedDays = 5
			case "counter":
				state.Added = 1
			case "complete":
				state.Complete = true
			case "revision":
				state.Revision = 0
			case "coverage":
				state.CoverageEndDate = "2024-02-27"
			case "future-seen":
				state.SeenDates[0] = "2024-02-29"
				state.Data[0].CalendarDate = "2024-02-29"
			case "nil-data":
				state.Data = nil
			}
			key := summaryRefreshKey(client, q)
			data, _ := json.Marshal(state)
			if err := client.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: client.now(), Data: data}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, key+".json")
			if failure == "envelope" {
				os.WriteFile(path, []byte(`{`), 0600)
			}
			if failure == "symlink" {
				os.Remove(path)
				os.Symlink(filepath.Join(t.TempDir(), "outside"), path)
			}
			if _, err := client.RefreshDailySummaryHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt state accepted: %v", err)
			}
		})
	}
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2026-12-31", "2027-01-01"}, {"9999-12-31", "9999-12-31"}} {
		own := SummaryRefreshQuery{StartDate: dates[0], EndDate: dates[1], RefreshStartDate: dates[0], RefreshEndDate: dates[1], Revision: 1, MaxBatches: 20}
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0}`, r.URL.Query().Get("calendarDate"))
		}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
		seedSummaryRefreshSource(t, client, own)
		state, err := client.RefreshDailySummaryHistory(context.Background(), own)
		if err != nil || !state.Complete || len(state.Data) != state.ProcessedDays || !validSummaryRefresh(state, own) {
			t.Fatalf("boundary refresh failed: %v", err)
		}
		if _, err := client.RefreshDailySummaryHistory(context.Background(), own); err != nil {
			t.Fatal(err)
		}
	}
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `null`) }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate(q.StartDate)
	q.RefreshEndDate = start.AddDate(0, 0, MaxSummaryImportDays-1).Format(time.DateOnly)
	q.MaxBatches = 1
	seedSummaryRefreshSource(t, client, q)
	state, err := client.RefreshDailySummaryHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 {
		t.Fatal("maximum range or batch budget failed")
	}
	q.RefreshEndDate = start.AddDate(0, 0, MaxSummaryImportDays).Format(time.DateOnly)
	if _, err := client.RefreshDailySummaryHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) {
		t.Fatal("coverage limit accepted")
	}
}
