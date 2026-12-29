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

func vo2MaxImportQuery() VO2MaxImportQuery {
	return VO2MaxImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 20}
}

func vo2MaxCheckpointKey(c *Client, q VO2MaxImportQuery) string {
	return c.cache.key(cacheRequest{"vo2-max-import-v1", q.StartDate, q.EndDate})
}

func TestVO2MaxImportWindowsRestartDeduplicationAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := vo2MaxImportQuery()
	q.MaxBatches = 1
	var windows [][2]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		start, end := parts[len(parts)-2], parts[len(parts)-1]
		if !strings.HasPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/") || r.URL.RawQuery != "" {
			t.Error("unexpected grouped request")
		}
		windows = append(windows, [2]string{start, end})
		switch start {
		case "2024-01-01":
			fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-01-31","vo2MaxValue":0,"gps":{"latitude":45},"userProfileId":123,"description":"private","timestamp":123,"unknown":42,"rawReadings":[{"shortFeedback":"private"}],"intervals":[[123,45]]}},{"generic":{"calendarDate":"2024-01-01","vo2MaxPreciseValue":55}},{"generic":{"calendarDate":"2024-01-31","vo2MaxValue":99}}]`)
		case "2024-02-01":
			fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-02-29","vo2MaxValue":null}},{"generic":{"calendarDate":"2024-03-02","vo2MaxPreciseValue":36}}]`)
		case "2024-03-03":
			fmt.Fprint(w, `[]`)
		default:
			t.Error("unexpected window")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	state, err := client.ImportVO2MaxHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 || len(state.Data) != 2 || state.Data[0].Generic.CalendarDate != "2024-01-01" || *state.Data[1].Generic.VO2MaxValue != 0 {
		t.Fatalf("first batch: %+v %v", state, err)
	}
	state.Data[0].Generic.CalendarDate = "2023-01-01"
	*state.Data[1].Generic.VO2MaxValue = 99
	client.Close()
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.ImportVO2MaxHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 63 || len(state.Data) != 4 || state.Data[0].Generic.CalendarDate != "2024-01-01" || *state.Data[0].Generic.VO2MaxPreciseValue != 55 || *state.Data[1].Generic.VO2MaxValue != 0 || state.Data[2].Generic.VO2MaxValue != nil || *state.Data[3].Generic.VO2MaxPreciseValue != 36 {
		t.Fatalf("resume: %+v %v", state, err)
	}
	if !reflect.DeepEqual(windows, [][2]string{{"2024-01-01", "2024-01-31"}, {"2024-02-01", "2024-03-02"}, {"2024-03-03", "2024-03-03"}}) {
		t.Fatalf("windows have gaps or overlaps: %v", windows)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed archive fetched again") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportVO2MaxHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 4 || exchanges.Load() != 0 {
		t.Fatalf("completed archive was not durable: %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private VO2 max archive")
		}
		body, _ := os.ReadFile(path)
		for _, excluded := range []string{"gps", "latitude", "userProfileId", "description", "private", "timestamp", "unknown", "rawReadings", "shortFeedback", "intervals"} {
			if strings.Contains(string(body), excluded) {
				t.Fatalf("persisted excluded field: %s", excluded)
			}
		}
	}
}

