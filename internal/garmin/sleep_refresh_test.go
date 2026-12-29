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

func sleepRefreshQuery() SleepRefreshQuery {
	return SleepRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-01-31", RefreshStartDate: "2024-01-01", RefreshEndDate: "2024-03-03", Revision: 1, MaxBatches: 20}
}
func sleepRefreshKey(c *Client, q SleepRefreshQuery) string {
	return c.cache.key(cacheRequest{"sleep-refresh-v1", q.StartDate, q.EndDate})
}
func seedSleepRefreshSource(t *testing.T, c *Client, q SleepRefreshQuery, items ...Sleep) string {
	t.Helper()
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	state := SleepImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: int(end.Sub(start)/(24*time.Hour)) + 1, Complete: true, Data: append([]Sleep{}, items...)}
	key := c.cache.key(cacheRequest{"sleep-import-v1", q.StartDate, q.EndDate})
	data, _ := json.Marshal(state)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestSleepRefreshRevisionsUpsertsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := sleepRefreshQuery()
	var phase atomic.Int32
	var requests [][3]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		from, to := query.Get("startDate"), query.Get("endDate")
		if r.URL.Path != "/sleep-service/sleep/dailySleepSummariesByDate" || len(query) != 2 {
			t.Error("incorrect sleep request")
		}
		requests = append(requests, [3]string{fmt.Sprint(phase.Load()), from, to})
		switch phase.Load() {
		case 0:
			fmt.Fprint(w, `[{"calendarDate":"2024-01-01","sleepTimeSeconds":100}]`)
		case 1:
			switch from {
			case "2024-01-01":
				fmt.Fprint(w, `[{"calendarDate":"2024-01-31","sleepTimeSeconds":0,"averageSpO2Value":98.5,"averageRespirationValue":13.25,"gps":{"latitude":45},"userProfileId":123,"description":"private"},{"calendarDate":"2024-01-01","sleepTimeSeconds":200,"napTimeSeconds":null},{"calendarDate":"2024-01-01","sleepTimeSeconds":999}]`)
			case "2024-02-01":
				fmt.Fprint(w, `[{"calendarDate":"2024-02-29","sleepTimeSeconds":null,"deepSleepSeconds":3600},{"calendarDate":"2024-03-02","sleepTimeSeconds":300}]`)
			case "2024-03-03":
				fmt.Fprint(w, `[]`)
			default:
				t.Error("unexpected window")
			}
		case 2:
			switch from {
			case "2024-01-01":
				fmt.Fprint(w, `[{"calendarDate":"2024-01-01","sleepTimeSeconds":200},{"calendarDate":"2024-01-31","sleepTimeSeconds":60,"averageSpO2Value":null}]`)
			case "2024-02-01":
				fmt.Fprint(w, `[{"calendarDate":"2024-02-29","deepSleepSeconds":3600},{"calendarDate":"2024-03-01","sleepTimeSeconds":0}]`)
			case "2024-03-03":
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Error("unexpected second revision window")
			}
		case 3:
			fmt.Fprint(w, `null`)
		default:
			t.Error("unexpected revision")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	a, b := int64(100), int64(30)
	source := seedSleepRefreshSource(t, client, q, Sleep{CalendarDate: "2024-01-01", SleepTimeSeconds: &a}, Sleep{CalendarDate: "2024-01-15", SleepTimeSeconds: &b})
	original, _ := os.ReadFile(source)
	if _, err := client.SleepSummaries(context.Background(), "2024-01-01", "2024-01-31"); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	q.MaxBatches = 1
	state, err := client.RefreshSleepHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 3 || *state.Data[0].SleepTimeSeconds != 200 || *state.Data[2].SleepTimeSeconds != 0 || *state.Data[2].AverageSpO2Value != 98.5 || *state.Data[2].AverageRespirationValue != 13.25 {
		t.Fatalf("first window: %+v %v", state, err)
	}
	other := q
	other.Revision = 2
	if _, err := client.RefreshSleepHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("unfinished revision replaced")
	}
	other = q
	other.RefreshEndDate = "2024-03-04"
	if _, err := client.RefreshSleepHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("resume changed bounds")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("historical import modified")
	}
	state.SeenDates[0] = "2023-01-01"
	*state.Data[0].SleepTimeSeconds = 999
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.RefreshSleepHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 63 || state.Added != 3 || state.Updated != 1 || len(state.SeenDates) != 4 || len(state.Data) != 5 || *state.Data[0].SleepTimeSeconds != 200 || *state.Data[1].SleepTimeSeconds != 30 || state.Data[3].SleepTimeSeconds != nil {
		t.Fatalf("resume/dedup: %+v %v", state, err)
	}
	if _, err := resumed.RefreshSleepHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshSleepHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 1 || state.Updated != 1 || len(state.SeenDates)-state.Added-state.Updated != 2 || len(state.Data) != 6 || *state.Data[2].SleepTimeSeconds != 60 || state.Data[2].AverageSpO2Value != nil || *state.Data[4].SleepTimeSeconds != 0 || *state.Data[5].SleepTimeSeconds != 300 {
		t.Fatalf("fresh second revision: %+v %v", state, err)
	}
	old := q
	old.Revision = 1
	if _, err := resumed.RefreshSleepHistory(context.Background(), old); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("old revision replayed")
	}
	skipped := q
	skipped.Revision = 4
	if _, err := resumed.RefreshSleepHistory(context.Background(), skipped); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("skipped revision accepted")
	}
	phase.Store(3)
	q.Revision = 3
	q.RefreshEndDate = "2024-01-01"
	state, err = resumed.RefreshSleepHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 1 || state.CoverageEndDate != "2024-03-03" || len(state.Data) != 6 || state.Added != 0 || state.Updated != 0 || !validSleepRefresh(state, q) {
		t.Fatal("absent old correction lost newer dates")
	}
	want := [][3]string{{"0", "2024-01-01", "2024-01-31"}, {"1", "2024-01-01", "2024-01-31"}, {"1", "2024-02-01", "2024-03-02"}, {"1", "2024-03-03", "2024-03-03"}, {"2", "2024-01-01", "2024-01-31"}, {"2", "2024-02-01", "2024-03-02"}, {"2", "2024-03-03", "2024-03-03"}, {"3", "2024-01-01", "2024-01-01"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("incorrect/freshness requests: %v", requests)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed catalog fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.RefreshSleepHistory(context.Background(), q)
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
				t.Fatalf("retained private field: %s", word)
			}
		}
	}
}

func TestSleepRefreshFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "wrong-type", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			q := sleepRefreshQuery()
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checkpoint string
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.URL.Query().Get("startDate") == "2024-01-01" {
					fmt.Fprint(w, `[{"calendarDate":"2024-01-01","sleepTimeSeconds":0}]`)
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
					fmt.Fprint(w, `[{"sleepTimeSeconds":300}]`)
				case "wrong-date":
					fmt.Fprint(w, `[{"calendarDate":"2024-01-01"}]`)
				case "wrong-type":
					fmt.Fprint(w, `[{"calendarDate":"2024-02-01","sleepTimeSeconds":"private"}]`)
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `[{"calendarDate":"2024-02-01","sleepTimeSeconds":0}]`)
				}
			}, Config{CacheDir: dir})
			original := int64(100)
			source := seedSleepRefreshSource(t, client, q, Sleep{CalendarDate: "2024-01-01", SleepTimeSeconds: &original})
			checkpoint = filepath.Join(dir, sleepRefreshKey(client, q)+".json")
			state, err := client.RefreshSleepHistory(ctx, q)
			if err == nil || state.Complete || state.ProcessedDays != 31 || state.Added != 0 || state.Updated != 1 || len(state.Data) != 1 {
				t.Fatalf("failed window advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			if failure == "missing-date" {
				files, _ := os.ReadDir(dir)
				for _, file := range files {
					path := filepath.Join(dir, file.Name())
					if path != checkpoint && path != source {
						os.Remove(path)
					}
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				switch r.URL.Query().Get("startDate") {
				case "2024-02-01":
					fmt.Fprint(w, `[{"calendarDate":"2024-02-01","sleepTimeSeconds":0}]`)
				case "2024-03-03":
					fmt.Fprint(w, `[]`)
				default:
					t.Error("committed window repeated")
				}
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshSleepHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 63 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 2 || !validSleepRefresh(state, q) {
				t.Fatalf("resume failed: %+v %v", state, err)
			}
			want := int32(4)
			if failure == "storage" {
				want = 3
			}
			if reads.Load() != want {
				t.Fatalf("replay reads %d want %d", reads.Load(), want)
			}
		})
	}
}

