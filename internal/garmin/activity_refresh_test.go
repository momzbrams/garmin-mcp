package garmin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

func refreshQuery() ActivityRefreshQuery {
	return ActivityRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-12-31", RefreshStartDate: "2025-01-01", RefreshEndDate: "2025-01-03", Revision: 1, PageSize: 2, MaxPages: 20}
}
func refreshKey(c *Client, q ActivityRefreshQuery) string {
	return c.cache.key(cacheRequest{"activity-refresh-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
}
func seedRefreshSource(t *testing.T, c *Client, q ActivityRefreshQuery, ids ...int64) string {
	return seedDetailSource(t, c, ActivityDetailsImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxActivities: 1}, ids...)
}

func TestActivityRefreshFreshRevisionsUpsertsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := refreshQuery()
	var phase atomic.Int32
	var reads []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path != "/activitylist-service/activities/search/activities" || query.Get("startDate") != q.RefreshStartDate || query.Get("endDate") != q.RefreshEndDate || query.Get("sortBy") != "startLocal" || query.Get("sortOrder") != "desc" || query.Get("excludeChildren") != "true" {
			t.Error("incorrect targeted request")
		}
		offset := query.Get("start")
		reads = append(reads, fmt.Sprintf("%d:%s", phase.Load(), offset))
		switch phase.Load() {
		case 0:
			fmt.Fprint(w, `[{"activityId":2,"distance":999}]`)
		case 1:
			switch offset {
			case "0":
				fmt.Fprint(w, `[{"activityId":3,"startTimeLocal":"2025-01-03 00:00:00","distance":1.5,"activityName":"private","gps":{"latitude":45}},{"activityId":2,"startTimeLocal":"2025-01-01 00:00:00","duration":0,"calories":null,"userProfileId":12}]`)
			case "2":
				fmt.Fprint(w, `[{"activityId":2,"duration":999}]`)
			case "3":
				fmt.Fprint(w, `[]`)
			default:
				t.Error("unexpected offset")
			}
		case 2:
			if offset == "0" {
				fmt.Fprint(w, `[{"activityId":3,"distance":2.5},{"activityId":4,"steps":0}]`)
			} else if offset == "2" {
				w.WriteHeader(http.StatusNoContent)
			} else {
				t.Error("unexpected revision offset")
			}
		case 3:
			fmt.Fprint(w, `null`)
		default:
			t.Error("unexpected revision")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	source := seedRefreshSource(t, client, q, 1, 2)
	original, _ := os.ReadFile(source)
	// An ordinary historical search page is still fresh but must not mask updates.
	if _, err := client.SearchActivities(context.Background(), ActivitySearch{StartDate: q.RefreshStartDate, EndDate: q.RefreshEndDate, Limit: q.PageSize}); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	q.MaxPages = 1
	state, err := client.RefreshActivityHistory(context.Background(), q)
	if err != nil || state.Complete || state.NextStart != 2 || state.Added != 1 || state.Updated != 1 || len(state.Activities) != 3 || *state.Activities[1].Duration != 0 {
		t.Fatalf("first refresh: %+v %v", state, err)
	}
	future := q
	future.Revision = 2
	if _, err := client.RefreshActivityHistory(context.Background(), future); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("new revision interrupted unfinished refresh")
	}
	changed := q
	changed.RefreshEndDate = "2025-01-04"
	if _, err := client.RefreshActivityHistory(context.Background(), changed); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("resume changed refresh bounds")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("historical source modified")
	}
	state.SeenIDs[0] = 999
	*state.Activities[1].Duration = 999
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxPages = 20
	state, err = resumed.RefreshActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || state.NextStart != 3 || state.Added != 1 || state.Updated != 1 || len(state.SeenIDs) != 2 || len(state.Activities) != 3 || *state.Activities[1].Duration != 0 || *state.Activities[2].Distance != 1.5 {
		t.Fatalf("resume/dedup: %+v %v", state, err)
	}
	if _, err := resumed.RefreshActivityHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 1 || state.Updated != 1 || len(state.Activities) != 4 || *state.Activities[2].Distance != 2.5 || *state.Activities[3].Steps != 0 || *state.Activities[1].Duration != 0 {
		t.Fatalf("fresh second revision: %+v %v", state, err)
	}
	stale := q
	stale.Revision = 1
	if _, err := resumed.RefreshActivityHistory(context.Background(), stale); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("old revision replayed")
	}
	phase.Store(3)
	q.Revision = 3
	state, err = resumed.RefreshActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Activities) != 4 || state.Added != 0 || state.Updated != 0 {
		t.Fatal("empty refresh removed activities")
	}
	want := []string{"0:0", "1:0", "1:2", "1:3", "2:0", "2:2", "3:0"}
	if !reflect.DeepEqual(reads, want) {
		t.Fatalf("repeated or stale reads: %v", reads)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed revision fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.RefreshActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || exchanges.Load() != 0 {
		t.Fatal("completed refresh not durable")
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private refresh")
		}
		body, _ := os.ReadFile(path)
		assertActivityPrivacy(t, body)
	}
}

