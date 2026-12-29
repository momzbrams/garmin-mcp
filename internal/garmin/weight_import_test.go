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

func weightImportQuery() WeightImportQuery {
	return WeightImportQuery{StartDate: "2024-01-01", EndDate: "2025-12-29", MaxBatches: 20}
}

func weightCheckpointKey(c *Client, q WeightImportQuery) string {
	return c.cache.key(cacheRequest{"weight-import-v1", q.StartDate, q.EndDate})
}

func TestWeightImportWindowsRestartDeduplicationAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := weightImportQuery()
	q.MaxBatches = 1
	var windows [][2]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(r.URL.Path, "/")
		start, end := parts[len(parts)-2], parts[len(parts)-1]
		if !strings.HasPrefix(r.URL.Path, "/weight-service/weight/all/") || r.URL.RawQuery != "" {
			t.Error("unexpected grouped request")
		}
		windows = append(windows, [2]string{start, end})
		switch start {
		case "2024-01-01":
			fmt.Fprint(w, `[{"calendarDate":"2024-12-29","weight":0,"bmi":22.5,"bodyFat":18.2,"bodyWater":55.1,"boneMass":3,"muscleMass":40,"physiqueRating":5,"visceralFat":4,"metabolicAge":31.5,"weightDelta":-0.25,"gps":{"latitude":45},"userProfileId":123,"description":"private","timestamp":123,"unknown":42,"date":123,"timestampGMT":123,"displayName":"private"},{"calendarDate":"2024-01-01","bodyFat":55},{"calendarDate":"2024-12-29","weight":99},{"calendarDate":"2024-12-29","weight":99}]`)
		case "2024-12-30":
			fmt.Fprint(w, `[{"calendarDate":"2025-02-28","weight":null},{"calendarDate":"2025-12-28","bodyFat":36}]`)
		case "2025-12-29":
			fmt.Fprint(w, `[]`)
		default:
			t.Error("unexpected window")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	state, err := client.ImportWeightHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 364 || len(state.Data) != 4 || state.Data[0].CalendarDate != "2024-01-01" || *state.Data[1].Weight != 0 {
		t.Fatalf("first batch: %+v %v", state, err)
	}
	state.Data[0].CalendarDate = "2023-01-01"
	*state.Data[1].Weight = 99
	client.Close()
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.ImportWeightHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 729 || len(state.Data) != 6 || state.Data[0].CalendarDate != "2024-01-01" || *state.Data[0].BodyFat != 55 || *state.Data[1].Weight != 0 || *state.Data[2].Weight != 99 || *state.Data[3].Weight != 99 || state.Data[4].Weight != nil || *state.Data[5].BodyFat != 36 {
		t.Fatalf("resume: %+v %v", state, err)
	}
	composition := state.Data[1]
	if *composition.BMI != 22.5 || *composition.BodyFat != 18.2 || *composition.BodyWater != 55.1 || *composition.BoneMass != 3 || *composition.MuscleMass != 40 || *composition.PhysiqueRating != 5 || *composition.VisceralFat != 4 || *composition.MetabolicAge != 31.5 || *composition.WeightDelta != -0.25 {
		t.Fatal("body composition changed after persistence")
	}
	if !reflect.DeepEqual(windows, [][2]string{{"2024-01-01", "2024-12-29"}, {"2024-12-30", "2025-12-28"}, {"2025-12-29", "2025-12-29"}}) {
		t.Fatalf("windows have gaps or overlaps: %v", windows)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed archive fetched again") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportWeightHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 6 || exchanges.Load() != 0 {
		t.Fatalf("completed archive was not durable: %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private weight archive")
		}
		body, _ := os.ReadFile(path)
		for _, excluded := range []string{"gps", "latitude", "userProfileId", "description", "private", "timestamp", "unknown", `"date"`, "timestampGMT", "displayName"} {
			if strings.Contains(string(body), excluded) {
				t.Fatalf("persisted excluded field: %s", excluded)
			}
		}
	}
}

func TestWeightImportFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"http", "429", "json", "wrong-date", "missing-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := weightImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var fail atomic.Bool
			fail.Store(true)
			var reads atomic.Int32
			var checkpoint string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				start := strings.Split(r.URL.Path, "/")[4]
				if start == "2024-12-30" && fail.Load() {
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
						fmt.Fprint(w, `[{"weight":10}]`)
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
				fmt.Fprintf(w, `[{"calendarDate":%q,"weight":0},{"calendarDate":%q,"weight":42}]`, start, start)
			}, Config{CacheDir: dir})
			checkpoint = filepath.Join(dir, weightCheckpointKey(client, q)+".json")
			state, err := client.ImportWeightHistory(ctx, q)
			if err == nil || state.ProcessedDays != 364 || len(state.Data) != 2 || state.Complete {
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
				key := client.cache.key(cacheRequest{"weight-entries", "2024-12-30", "2025-12-28"})
				if err := os.Remove(filepath.Join(dir, key+".json")); err != nil {
					t.Fatal(err)
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				start := strings.Split(r.URL.Path, "/")[4]
				if start == "2024-01-01" {
					t.Error("committed window repeated")
				}
				fmt.Fprintf(w, `[{"calendarDate":%q,"weight":0},{"calendarDate":%q,"weight":42}]`, start, start)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportWeightHistory(context.Background(), q)
			if err != nil || !state.Complete || len(state.Data) != 6 || state.ProcessedDays != 729 {
				t.Fatalf("failed import could not resume: %+v %v", state, err)
			}
			for i, item := range state.Data {
				want := float64(0)
				if i%2 == 1 {
					want = 42
				}
				if *item.Weight != want {
					t.Fatal("same-day entry order or values changed on replay")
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

func TestWeightImportValidationEmptyAndIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}
	client, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	for _, q := range []WeightImportQuery{
		{"", "2024-01-01", 1}, {"2024-01-02", "2024-01-01", 1}, {"2023-02-29", "2023-03-01", 1},
		{"2024-01-01", "2024-01-01", 0}, {"2024-01-01", "2024-01-01", 21}, {"0001-01-01", "9999-12-31", 1},
	} {
		if _, err := client.ImportWeightHistory(context.Background(), q); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportWeightHistory(ctx, weightImportQuery()); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query reached network")
	}
	for _, q := range []WeightImportQuery{{"2024-02-29", "2024-02-29", 1}, {"2026-12-31", "2027-01-01", 1}, {"9999-12-31", "9999-12-31", 1}} {
		state, err := client.ImportWeightHistory(context.Background(), q)
		if err != nil || !state.Complete || len(state.Data) != 0 || state.Data == nil {
			t.Fatalf("empty boundary import: %v", err)
		}
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		if _, err := other.ImportWeightHistory(context.Background(), WeightImportQuery{"2024-02-29", "2024-02-29", 1}); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 5 {
		t.Fatal("owner, region or range archives collided")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import requested data") })
	if _, err := uncached.ImportWeightHistory(context.Background(), weightImportQuery()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("accepted import without persistence")
	}
	client.Close()
	if _, err := client.ImportWeightHistory(context.Background(), weightImportQuery()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted import")
	}
}

func TestWeightImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"envelope", "unsorted-date", "missing-date", "future-date", "wrong-range", "bad-cursor", "false-completion", "symlink"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			q := weightImportQuery()
			state := WeightImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: 364, Data: []WeightEntry{{CalendarDate: q.StartDate}}}
			switch corruption {
			case "unsorted-date":
				state.Data = append([]WeightEntry{{CalendarDate: "2024-01-02"}}, state.Data...)
			case "missing-date":
				state.Data[0].CalendarDate = ""
			case "future-date":
				state.Data[0].CalendarDate = "2024-12-30"
			case "wrong-range":
				state.EndDate = "2024-12-30"
			case "bad-cursor":
				state.ProcessedDays = 1
			case "false-completion":
				state.Complete = true
			}
			data, _ := json.Marshal(state)
			key := weightCheckpointKey(client, q)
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
			_, err := client.ImportWeightHistory(context.Background(), q)
			if !errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe) || exchanges.Load() != 0 {
				t.Fatalf("corruption not rejected: %v", err)
			}
		})
	}
}

func TestWeightImportConcurrentCalls(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprintf(w, `[{"calendarDate":%q}]`, strings.Split(r.URL.Path, "/")[4])
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportWeightHistory(context.Background(), weightImportQuery())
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

func TestWeightImportEmptyWindowsDoNotEndTraversal(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		switch strings.Split(r.URL.Path, "/")[4] {
		case "2024-01-01":
			w.WriteHeader(http.StatusNoContent)
		case "2024-12-30":
			fmt.Fprint(w, `null`)
		default:
			fmt.Fprint(w, `[{"calendarDate":"2025-12-29","weight":0}]`)
		}
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	state, err := client.ImportWeightHistory(context.Background(), weightImportQuery())
	if err != nil || !state.Complete || state.ProcessedDays != 729 || len(state.Data) != 1 || reads.Load() != 3 {
		t.Fatalf("empty window stopped traversal: %+v %v", state, err)
	}
}

func TestWeightImportMaximumRangeBudget(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprint(w, `[]`)
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate("2024-01-01")
	q := WeightImportQuery{StartDate: "2024-01-01", EndDate: start.AddDate(0, 0, MaxWeightImportDays-1).Format("2006-01-02"), MaxBatches: 1}
	state, err := client.ImportWeightHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 364 || reads.Load() != 1 {
		t.Fatalf("maximum range or batch budget failed: %+v %v", state, err)
	}
	q.EndDate = start.AddDate(0, 0, MaxWeightImportDays).Format("2006-01-02")
	if _, err := client.ImportWeightHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) || reads.Load() != 1 {
		t.Fatal("oversized archive reached network")
	}
}

func TestWeightImportEntryLimitPreservesCheckpoint(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		start := strings.Split(r.URL.Path, "/")[4]
		count := 1
		if start == "2024-01-01" {
			count = maxImportRows
		}
		items := make([]WeightEntry, count)
		for i := range items {
			items[i] = WeightEntry{CalendarDate: start}
		}
		json.NewEncoder(w).Encode(items)
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q := WeightImportQuery{StartDate: "2024-01-01", EndDate: "2024-12-30", MaxBatches: 1}
	state, err := client.ImportWeightHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 364 || len(state.Data) != maxImportRows {
		t.Fatalf("same-day entries were collapsed or limit rejected: %v", err)
	}
	q.MaxBatches = 20
	state, err = client.ImportWeightHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedDays != 364 || state.Complete || len(state.Data) != maxImportRows {
		t.Fatalf("entry limit advanced checkpoint: %v", err)
	}
	client.Close()
	resumed, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("cached window was fetched again") }, Config{CacheDir: dir})
	state, err = resumed.ImportWeightHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedDays != 364 || len(state.Data) != maxImportRows || reads.Load() != 2 {
		t.Fatalf("limit failure changed durable state: %v", err)
	}
}
