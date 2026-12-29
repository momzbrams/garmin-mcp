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

func stressImportQuery() StressImportQuery {
	return StressImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 20}
}

func stressCheckpointKey(c *Client, q StressImportQuery) string {
	return c.cache.key(cacheRequest{"stress-import-v1", q.StartDate, q.EndDate})
}

func TestStressImportWindowsRestartDeduplicationAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := stressImportQuery()
	q.MaxBatches = 1
	var windows [][2]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		start, end := parts[len(parts)-2], parts[len(parts)-1]
		if !strings.HasPrefix(r.URL.Path, "/usersummary-service/stats/stress/daily/") || r.URL.RawQuery != "" {
			t.Error("unexpected grouped request")
		}
		windows = append(windows, [2]string{start, end})
		switch start {
		case "2024-01-01":
			fmt.Fprint(w, `[{"calendarDate":"2024-01-28","values":{"overallStressLevel":0,"highStressDuration":0,"mediumStressDuration":1.5,"lowStressDuration":null,"unknownMetric":42,"profile":{"name":"private"}},"gps":{"latitude":45},"userProfileId":123,"description":"private","timestamp":123,"unknown":42,"stressActivityEvent":[{"shortFeedback":"private"}],"stressValuesArray":[[123,45]]},{"calendarDate":"2024-01-01","values":{"restStressDuration":55}},{"calendarDate":"2024-01-28","values":{"overallStressLevel":99}}]`)
		case "2024-01-29":
			fmt.Fprint(w, `[{"calendarDate":"2024-02-01","values":null},{"calendarDate":"2024-02-25","values":{"restStressDuration":36}}]`)
		case "2024-02-26":
			fmt.Fprint(w, `[]`)
		default:
			t.Error("unexpected window")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	state, err := client.ImportStressHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 28 || len(state.Data) != 2 || state.Data[0].CalendarDate != "2024-01-01" || *state.Data[1].Values.OverallStressLevel != 0 {
		t.Fatalf("first batch: %+v %v", state, err)
	}
	state.Data[0].CalendarDate = "2023-01-01"
	*state.Data[1].Values.OverallStressLevel = 99
	client.Close()
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.ImportStressHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 63 || len(state.Data) != 4 || state.Data[0].CalendarDate != "2024-01-01" || *state.Data[0].Values.RestStressDuration != 55 || *state.Data[1].Values.OverallStressLevel != 0 || *state.Data[1].Values.HighStressDuration != 0 || *state.Data[1].Values.MediumStressDuration != 1.5 || state.Data[1].Values.LowStressDuration != nil || state.Data[2].Values != nil || *state.Data[3].Values.RestStressDuration != 36 {
		t.Fatalf("resume: %+v %v", state, err)
	}
	if !reflect.DeepEqual(windows, [][2]string{{"2024-01-01", "2024-01-28"}, {"2024-01-29", "2024-02-25"}, {"2024-02-26", "2024-03-03"}}) {
		t.Fatalf("windows have gaps or overlaps: %v", windows)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed archive fetched again") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportStressHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 4 || exchanges.Load() != 0 {
		t.Fatalf("completed archive was not durable: %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private stress archive")
		}
		body, _ := os.ReadFile(path)
		for _, excluded := range []string{"gps", "latitude", "userProfileId", "description", "private", "timestamp", "unknown", "stressActivityEvent", "shortFeedback", "stressValuesArray"} {
			if strings.Contains(string(body), excluded) {
				t.Fatalf("persisted excluded field: %s", excluded)
			}
		}
	}
}

func TestStressImportFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"http", "429", "json", "wrong-date", "missing-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := stressImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var fail atomic.Bool
			fail.Store(true)
			var reads atomic.Int32
			var checkpoint string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				start := strings.Split(r.URL.Path, "/")[5]
				if start == "2024-01-29" && fail.Load() {
					switch failure {
					case "http":
						w.WriteHeader(http.StatusForbidden)
						return
					case "429":
						w.Header().Set("Retry-After", "3600")
						w.WriteHeader(http.StatusTooManyRequests)
						return
					case "json":
						fmt.Fprint(w, `{`)
						return
					case "wrong-date":
						fmt.Fprint(w, `[{"calendarDate":"2024-01-01"}]`)
						return
					case "missing-date":
						fmt.Fprint(w, `[{"values":{"overallStressLevel":10}}]`)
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
				fmt.Fprintf(w, `[{"calendarDate":%q,"values":{"overallStressLevel":0,"highStressDuration":0,"mediumStressDuration":1.5,"lowStressDuration":null,"unknownMetric":42,"profile":{"name":"private"}}},{"calendarDate":%q,"values":{"overallStressLevel":42}}]`, start, start)
			}, Config{CacheDir: dir})
			checkpoint = filepath.Join(dir, stressCheckpointKey(client, q)+".json")
			state, err := client.ImportStressHistory(ctx, q)
			if err == nil || state.ProcessedDays != 28 || len(state.Data) != 1 || state.Complete {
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
				key := client.cache.key(cacheRequest{"stress-summaries", "2024-01-29", "2024-02-25"})
				if err := os.Remove(filepath.Join(dir, key+".json")); err != nil {
					t.Fatal(err)
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				start := strings.Split(r.URL.Path, "/")[5]
				if start == "2024-01-01" {
					t.Error("committed window repeated")
				}
				fmt.Fprintf(w, `[{"calendarDate":%q,"values":{"overallStressLevel":0,"highStressDuration":0,"mediumStressDuration":1.5,"lowStressDuration":null,"unknownMetric":42,"profile":{"name":"private"}}},{"calendarDate":%q,"values":{"overallStressLevel":42}}]`, start, start)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportStressHistory(context.Background(), q)
			if err != nil || !state.Complete || len(state.Data) != 3 || state.ProcessedDays != 63 {
				t.Fatalf("failed import could not resume: %+v %v", state, err)
			}
			for _, item := range state.Data {
				if *item.Values.OverallStressLevel != 0 {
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

func TestStressImportValidationEmptyAndIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}
	client, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	for _, q := range []StressImportQuery{
		{"", "2024-01-01", 1}, {"2024-01-02", "2024-01-01", 1}, {"2023-02-29", "2023-03-01", 1},
		{"2024-01-01", "2024-01-01", 0}, {"2024-01-01", "2024-01-01", 21}, {"0001-01-01", "9999-12-31", 1},
	} {
		if _, err := client.ImportStressHistory(context.Background(), q); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportStressHistory(ctx, stressImportQuery()); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query reached network")
	}
	for _, q := range []StressImportQuery{{"2024-02-29", "2024-02-29", 1}, {"2026-12-31", "2027-01-01", 1}, {"9999-12-31", "9999-12-31", 1}} {
		state, err := client.ImportStressHistory(context.Background(), q)
		if err != nil || !state.Complete || len(state.Data) != 0 || state.Data == nil {
			t.Fatalf("empty boundary import: %v", err)
		}
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		if _, err := other.ImportStressHistory(context.Background(), StressImportQuery{"2024-02-29", "2024-02-29", 1}); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 5 {
		t.Fatal("owner, region or range archives collided")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import requested data") })
	if _, err := uncached.ImportStressHistory(context.Background(), stressImportQuery()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("accepted import without persistence")
	}
	client.Close()
	if _, err := client.ImportStressHistory(context.Background(), stressImportQuery()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted import")
	}
}

func TestStressImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"envelope", "duplicate-date", "missing-date", "future-date", "wrong-range", "bad-cursor", "false-completion", "symlink"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			q := stressImportQuery()
			state := StressImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: 28, Data: []StressSummary{{CalendarDate: q.StartDate}}}
			switch corruption {
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].CalendarDate = ""
			case "future-date":
				state.Data[0].CalendarDate = "2024-01-29"
			case "wrong-range":
				state.EndDate = "2024-01-29"
			case "bad-cursor":
				state.ProcessedDays = 1
			case "false-completion":
				state.Complete = true
			}
			data, _ := json.Marshal(state)
			key := stressCheckpointKey(client, q)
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
			_, err := client.ImportStressHistory(context.Background(), q)
			if !errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe) || exchanges.Load() != 0 {
				t.Fatalf("corruption not rejected: %v", err)
			}
		})
	}
}

func TestStressImportConcurrentCalls(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprintf(w, `[{"calendarDate":%q}]`, strings.Split(r.URL.Path, "/")[5])
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportStressHistory(context.Background(), stressImportQuery())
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

func TestStressImportEmptyWindowsDoNotEndTraversal(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		switch strings.Split(r.URL.Path, "/")[5] {
		case "2024-01-01":
			w.WriteHeader(http.StatusNoContent)
		case "2024-01-29":
			fmt.Fprint(w, `null`)
		default:
			fmt.Fprint(w, `[{"calendarDate":"2024-02-26","values":{"overallStressLevel":0,"highStressDuration":0,"mediumStressDuration":1.5,"lowStressDuration":null,"unknownMetric":42,"profile":{"name":"private"}}}]`)
		}
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	state, err := client.ImportStressHistory(context.Background(), stressImportQuery())
	if err != nil || !state.Complete || state.ProcessedDays != 63 || len(state.Data) != 1 || reads.Load() != 3 {
		t.Fatalf("empty window stopped traversal: %+v %v", state, err)
	}
}

func TestStressImportMaximumRangeBudget(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprint(w, `[]`)
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate("2024-01-01")
	q := StressImportQuery{StartDate: "2024-01-01", EndDate: start.AddDate(0, 0, MaxStressImportDays-1).Format("2006-01-02"), MaxBatches: 1}
	state, err := client.ImportStressHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 28 || reads.Load() != 1 {
		t.Fatalf("maximum range or batch budget failed: %+v %v", state, err)
	}
	q.EndDate = start.AddDate(0, 0, MaxStressImportDays).Format("2006-01-02")
	if _, err := client.ImportStressHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) || reads.Load() != 1 {
		t.Fatal("oversized archive reached network")
	}
}