func TestActivityRefreshFailuresReplayWithoutDuplicates(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-id", "wrong-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := refreshQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reads atomic.Int32
			var checkpoint string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.URL.Query().Get("start") == "0" {
					fmt.Fprint(w, `[{"activityId":1,"distance":0}]`)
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
				case "missing-id":
					fmt.Fprint(w, `[{}]`)
				case "wrong-date":
					fmt.Fprint(w, `[{"activityId":2,"startTimeLocal":"2024-01-01 00:00:00"}]`)
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `[{"activityId":2,"calories":0}]`)
				}
			}, Config{CacheDir: dir})
			seedRefreshSource(t, client, q, 1)
			checkpoint = filepath.Join(dir, refreshKey(client, q)+".json")
			state, err := client.RefreshActivityHistory(ctx, q)
			if err == nil || state.NextStart != 1 || state.Updated != 1 || state.Added != 0 || len(state.Activities) != 1 || state.Complete {
				t.Fatalf("failed page advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			if failure == "missing-id" {
				files, _ := os.ReadDir(dir)
				for _, file := range files {
					path := filepath.Join(dir, file.Name())
					if path != checkpoint {
						os.Remove(path)
					}
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				switch r.URL.Query().Get("start") {
				case "1":
					fmt.Fprint(w, `[{"activityId":2,"calories":0}]`)
				case "2":
					fmt.Fprint(w, `[]`)
				default:
					t.Error("committed page repeated")
				}
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshActivityHistory(context.Background(), q)
			if err != nil || !state.Complete || state.NextStart != 2 || len(state.Activities) != 2 || state.Added != 1 || state.Updated != 1 || !validActivityRefresh(state, q) {
				t.Fatalf("could not resume: %+v %v", state, err)
			}
			want := int32(4)
			if failure == "storage" {
				want = 3
			}
			if reads.Load() != want {
				t.Fatalf("replay request count %d want %d", reads.Load(), want)
			}
		})
	}
}

