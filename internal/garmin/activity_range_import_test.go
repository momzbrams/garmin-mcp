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
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

func activityRangeQuery() ActivityRangeImportQuery {
	return ActivityRangeImportQuery{"2024-01-01", "2026-01-02", 2, 20}
}
func activityRangeKey(c *Client, q ActivityRangeImportQuery) string {
	return c.cache.key(cacheRequest{"activity-range-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
}

func TestActivityRangeImportWindowsPaginationRestartPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := activityRangeQuery()
	var requests [][3]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		values := r.URL.Query()
		start, end, offset := values.Get("startDate"), values.Get("endDate"), values.Get("start")
		requests = append(requests, [3]string{start, end, offset})
		if r.URL.Path != "/activitylist-service/activities/search/activities" || values.Get("limit") != "2" || values.Get("sortBy") != "startLocal" || values.Get("sortOrder") != "desc" || values.Get("excludeChildren") != "true" {
			t.Error("incorrect search contract")
		}
		switch start + ":" + offset {
		case "2024-01-01:0":
			fmt.Fprint(w, `[{"activityId":1,"startTimeLocal":"2024-12-31 23:59:59","calories":0,"distance":1.5,"gps":{"latitude":45},"activityName":"private","userProfileId":12},{"activityId":2}]`)
		case "2024-01-01:2":
			fmt.Fprint(w, `[{"activityId":2,"distance":99}]`)
		case "2024-01-01:3":
			fmt.Fprint(w, `[]`)
		case "2025-01-01:0":
			fmt.Fprint(w, `[{"activityId":2},{"activityId":3,"startTimeLocal":"2026-01-01 00:00:00","distance":0}]`)
		case "2025-01-01:2":
			w.WriteHeader(http.StatusNoContent)
		case "2026-01-02:0":
			fmt.Fprint(w, `null`)
		default:
			t.Error("unexpected window/offset")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxPages = 3
	state, err := client.ImportActivityRangeHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 366 || state.NextStart != 0 || state.RawRows != 3 || len(state.Activities) != 2 {
		t.Fatalf("first budget: %+v %v", state, err)
	}
	*state.Activities[0].ActivityID = 999
	*state.Activities[0].Calories = 999
	client.Close()
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxPages = 1
	state, err = resumed.ImportActivityRangeHistory(context.Background(), q)
	if err != nil || state.ProcessedDays != 366 || state.NextStart != 2 || state.RawRows != 5 || state.Complete || len(state.Activities) != 3 {
		t.Fatalf("resume within window: %+v %v", state, err)
	}
	q.MaxPages = 20
	state, err = resumed.ImportActivityRangeHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 733 || state.RawRows != 5 || state.NextStart != 0 || len(state.Activities) != 3 || *state.Activities[0].ActivityID != 1 || *state.Activities[0].Calories != 0 || *state.Activities[0].Distance != 1.5 || state.Activities[1].Distance != nil || *state.Activities[2].Distance != 0 {
		t.Fatalf("completed resume: %+v %v", state, err)
	}
	want := [][3]string{{"2024-01-01", "2024-12-31", "0"}, {"2024-01-01", "2024-12-31", "2"}, {"2024-01-01", "2024-12-31", "3"}, {"2025-01-01", "2026-01-01", "0"}, {"2025-01-01", "2026-01-01", "2"}, {"2026-01-02", "2026-01-02", "0"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("windows/offsets: %v", requests)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed archive fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportActivityRangeHistory(context.Background(), q)
	if err != nil || !state.Complete || exchanges.Load() != 0 {
		t.Fatal("completed archive not durable")
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private archive")
		}
		body, _ := os.ReadFile(path)
		assertActivityPrivacy(t, body)
	}
}

func TestActivityRangeImportFailuresAndAtomicTransitions(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-id", "cancel", "storage", "transition-write"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := activityRangeQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var fail atomic.Bool
			fail.Store(true)
			var reads atomic.Int32
			var checkpoint string
			handler := func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				start, offset := r.URL.Query().Get("startDate"), r.URL.Query().Get("start")
				shouldFail := start == "2025-01-01" && offset == "0"
				if failure == "transition-write" {
					shouldFail = start == "2024-01-01" && offset == "1"
				}
				if fail.Load() && shouldFail {
					switch failure {
					case "403":
						w.WriteHeader(http.StatusForbidden)
						return
					case "429":
						w.Header().Set("Retry-After", "3600")
						w.WriteHeader(http.StatusTooManyRequests)
						return
					case "json":
						fmt.Fprint(w, `{`)
						return
					case "missing-id":
						fmt.Fprint(w, `[{}]`)
						return
					case "cancel":
						cancel()
						<-r.Context().Done()
						return
					case "storage", "transition-write":
						if err := os.Chmod(checkpoint, 0644); err != nil {
							t.Error(err)
						}
					}
				}
				if offset == "0" && start != "2026-01-02" {
					id := 1
					if start == "2025-01-01" {
						id = 2
					}
					fmt.Fprintf(w, `[{"activityId":%d}]`, id)
				} else {
					fmt.Fprint(w, `[]`)
				}
			}
			client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
			checkpoint = filepath.Join(dir, activityRangeKey(client, q)+".json")
			state, err := client.ImportActivityRangeHistory(ctx, q)
			wantDays, wantOffset := 366, 0
			if failure == "transition-write" {
				wantDays, wantOffset = 0, 1
			}
			if err == nil || state.ProcessedDays != wantDays || state.NextStart != wantOffset || state.RawRows != 1 || len(state.Activities) != 1 {
				t.Fatalf("failed commit advanced: %+v %v", state, err)
			}
			fail.Store(false)
			if failure == "storage" || failure == "transition-write" {
				if err := os.Chmod(checkpoint, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "missing-id" {
				files, _ := os.ReadDir(dir)
				for _, file := range files {
					path := filepath.Join(dir, file.Name())
					if path != checkpoint {
						if err := os.Remove(path); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
			state, err = resumed.ImportActivityRangeHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 733 || state.RawRows != 2 || len(state.Activities) != 2 {
				t.Fatalf("could not resume: %+v %v", state, err)
			}
			wantReads := int32(6)
			if failure == "storage" || failure == "transition-write" {
				wantReads = 5
			}
			if reads.Load() != wantReads {
				t.Fatalf("unexpected replay requests: %d want %d", reads.Load(), wantReads)
			}
		})
	}
}

func TestActivityRangeImportValidationIsolationEmptyAndConcurrency(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.WriteHeader(http.StatusNoContent) }
	client, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	for _, q := range []ActivityRangeImportQuery{{"", "2024-01-01", 2, 1}, {"2024-02-30", "2024-03-01", 2, 1}, {"2024-01-02", "2024-01-01", 2, 1}, {"2024-01-01", "2024-01-01", 0, 1}, {"2024-01-01", "2024-01-01", 100, 1}, {"2024-01-01", "2024-01-01", 2, 0}, {"2024-01-01", "2024-01-01", 2, 21}, {"0001-01-01", "9999-12-31", 2, 1}} {
		if _, err := client.ImportActivityRangeHistory(context.Background(), q); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportActivityRangeHistory(ctx, activityRangeQuery()); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled query reached network")
	}
	for _, q := range []ActivityRangeImportQuery{{"2024-02-29", "2024-02-29", 2, 1}, {"2026-12-31", "2027-01-01", 2, 1}, {"9999-12-31", "9999-12-31", 2, 1}} {
		state, err := client.ImportActivityRangeHistory(context.Background(), q)
		if err != nil || !state.Complete || state.Activities == nil || len(state.Activities) != 0 {
			t.Fatal("empty boundary failed")
		}
	}
	q := ActivityRangeImportQuery{"2024-02-29", "2024-02-29", 2, 1}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		if _, err := other.ImportActivityRangeHistory(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	q.PageSize = 3
	if _, err := client.ImportActivityRangeHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 6 {
		t.Fatal("owner/region/range/page archives collided")
	}
	start, _ := parseDate("2024-01-01")
	q = ActivityRangeImportQuery{"2024-01-01", start.AddDate(0, 0, MaxActivityRangeImportDays-1).Format("2006-01-02"), 2, 1}
	state, err := client.ImportActivityRangeHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 366 {
		t.Fatal("maximum range/budget failed")
	}
	q.EndDate = start.AddDate(0, 0, MaxActivityRangeImportDays).Format("2006-01-02")
	if _, err := client.ImportActivityRangeHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) || reads.Load() != 7 {
		t.Fatal("range limit reached network")
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportActivityRangeHistory(context.Background(), activityRangeQuery())
			if err != nil || !state.Complete {
				t.Errorf("concurrent import: %v", err)
			}
		})
	}
	wg.Wait()
	// The first 366-date window was already cached by the maximum-range test.
	if reads.Load() != 9 {
		t.Fatalf("concurrent windows repeated: %d", reads.Load())
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import fetched") })
	if _, err := uncached.ImportActivityRangeHistory(context.Background(), activityRangeQuery()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.ImportActivityRangeHistory(context.Background(), activityRangeQuery()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestActivityRangeImportCorruptionAndRowLimit(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"envelope", "cursor", "days", "complete", "duplicate", "missing-id", "date", "symlink", "rows"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt checkpoint fetched") }, Config{CacheDir: dir})
			q := activityRangeQuery()
			id := int64(1)
			state := ActivityRangeImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, RawRows: 1, NextStart: 1, Activities: []Activity{{ActivityID: &id}}}
			switch corruption {
			case "cursor":
				state.NextStart = 2
			case "days":
				state.ProcessedDays = 1
			case "complete":
				state.Complete = true
			case "duplicate":
				state.RawRows = 2
				state.NextStart = 2
				state.Activities = append(state.Activities, state.Activities[0])
			case "missing-id":
				state.Activities[0].ActivityID = nil
			case "date":
				state.Activities[0].StartTimeLocal = "2023-12-31 23:59:59"
			case "rows":
				state.RawRows = maxImportRows + 1
				state.NextStart = state.RawRows
			}
			key := activityRangeKey(client, q)
			data, _ := json.Marshal(state)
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
			if _, err := client.ImportActivityRangeHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corruption accepted: %v", err)
			}
		})
	}
	dir := filepath.Join(t.TempDir(), "cache")
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[{"activityId":2}]`) }, Config{CacheDir: dir})
	q := activityRangeQuery()
	id := int64(1)
	state := ActivityRangeImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, RawRows: maxImportRows, NextStart: maxImportRows, Activities: []Activity{{ActivityID: &id}}}
	key := activityRangeKey(client, q)
	data, _ := json.Marshal(state)
	if err := client.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: client.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	state, err := client.ImportActivityRangeHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.RawRows != maxImportRows || state.NextStart != maxImportRows || len(state.Activities) != 1 {
		t.Fatal("row limit advanced cursor")
	}
}