func TestVO2MaxImportFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"http", "429", "json", "wrong-date", "missing-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := vo2MaxImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var fail atomic.Bool
			fail.Store(true)
			var reads atomic.Int32
			var checkpoint string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				start := strings.Split(r.URL.Path, "/")[5]
				if start == "2024-02-01" && fail.Load() {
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
						fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-01-01"}}]`)
						return
					case "missing-date":
						fmt.Fprint(w, `[{"generic":{"vo2MaxValue":10}}]`)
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
				fmt.Fprintf(w, `[{"generic":{"calendarDate":%q,"vo2MaxValue":0}},{"generic":{"calendarDate":%q,"vo2MaxValue":42}}]`, start, start)
			}, Config{CacheDir: dir})
			checkpoint = filepath.Join(dir, vo2MaxCheckpointKey(client, q)+".json")
			state, err := client.ImportVO2MaxHistory(ctx, q)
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
				key := client.cache.key(cacheRequest{"vo2-max-summaries", "2024-02-01", "2024-03-02"})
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
				fmt.Fprintf(w, `[{"generic":{"calendarDate":%q,"vo2MaxValue":0}},{"generic":{"calendarDate":%q,"vo2MaxValue":42}}]`, start, start)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportVO2MaxHistory(context.Background(), q)
			if err != nil || !state.Complete || len(state.Data) != 3 || state.ProcessedDays != 63 {
				t.Fatalf("failed import could not resume: %+v %v", state, err)
			}
			for _, item := range state.Data {
				if *item.Generic.VO2MaxValue != 0 {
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

func TestVO2MaxImportValidationEmptyAndIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}
	client, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	for _, q := range []VO2MaxImportQuery{
		{"", "2024-01-01", 1}, {"2024-01-02", "2024-01-01", 1}, {"2023-02-29", "2023-03-01", 1},
		{"2024-01-01", "2024-01-01", 0}, {"2024-01-01", "2024-01-01", 21}, {"0001-01-01", "9999-12-31", 1},
	} {
		if _, err := client.ImportVO2MaxHistory(context.Background(), q); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportVO2MaxHistory(ctx, vo2MaxImportQuery()); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query reached network")
	}
	for _, q := range []VO2MaxImportQuery{{"2024-02-29", "2024-02-29", 1}, {"2026-12-31", "2027-01-01", 1}, {"9999-12-31", "9999-12-31", 1}} {
		state, err := client.ImportVO2MaxHistory(context.Background(), q)
		if err != nil || !state.Complete || len(state.Data) != 0 || state.Data == nil {
			t.Fatalf("empty boundary import: %v", err)
		}
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		if _, err := other.ImportVO2MaxHistory(context.Background(), VO2MaxImportQuery{"2024-02-29", "2024-02-29", 1}); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 5 {
		t.Fatal("owner, region or range archives collided")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import requested data") })
	if _, err := uncached.ImportVO2MaxHistory(context.Background(), vo2MaxImportQuery()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("accepted import without persistence")
	}
	client.Close()
	if _, err := client.ImportVO2MaxHistory(context.Background(), vo2MaxImportQuery()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted import")
	}
}

func TestVO2MaxImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"envelope", "duplicate-date", "missing-date", "future-date", "wrong-range", "bad-cursor", "false-completion", "mixed-sport-dates", "empty-group", "no-sports", "symlink"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			q := vo2MaxImportQuery()
			state := VO2MaxImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: 31, Data: []VO2MaxSummary{{Generic: &VO2MaxMeasurement{CalendarDate: q.StartDate}}}}
			switch corruption {
			case "mixed-sport-dates":
				state.Data[0].Cycling = &VO2MaxMeasurement{CalendarDate: "2024-01-02"}
			case "empty-group":
				state.Data[0].Rowing = &VO2MaxMeasurement{}
			case "no-sports":
				state.Data[0] = VO2MaxSummary{}
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].Generic.CalendarDate = ""
			case "future-date":
				state.Data[0].Generic.CalendarDate = "2024-02-01"
			case "wrong-range":
				state.EndDate = "2024-02-01"
			case "bad-cursor":
				state.ProcessedDays = 1
			case "false-completion":
				state.Complete = true
			}
			data, _ := json.Marshal(state)
			key := vo2MaxCheckpointKey(client, q)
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
			_, err := client.ImportVO2MaxHistory(context.Background(), q)
			if !errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe) || exchanges.Load() != 0 {
				t.Fatalf("corruption not rejected: %v", err)
			}
		})
	}
}

func TestVO2MaxImportConcurrentCalls(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprintf(w, `[{"generic":{"calendarDate":%q}}]`, strings.Split(r.URL.Path, "/")[5])
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportVO2MaxHistory(context.Background(), vo2MaxImportQuery())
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

func TestVO2MaxImportEmptyWindowsDoNotEndTraversal(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		switch strings.Split(r.URL.Path, "/")[5] {
		case "2024-01-01":
			w.WriteHeader(http.StatusNoContent)
		case "2024-02-01":
			fmt.Fprint(w, `null`)
		default:
			fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-03-03","vo2MaxValue":0}}]`)
		}
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	state, err := client.ImportVO2MaxHistory(context.Background(), vo2MaxImportQuery())
	if err != nil || !state.Complete || state.ProcessedDays != 63 || len(state.Data) != 1 || reads.Load() != 3 {
		t.Fatalf("empty window stopped traversal: %+v %v", state, err)
	}
}

func TestVO2MaxImportMaximumRangeBudget(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprint(w, `[]`)
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate("2024-01-01")
	q := VO2MaxImportQuery{StartDate: "2024-01-01", EndDate: start.AddDate(0, 0, MaxVO2MaxImportDays-1).Format("2006-01-02"), MaxBatches: 1}
	state, err := client.ImportVO2MaxHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 || reads.Load() != 1 {
		t.Fatalf("maximum range or batch budget failed: %+v %v", state, err)
	}
	q.EndDate = start.AddDate(0, 0, MaxVO2MaxImportDays).Format("2006-01-02")
	if _, err := client.ImportVO2MaxHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) || reads.Load() != 1 {
		t.Fatal("oversized archive reached network")
	}
}