func TestActivityRefreshValidationIsolationAndConcurrency(t *testing.T) {
	t.Parallel()
	q := refreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); fmt.Fprint(w, `[]`) }, Config{CacheDir: dir})
	for _, edit := range []func(*ActivityRefreshQuery){func(q *ActivityRefreshQuery) { q.Revision = 0 }, func(q *ActivityRefreshQuery) { q.MaxPages = 0 }, func(q *ActivityRefreshQuery) { q.MaxPages = 21 }, func(q *ActivityRefreshQuery) { q.PageSize = 100 }, func(q *ActivityRefreshQuery) { q.RefreshStartDate = "2023-12-31" }, func(q *ActivityRefreshQuery) { q.RefreshEndDate = "2024-02-30" }, func(q *ActivityRefreshQuery) { q.RefreshEndDate = "2026-01-02" }, func(q *ActivityRefreshQuery) { q.RefreshEndDate = "9999-12-31" }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshActivityHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshActivityHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query fetched")
	}
	if _, err := client.RefreshActivityHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
		t.Fatal("missing source accepted")
	}
	source := seedRefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshActivityHistory(context.Background(), q)
			if err != nil || !state.Complete || state.Activities == nil {
				t.Errorf("concurrent refresh: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 1 {
		t.Fatal("concurrent refresh repeated pages")
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("isolated refresh fetched") }, cfg)
		if _, err := other.RefreshActivityHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	bad := q
	bad.PageSize = 3
	if _, err := client.RefreshActivityHistory(context.Background(), bad); !errors.Is(err, ErrImportSource) {
		t.Fatal("page size isolation failed")
	}
	bad = q
	bad.EndDate = "2024-12-30"
	if _, err := client.RefreshActivityHistory(context.Background(), bad); !errors.Is(err, ErrImportSource) {
		t.Fatal("source range isolation failed")
	}
	bad = q
	bad.Revision = 3
	if _, err := client.RefreshActivityHistory(context.Background(), bad); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("skipped revision accepted")
	}
	// An unsafe checkpoint is refused before starting a new cycle.
	checkpoint := filepath.Join(dir, refreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	bad = q
	bad.Revision = 2
	_, err := client.RefreshActivityHistory(context.Background(), bad)
	if err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	state, err := client.RefreshActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Revision != 1 {
		t.Fatal("failed reset changed completed revision")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete ActivityRangeImport
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.Complete = false
	incomplete.ProcessedDays = 0
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshActivityHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshActivityHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source accepted")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshActivityHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("cache not required")
	}
	client.Close()
	if _, err := client.RefreshActivityHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestActivityRefreshCorruptionAndBounds(t *testing.T) {
	t.Parallel()
	q := refreshQuery()
	for _, failure := range []string{"envelope", "duplicate", "seen", "missing-id", "counter", "cursor", "complete", "revision", "coverage", "date", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt catalog fetched") }, Config{CacheDir: dir})
			id := int64(1)
			state := ActivityRefresh{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, CoverageEndDate: q.RefreshEndDate, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, Revision: 1, NextStart: 1, LastPageSize: 1, SeenIDs: []int64{1}, Updated: 1, Activities: []Activity{{ActivityID: &id}}}
			switch failure {
			case "duplicate":
				state.Activities = append(state.Activities, state.Activities[0])
			case "seen":
				state.SeenIDs = []int64{2}
			case "missing-id":
				state.Activities[0].ActivityID = nil
			case "counter":
				state.Added = 1
			case "cursor":
				state.NextStart = 0
			case "complete":
				state.Complete = true
			case "revision":
				state.Revision = 0
			case "coverage":
				state.CoverageEndDate = "2024-01-01"
			case "date":
				state.Activities[0].StartTimeLocal = "2026-01-01 00:00:00"
			}
			key := refreshKey(client, q)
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
			if _, err := client.RefreshActivityHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt state accepted: %v", err)
			}
		})
	}
	for _, limit := range []string{"rows", "records", "size"} {
		t.Run(limit, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			own := q
			own.PageSize = 99
			id := int64(1)
			state := ActivityRefresh{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: 99, CoverageEndDate: q.RefreshEndDate, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, Revision: 1, NextStart: 1, LastPageSize: 1, SeenIDs: []int64{1}, Updated: 1, Activities: []Activity{{ActivityID: &id}}}
			var incoming []Activity
			if limit == "rows" {
				state.NextStart = maxImportRows
				next := int64(2)
				incoming = []Activity{{ActivityID: &next}}
			} else {
				sample := Activity{}
				if limit == "size" {
					fields := reflect.ValueOf(&sample).Elem()
					for i := 0; i < fields.NumField(); i++ {
						if fields.Field(i).Type() == reflect.TypeOf((*float64)(nil)) {
							v := math.MaxFloat64
							fields.Field(i).Set(reflect.ValueOf(&v))
						}
					}
				}
				sample.ActivityID = &id
				encoded, _ := json.Marshal(sample)
				count := maxImportRows
				if limit == "size" {
					count = (maxResponseBytes - 40000) / (len(encoded) + 5)
				}
				state.Activities = make([]Activity, count)
				for i := range state.Activities {
					value := int64(i + 1)
					item := sample
					item.ActivityID = &value
					state.Activities[i] = item
				}
				amount := 1
				if limit == "size" {
					amount = 99
				}
				for i := 0; i < amount; i++ {
					value := int64(count + i + 1)
					item := sample
					item.ActivityID = &value
					incoming = append(incoming, item)
				}
			}
			body, _ := json.Marshal(incoming)
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.Write(body) }, Config{CacheDir: dir})
			key := refreshKey(client, own)
			data, _ := json.Marshal(state)
			if len(data) > maxResponseBytes {
				t.Fatal("fixture exceeds archive bound")
			}
			if err := client.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: client.now(), Data: data}); err != nil {
				t.Fatal(err)
			}
			got, err := client.RefreshActivityHistory(context.Background(), own)
			if !errors.Is(err, ErrImportLimit) || got.NextStart != state.NextStart || len(got.Activities) != len(state.Activities) {
				t.Fatalf("limit advanced catalog: %s %v", limit, err)
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("uncommitted cached page fetched") }, Config{CacheDir: dir})
			got, err = resumed.RefreshActivityHistory(context.Background(), own)
			if !errors.Is(err, ErrImportLimit) || got.NextStart != state.NextStart || len(got.Activities) != len(state.Activities) || reads.Load() != 1 {
				t.Fatal("limit failure changed durable catalog")
			}
		})
	}
}

func TestActivityRefreshUnchangedAndHistoricalCorrection(t *testing.T) {
	t.Parallel()
	q := refreshQuery()
	var mode atomic.Int32
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.URL.Query().Get("start") != "0" {
			fmt.Fprint(w, `[]`)
			return
		}
		if mode.Load() == 0 {
			fmt.Fprint(w, `[{"activityId":1},{"activityId":2,"startTimeLocal":"2025-01-01 00:00:00","distance":0}]`)
		} else {
			fmt.Fprint(w, `[{"activityId":1,"startTimeLocal":"2024-01-01 00:00:00","distance":2.5}]`)
		}
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	seedRefreshSource(t, client, q, 1)
	state, err := client.RefreshActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 1 || state.Updated != 0 || len(state.SeenIDs)-state.Added-state.Updated != 1 {
		t.Fatalf("unchanged source not recognized: %+v %v", state, err)
	}
	q.Revision = 2
	state, err = client.RefreshActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 0 || state.Updated != 0 || len(state.SeenIDs) != 2 || reads.Load() != 4 {
		t.Fatal("unchanged new revision was not freshly checked")
	}
	q.Revision = 3
	q.RefreshStartDate = "2024-01-01"
	q.RefreshEndDate = "2024-01-01"
	mode.Store(1)
	state, err = client.RefreshActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Updated != 1 || state.CoverageEndDate != "2025-01-03" || len(state.Activities) != 2 || *state.Activities[1].Distance != 0 || !validActivityRefresh(state, q) {
		t.Fatalf("older correction lost newer history: %+v %v", state, err)
	}
}
