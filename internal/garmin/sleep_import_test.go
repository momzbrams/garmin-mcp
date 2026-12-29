package garmin

import (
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
)

func sleepImportQuery() SleepImportQuery {
	return SleepImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 20}
}

func sleepCheckpointKey(c *Client, q SleepImportQuery) string {
	return c.cache.key(cacheRequest{"sleep-import-v1", q.StartDate, q.EndDate})
}

func TestSleepImportWindowsRestartDeduplicationAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := sleepImportQuery()
	q.MaxBatches = 1
	var windows [][2]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path != "/sleep-service/sleep/dailySleepSummariesByDate" || len(query) != 2 {
			t.Error("unexpected grouped request")
		}
		windows = append(windows, [2]string{query.Get("startDate"), query.Get("endDate")})
		switch query.Get("startDate") {
		case "2024-01-01":
			fmt.Fprint(w, `[{"calendarDate":"2024-01-31","sleepTimeSeconds":0,"gps":{"latitude":45},"userProfileId":123,"description":"private"},{"calendarDate":"2024-01-01","avgHeartRate":55.5},{"calendarDate":"2024-01-31","sleepTimeSeconds":999}]`)
		case "2024-02-01":
			fmt.Fprint(w, `[{"calendarDate":"2024-02-29","sleepTimeSeconds":null},{"calendarDate":"2024-03-02","deepSleepSeconds":3600}]`)
		case "2024-03-03":
			fmt.Fprint(w, `[]`)
		default:
			t.Error("unexpected window")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	state, err := client.ImportSleepHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 || len(state.Data) != 2 || state.Data[0].CalendarDate != "2024-01-01" || *state.Data[1].SleepTimeSeconds != 0 {
		t.Fatalf("first batch: %+v %v", state, err)
	}
	state.Data[0].CalendarDate = "2023-01-01"
	*state.Data[1].SleepTimeSeconds = 999
	client.Close()
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.ImportSleepHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 63 || len(state.Data) != 4 || state.Data[0].CalendarDate != "2024-01-01" || *state.Data[1].SleepTimeSeconds != 0 || state.Data[2].SleepTimeSeconds != nil {
		t.Fatalf("resume: %+v %v", state, err)
	}
	if !reflect.DeepEqual(windows, [][2]string{{"2024-01-01", "2024-01-31"}, {"2024-02-01", "2024-03-02"}, {"2024-03-03", "2024-03-03"}}) {
		t.Fatalf("windows have gaps or overlaps: %v", windows)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed archive fetched again") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportSleepHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 4 || exchanges.Load() != 0 {
		t.Fatalf("completed archive was not durable: %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private archive")
		}
		body, _ := os.ReadFile(path)
		for _, excluded := range []string{"gps", "latitude", "userProfileId", "description", "private"} {
			if strings.Contains(string(body), excluded) {
				t.Fatalf("persisted excluded field: %s", excluded)
			}
		}
	}
}

func TestSleepImportFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"http", "missing-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := sleepImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var fail atomic.Bool
			fail.Store(true)
			var reads atomic.Int32
			var checkpoint string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				start := r.URL.Query().Get("startDate")
				if start == "2024-02-01" && fail.Load() {
					switch failure {
					case "http":
						w.WriteHeader(http.StatusForbidden)
						return
					case "missing-date":
						fmt.Fprint(w, `[{"sleepTimeSeconds":100}]`)
						return
					case "cancel":
						cancel()
						<-r.Context().Done()
						return
					case "storage":
						if err := os.Chmod(checkpoint, 0644); err != nil {
							t.Error(err)
						}
					}
				}
				fmt.Fprintf(w, `[{"calendarDate":%q,"sleepTimeSeconds":0},{"calendarDate":%q,"sleepTimeSeconds":42}]`, start, start)
			}, Config{CacheDir: dir})
			checkpoint = filepath.Join(dir, sleepCheckpointKey(client, q)+".json")
			state, err := client.ImportSleepHistory(ctx, q)
			if err == nil || state.ProcessedDays != 31 || len(state.Data) != 1 || state.Complete {
				t.Fatalf("failed window advanced checkpoint: %+v %v", state, err)
			}
			fail.Store(false)
			if failure == "storage" {
				if err := os.Chmod(checkpoint, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "missing-date" {
				// The ordinary read cache permits optional dates; the importer
				// must reject it until that disposable entry is refreshed.
				key := client.cache.key(cacheRequest{"sleep-summaries", "2024-02-01", "2024-03-02"})
				if err := os.Remove(filepath.Join(dir, key+".json")); err != nil {
					t.Fatal(err)
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				start := r.URL.Query().Get("startDate")
				if start == "2024-01-01" {
					t.Error("committed window repeated")
				}
				fmt.Fprintf(w, `[{"calendarDate":%q,"sleepTimeSeconds":0},{"calendarDate":%q,"sleepTimeSeconds":42}]`, start, start)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportSleepHistory(context.Background(), q)
			if err != nil || !state.Complete || len(state.Data) != 3 || state.ProcessedDays != 63 {
				t.Fatalf("failed import could not resume: %+v %v", state, err)
			}
			for _, item := range state.Data {
				if *item.SleepTimeSeconds != 0 {
					t.Fatal("duplicate date replaced first value")
				}
			}
			wantReads := int32(4)
			if failure == "storage" {
				wantReads = 3 // Replays the cached window after checkpoint failure.
			}
			if reads.Load() != wantReads {
				t.Fatalf("unexpected request count: %d, want %d", reads.Load(), wantReads)
			}
		})
	}
}

func TestSleepImportValidationEmptyAndIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}
	client, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	for _, q := range []SleepImportQuery{
		{"", "2024-01-01", 1}, {"2024-01-02", "2024-01-01", 1}, {"2023-02-29", "2023-03-01", 1},
		{"2024-01-01", "2024-01-01", 0}, {"2024-01-01", "2024-01-01", 21}, {"0001-01-01", "9999-12-31", 1},
	} {
		if _, err := client.ImportSleepHistory(context.Background(), q); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportSleepHistory(ctx, sleepImportQuery()); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query reached network")
	}
	for _, q := range []SleepImportQuery{{"2024-02-29", "2024-02-29", 1}, {"2026-12-31", "2027-01-01", 1}, {"9999-12-31", "9999-12-31", 1}} {
		state, err := client.ImportSleepHistory(context.Background(), q)
		if err != nil || !state.Complete || len(state.Data) != 0 || state.Data == nil {
			t.Fatalf("empty boundary import: %v", err)
		}
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		if _, err := other.ImportSleepHistory(context.Background(), SleepImportQuery{"2024-02-29", "2024-02-29", 1}); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 5 {
		t.Fatal("owner, region or range archives collided")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import requested data") })
	if _, err := uncached.ImportSleepHistory(context.Background(), sleepImportQuery()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("accepted import without persistence")
	}
	client.Close()
	if _, err := client.ImportSleepHistory(context.Background(), sleepImportQuery()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted import")
	}
}

func TestSleepImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"envelope", "duplicate-date", "missing-date", "future-date", "wrong-range", "bad-cursor", "false-completion", "symlink"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			q := sleepImportQuery()
			state := SleepImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: 31, Data: []Sleep{{CalendarDate: q.StartDate}}}
			switch corruption {
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].CalendarDate = ""
			case "future-date":
				state.Data[0].CalendarDate = "2024-02-01"
			case "wrong-range":
				state.EndDate = "2024-02-01"
			case "bad-cursor":
				state.ProcessedDays = 1
			case "false-completion":
				state.Complete = true
			}
			data, _ := json.Marshal(state)
			key := sleepCheckpointKey(client, q)
			if err := client.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: client.now(), Data: data}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, key+".json")
			if corruption == "envelope" {
				os.WriteFile(path, []byte(`{`), 0600)
			}
			if corruption == "symlink" {
				os.Remove(path)
				os.Symlink(filepath.Join(t.TempDir(), "outside"), path)
			}
			_, err := client.ImportSleepHistory(context.Background(), q)
			if !errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe) || exchanges.Load() != 0 {
				t.Fatalf("corruption not rejected: %v", err)
			}
		})
	}
}

func TestSleepImportConcurrentCalls(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprintf(w, `[{"calendarDate":%q}]`, r.URL.Query().Get("startDate"))
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportSleepHistory(context.Background(), sleepImportQuery())
			if err != nil || !state.Complete || len(state.Data) != 3 {
				t.Errorf("concurrent import failed: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent imports repeated windows")
	}
}

func TestSleepImportEmptyWindowsDoNotEndTraversal(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		switch r.URL.Query().Get("startDate") {
		case "2024-01-01":
			w.WriteHeader(http.StatusNoContent)
		case "2024-02-01":
			fmt.Fprint(w, `null`)
		default:
			fmt.Fprint(w, `[{"calendarDate":"2024-03-03","sleepTimeSeconds":0}]`)
		}
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	state, err := client.ImportSleepHistory(context.Background(), sleepImportQuery())
	if err != nil || !state.Complete || state.ProcessedDays != 63 || len(state.Data) != 1 || reads.Load() != 3 {
		t.Fatalf("empty window stopped traversal: %+v %v", state, err)
	}
}

func TestSleepImportMaximumRangeBudget(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprint(w, `[]`)
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate("2024-01-01")
	q := SleepImportQuery{StartDate: "2024-01-01", EndDate: start.AddDate(0, 0, MaxSleepImportDays-1).Format("2006-01-02"), MaxBatches: 1}
	state, err := client.ImportSleepHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 || reads.Load() != 1 {
		t.Fatalf("maximum range or batch budget failed: %+v %v", state, err)
	}
	q.EndDate = start.AddDate(0, 0, MaxSleepImportDays).Format("2006-01-02")
	if _, err := client.ImportSleepHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) || reads.Load() != 1 {
		t.Fatal("oversized archive reached network")
	}
}