func TestVO2MaxImportMergesSportsByTheirOwnDates(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[
			{"generic":{"calendarDate":"2024-01-02","vo2MaxValue":0,"vo2MaxPreciseValue":42.75},"cycling":{"calendarDate":"2024-01-01","vo2MaxValue":50,"vo2MaxPreciseValue":50.25}},
			{"generic":{"calendarDate":"2024-01-01","vo2MaxValue":55},"cycling":{"calendarDate":"2024-01-02","vo2MaxValue":null},"rowing":{"calendarDate":"2024-01-03","vo2MaxValue":38,"vo2MaxPreciseValue":38.5}},
			{"generic":{"calendarDate":"2024-01-02","vo2MaxValue":99},"cycling":{"calendarDate":"2024-01-02","vo2MaxValue":51},"rowing":{"calendarDate":"2024-01-01","vo2MaxValue":0}}
		]`)
	}, Config{CacheDir: dir})
	q := VO2MaxImportQuery{StartDate: "2024-01-01", EndDate: "2024-02-02", MaxBatches: 1}
	state, err := client.ImportVO2MaxHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 || len(state.Data) != 3 || !validVO2MaxImport(state, q) {
		t.Fatalf("mixed sport dates failed: %+v %v", state, err)
	}
	client.Close()
	resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/metrics-service/metrics/maxmet/daily/2024-02-01/2024-02-02" {
			t.Error("committed window repeated")
		}
		fmt.Fprint(w, `[{"cycling":{"calendarDate":"2024-02-02","vo2MaxValue":52.5}}]`)
	}, Config{CacheDir: dir})
	state, err = resumed.ImportVO2MaxHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 4 || !validVO2MaxImport(state, q) {
		t.Fatalf("sports did not survive restart: %v", err)
	}
	first, second, third, fourth := state.Data[0], state.Data[1], state.Data[2], state.Data[3]
	if *first.Generic.VO2MaxValue != 55 || *first.Cycling.VO2MaxValue != 50 || *first.Cycling.VO2MaxPreciseValue != 50.25 || *first.Rowing.VO2MaxValue != 0 ||
		*second.Generic.VO2MaxValue != 0 || *second.Generic.VO2MaxPreciseValue != 42.75 || second.Cycling.VO2MaxValue != nil || second.Rowing != nil ||
		third.Generic != nil || third.Cycling != nil || *third.Rowing.VO2MaxValue != 38 || *third.Rowing.VO2MaxPreciseValue != 38.5 ||
		fourth.Generic != nil || fourth.Rowing != nil || *fourth.Cycling.VO2MaxValue != 52.5 {
		t.Fatal("sports, precise values, first occurrence, or missing/zero semantics changed")
	}
}

func TestVO2MaxImportRequiresDatedSports(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`[{}]`, `[{"generic":null,"cycling":null,"rowing":null}]`, `[{"generic":{}}]`,
		`[{"generic":{"calendarDate":"2024-01-01"},"cycling":{}}]`, `[{"rowing":{"vo2MaxValue":42}}]`,
		`[{"cycling":{"calendarDate":"2024-02-01"}}]`, `[{"rowing":{"calendarDate":"2024-02-30"}}]`, `[{"cycling":{"calendarDate":"2024-01-01","vo2MaxValue":"private"}}]`} {
		t.Run(body, func(t *testing.T) {
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
			state, err := client.ImportVO2MaxHistory(context.Background(), vo2MaxImportQuery())
			if !errors.Is(err, ErrInvalidResponse) || state.ProcessedDays != 0 || len(state.Data) != 0 {
				t.Fatal("undated/invalid sport advanced checkpoint")
			}
		})
	}
}