func TestSleepRefreshValidationSourcesIsolationAndConcurrency(t *testing.T) {
	t.Parallel()
	q := sleepRefreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.WriteHeader(http.StatusNoContent) }, Config{CacheDir: dir})
	for _, edit := range []func(*SleepRefreshQuery){func(q *SleepRefreshQuery) { q.Revision = 0 }, func(q *SleepRefreshQuery) { q.MaxBatches = 0 }, func(q *SleepRefreshQuery) { q.MaxBatches = 21 }, func(q *SleepRefreshQuery) { q.RefreshStartDate = "2023-12-31" }, func(q *SleepRefreshQuery) { q.RefreshEndDate = "2024-02-30" }, func(q *SleepRefreshQuery) { q.RefreshEndDate = "9999-12-31" }, func(q *SleepRefreshQuery) { q.EndDate = "2023-12-31" }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshSleepHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid refresh accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshSleepHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled/invalid refresh fetched")
	}
	if _, err := client.RefreshSleepHistory(context.Background(), q); !errors.Is(err, ErrSleepRefreshSource) {
		t.Fatal("missing source accepted")
	}
	source := seedSleepRefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshSleepHistory(context.Background(), q)
			if err != nil || !state.Complete || state.Data == nil {
				t.Errorf("concurrent refresh: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent refresh repeated windows")
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("isolated refresh fetched") }, cfg)
		if _, err := other.RefreshSleepHistory(context.Background(), q); !errors.Is(err, ErrSleepRefreshSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	other := q
	other.EndDate = "2024-01-30"
	if _, err := client.RefreshSleepHistory(context.Background(), other); !errors.Is(err, ErrSleepRefreshSource) {
		t.Fatal("source-range isolation failed")
	}
	checkpoint := filepath.Join(dir, sleepRefreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	other = q
	other.Revision = 2
	if _, err := client.RefreshSleepHistory(context.Background(), other); err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	state, err := client.RefreshSleepHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Revision != 1 {
		t.Fatal("failed revision reset changed progress")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete SleepImport
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.Complete = false
	incomplete.ProcessedDays = 0
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshSleepHistory(context.Background(), q); !errors.Is(err, ErrSleepRefreshSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshSleepHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshSleepHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.RefreshSleepHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestSleepRefreshCorruptionAndDateBounds(t *testing.T) {
	t.Parallel()
	q := sleepRefreshQuery()
	for _, failure := range []string{"envelope", "duplicate-date", "missing-date", "seen", "cursor", "counter", "complete", "revision", "coverage", "future-seen", "nil-data", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt catalog fetched") }, Config{CacheDir: dir})
			state := SleepRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.RefreshEndDate, Revision: 1, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, ProcessedDays: 31, SeenDates: []string{"2024-01-01"}, Updated: 1, Data: []Sleep{{CalendarDate: "2024-01-01"}}}
			switch failure {
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].CalendarDate = ""
			case "seen":
				state.SeenDates = []string{"2024-01-02"}
			case "cursor":
				state.ProcessedDays = 1
			case "counter":
				state.Added = 1
			case "complete":
				state.Complete = true
			case "revision":
				state.Revision = 0
			case "coverage":
				state.CoverageEndDate = "2024-01-01"
			case "future-seen":
				state.SeenDates[0] = "2024-02-01"
				state.Data[0].CalendarDate = "2024-02-01"
			case "nil-data":
				state.Data = nil
			}
			key := sleepRefreshKey(client, q)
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
			if _, err := client.RefreshSleepHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt state accepted: %v", err)
			}
		})
	}
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2026-12-31", "2027-01-01"}, {"9999-12-31", "9999-12-31"}} {
		own := SleepRefreshQuery{StartDate: dates[0], EndDate: dates[1], RefreshStartDate: dates[0], RefreshEndDate: dates[1], Revision: 1, MaxBatches: 1}
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"calendarDate":%q,"sleepTimeSeconds":0}]`, r.URL.Query().Get("startDate"))
		}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
		seedSleepRefreshSource(t, client, own)
		state, err := client.RefreshSleepHistory(context.Background(), own)
		if err != nil || !state.Complete || len(state.Data) != 1 || !validSleepRefresh(state, own) {
			t.Fatalf("boundary refresh failed: %v", err)
		}
		if _, err := client.RefreshSleepHistory(context.Background(), own); err != nil {
			t.Fatal(err)
		}
	}
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[]`) }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate(q.StartDate)
	q.RefreshEndDate = start.AddDate(0, 0, MaxSleepImportDays-1).Format(time.DateOnly)
	q.MaxBatches = 1
	seedSleepRefreshSource(t, client, q)
	state, err := client.RefreshSleepHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 {
		t.Fatal("maximum range or batch budget failed")
	}
	q.RefreshEndDate = start.AddDate(0, 0, MaxSleepImportDays).Format(time.DateOnly)
	if _, err := client.RefreshSleepHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) {
		t.Fatal("coverage limit accepted")
	}
}
