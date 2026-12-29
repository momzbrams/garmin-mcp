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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func workoutRefreshQuery() ActivityWorkoutsRefreshQuery {
	return ActivityWorkoutsRefreshQuery{StartDate: "2024-01-01", EndDate: "2025-01-01", PageSize: 2, RefreshIDs: []int64{10, 20, 30}, Revision: 1, MaxActivities: 20}
}
func workoutRefreshKey(c *Client, q ActivityWorkoutsRefreshQuery) string {
	return c.cache.key(cacheRequest{"activity-workouts-refresh-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
}
func seedWorkoutRefreshSource(t *testing.T, c *Client, q ActivityWorkoutsRefreshQuery, records ...ActivityWorkoutRecord) string {
	t.Helper()
	ids := []int64{}
	for _, record := range records {
		ids = append(ids, record.ActivityID)
	}
	source := ActivityWorkoutsImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, SourceIDs: ids, ProcessedActivities: len(ids), Complete: true, Data: append([]ActivityWorkoutRecord{}, records...)}
	key := workoutImportKey(c, ActivityWorkoutsImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize})
	data, _ := json.Marshal(source)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestActivityWorkoutsRefreshFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "bad-index", "wrong-type", "invalid-code", "invalid-step", "workout-limit", "step-limit", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			q := workoutRefreshQuery()
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checkpoint string
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if strings.HasSuffix(r.URL.Path, "/10/workouts") {
					fmt.Fprint(w, `[{"steps":[{"durationValue":0}]}]`)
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
				case "bad-index":
					fmt.Fprint(w, `[{"index":-1}]`)
				case "wrong-type":
					fmt.Fprint(w, `[{"steps":[{"durationValue":"private"}]}]`)
				case "invalid-code":
					fmt.Fprint(w, `[{"sport":"private"}]`)
				case "invalid-step":
					fmt.Fprint(w, `[{"steps":[{"intensity":"private"}]}]`)
				case "workout-limit":
					json.NewEncoder(w).Encode(make([]ActivityWorkout, 101))
				case "step-limit":
					json.NewEncoder(w).Encode([]ActivityWorkout{{Steps: make([]WorkoutStep, 1001)}})
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `[]`)
				}
			}, Config{CacheDir: dir})
			seedWorkoutRefreshSource(t, client, q, ActivityWorkoutRecord{ActivityID: 10, Data: []ActivityWorkout{{}}})
			checkpoint = filepath.Join(dir, workoutRefreshKey(client, q)+".json")
			state, err := client.RefreshActivityWorkoutsHistory(ctx, q)
			if err == nil || state.ProcessedActivities != 1 || state.Updated != 1 || len(state.Data) != 1 {
				t.Fatalf("failure advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if strings.HasSuffix(r.URL.Path, "/10/workouts") {
					t.Error("committed ID repeated")
				}
				fmt.Fprint(w, `[]`)
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshActivityWorkoutsHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedActivities != 3 || state.Added != 2 || state.Updated != 1 || len(state.Data) != 3 || !validActivityWorkoutsRefresh(state, q) {
				t.Fatalf("resume: %+v %v", state, err)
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

func TestActivityWorkoutsRefreshValidationIsolationAndSources(t *testing.T) {
	t.Parallel()
	q := workoutRefreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); fmt.Fprint(w, `[]`) }, Config{CacheDir: dir})
	for _, edit := range []func(*ActivityWorkoutsRefreshQuery){func(q *ActivityWorkoutsRefreshQuery) { q.Revision = 0 }, func(q *ActivityWorkoutsRefreshQuery) { q.MaxActivities = 0 }, func(q *ActivityWorkoutsRefreshQuery) { q.MaxActivities = 21 }, func(q *ActivityWorkoutsRefreshQuery) { q.PageSize = 100 }, func(q *ActivityWorkoutsRefreshQuery) { q.StartDate = "invalid" }, func(q *ActivityWorkoutsRefreshQuery) { q.RefreshIDs = nil }, func(q *ActivityWorkoutsRefreshQuery) { q.RefreshIDs = []int64{0} }, func(q *ActivityWorkoutsRefreshQuery) { q.RefreshIDs = []int64{10, 10} }, func(q *ActivityWorkoutsRefreshQuery) { q.RefreshIDs = make([]int64, maxImportRows+1) }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshActivityWorkoutsHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query fetched")
	}
	if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrActivityWorkoutsRefreshSource) {
		t.Fatal("missing source accepted")
	}
	source := seedWorkoutRefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshActivityWorkoutsHistory(context.Background(), q)
			if err != nil || !state.Complete {
				t.Errorf("concurrent refresh: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent IDs repeated")
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("isolated refresh fetched") }, cfg)
		if _, err := other.RefreshActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrActivityWorkoutsRefreshSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	for _, edit := range []func(*ActivityWorkoutsRefreshQuery){func(q *ActivityWorkoutsRefreshQuery) { q.PageSize = 3 }, func(q *ActivityWorkoutsRefreshQuery) { q.EndDate = "2024-12-31" }} {
		other := q
		edit(&other)
		if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), other); !errors.Is(err, ErrActivityWorkoutsRefreshSource) {
			t.Fatal("source identity isolation failed")
		}
	}
	checkpoint := filepath.Join(dir, workoutRefreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	other := q
	other.Revision = 2
	if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), other); err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	if state, err := client.RefreshActivityWorkoutsHistory(context.Background(), q); err != nil || state.Revision != 1 {
		t.Fatal("failed revision reset changed progress")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete ActivityWorkoutsImport
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.SourceIDs = []int64{10}
	incomplete.Complete = false
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrActivityWorkoutsRefreshSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("cache not required")
	}
	client.Close()
	if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestActivityWorkoutsRefreshCorruptionAndLimits(t *testing.T) {
	t.Parallel()
	q := workoutRefreshQuery()
	for _, failure := range []string{"envelope", "symlink", "duplicate-record", "unsorted", "bad-workout", "invalid-workout", "nil-data", "ids", "cursor", "counter", "complete", "revision", "missing-result"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt checkpoint fetched") }, Config{CacheDir: dir})
			state := ActivityWorkoutsRefresh{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, Revision: 1, RefreshIDs: []int64{10, 20, 30}, ProcessedActivities: 1, Updated: 1, Data: []ActivityWorkoutRecord{{ActivityID: 10, Data: []ActivityWorkout{{}}}}}
			switch failure {
			case "duplicate-record":
				state.Data = append(state.Data, state.Data[0])
			case "unsorted":
				state.Data = append([]ActivityWorkoutRecord{{ActivityID: 20}}, state.Data...)
			case "bad-workout":
				id := int64(-1)
				state.Data[0].Data[0].Index = &id
			case "invalid-workout":
				state.Data[0].Data[0].Sport = "private"
			case "nil-data":
				state.Data = nil
			case "ids":
				state.RefreshIDs = []int64{10, 10}
			case "cursor":
				state.ProcessedActivities = 4
			case "counter":
				state.Missing = 1
			case "complete":
				state.Complete = true
			case "revision":
				state.Revision = 0
			case "missing-result":
				state.Data = []ActivityWorkoutRecord{}
			}
			key := workoutRefreshKey(client, q)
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
			if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt checkpoint accepted: %v", err)
			}
		})
	}
	dir := filepath.Join(t.TempDir(), "cache")
	q.RefreshIDs = []int64{maxImportRows + 1}
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[]`) }, Config{CacheDir: dir})
	records := make([]ActivityWorkoutRecord, maxImportRows)
	for i := range records {
		records[i].ActivityID = int64(i + 1)
	}
	seedWorkoutRefreshSource(t, client, q, records...)
	state, err := client.RefreshActivityWorkoutsHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedActivities != 0 || len(state.Data) != maxImportRows {
		t.Fatalf("row limit advanced: %v", err)
	}
	path := filepath.Join(dir, workoutRefreshKey(client, q)+".json")
	before, _ := os.ReadFile(path)
	client.Close()
	resumed, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("cached limited read fetched") }, Config{CacheDir: dir})
	state, err = resumed.RefreshActivityWorkoutsHistory(context.Background(), q)
	after, _ := os.ReadFile(path)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedActivities != 0 || !bytes.Equal(before, after) {
		t.Fatal("limit/restart changed checkpoint")
	}
}

func TestActivityWorkoutsRefreshRevisionsListsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := workoutRefreshQuery()
	q.RefreshIDs = []int64{10, 20, 50, 40, 60, 70, 30}
	var phase atomic.Int32
	var reads [][2]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/activity-service/activity/") || !strings.HasSuffix(r.URL.Path, "/workouts") || r.URL.RawQuery != "" {
			t.Error("incorrect workout request")
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/activity-service/activity/"), "/workouts")
		reads = append(reads, [2]string{fmt.Sprint(phase.Load()), id})
		if phase.Load() == 0 {
			if id == "20" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			fmt.Fprint(w, `[{}]`)
			return
		}
		if phase.Load() == 3 {
			switch id {
			case "10":
				fmt.Fprint(w, `null`)
			case "20":
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
			return
		}
		switch id {
		case "10":
			if phase.Load() == 1 {
				fmt.Fprint(w, `[]`)
			} else {
				fmt.Fprint(w, workoutFixture)
			}
		case "20":
			fmt.Fprint(w, `[]`)
		case "50":
			fmt.Fprint(w, `[{"index":0,"sport":"RUNNING","steps":[{"stepIndex":1,"durationType":"REPEAT_UNTIL_STEPS_CMPLT","durationValue":0,"targetType":"OPEN","targetValue":3,"name":"private-workout"},{"stepIndex":1,"durationType":"REPS","durationValue":10,"exerciseWeightValue":0,"notes":"private-workout"}]},{"index":0,"sport":"RUNNING","steps":[{"stepIndex":1,"durationType":"REPEAT_UNTIL_STEPS_CMPLT","durationValue":0,"targetType":"OPEN","targetValue":3},{"stepIndex":1,"durationType":"REPS","durationValue":10,"exerciseWeightValue":0}]}]`)
		case "40":
			w.WriteHeader(http.StatusNotFound)
		case "60":
			fmt.Fprint(w, `null`)
		case "70":
			w.WriteHeader(http.StatusNoContent)
		case "30":
			fmt.Fprint(w, `[{}]`)
		default:
			t.Error("unexpected ID")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	iq := ActivityWorkoutsImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxActivities: 20}
	seedWorkoutImportSource(t, client, iq, 30, 10, 20, 40)
	imported, err := client.ImportActivityWorkoutsHistory(context.Background(), iq)
	if err != nil || !imported.Complete || len(imported.Data) != 4 {
		t.Fatalf("source import: %v", err)
	}
	source := filepath.Join(dir, workoutImportKey(client, iq)+".json")
	original, _ := os.ReadFile(source)
	phase.Store(1)
	q.MaxActivities = 1
	state, err := client.RefreshActivityWorkoutsHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedActivities != 1 || state.Updated != 1 || len(state.Data) != 4 || state.Data[0].ActivityID != 10 || state.Data[0].Data == nil || len(state.Data[0].Data) != 0 {
		t.Fatalf("empty replacement: %+v %v", state, err)
	}
	other := q
	other.Revision = 2
	if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("unfinished revision replaced")
	}
	other = q
	other.RefreshIDs = []int64{20, 10, 50, 40, 60, 70, 30}
	if _, err := client.RefreshActivityWorkoutsHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("changed order accepted")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("source modified")
	}
	state.Data[0].Data = append(state.Data[0].Data, ActivityWorkout{Sport: "INVALID"})
	state.RefreshIDs[1] = 999
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxActivities = 20
	state, err = resumed.RefreshActivityWorkoutsHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedActivities != 7 || state.Added != 1 || state.Updated != 2 || state.Missing != 3 || len(state.Data) != 5 || state.Data[0].Data == nil || len(state.Data[0].Data) != 0 || state.Data[1].Data == nil || len(state.Data[1].Data) != 0 || len(state.Data[3].Data) != 1 || len(state.Data[4].Data) != 2 || !reflect.DeepEqual(state.Data[4].Data[0], state.Data[4].Data[1]) || !validActivityWorkoutsRefresh(state, q) {
		t.Fatalf("resume/lists: %+v %v", state, err)
	}
	steps := state.Data[4].Data[0].Steps
	if len(steps) != 2 || *steps[0].StepIndex != 1 || *steps[1].StepIndex != 1 || steps[0].DurationType != "REPEAT_UNTIL_STEPS_CMPLT" || *steps[0].DurationValue != 0 || *steps[0].TargetValue != 3 || *steps[1].ExerciseWeightValue != 0 {
		t.Fatal("order/repeats/zero changed")
	}
	if _, err := resumed.RefreshActivityWorkoutsHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshActivityWorkoutsHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 0 || state.Updated != 1 || state.Missing != 3 || len(state.Data) != 5 || len(state.Data[0].Data) != 2 || *state.Data[0].Data[0].Steps[0].DurationValue != 300.5 || *state.Data[0].Data[0].Steps[0].TargetValue != 0 {
		t.Fatalf("fresh revision: %+v %v", state, err)
	}
	for _, revision := range []int64{1, 4} {
		other = q
		other.Revision = revision
		if _, err := resumed.RefreshActivityWorkoutsHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
			t.Fatal("old/skipped revision accepted")
		}
	}
	// A nested mutation in a returned result must never alter persisted state.
	*state.Data[0].Data[0].Steps[0].DurationValue = 999
	phase.Store(3)
	q.Revision = 3
	q.RefreshIDs = []int64{10, 20, 50}
	state, err = resumed.RefreshActivityWorkoutsHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Missing != 3 || len(state.Data) != 5 || state.Data[1].Data == nil || len(state.Data[1].Data) != 0 || *state.Data[0].Data[0].Steps[0].DurationValue != 300.5 {
		t.Fatal("absent response lost previous lists")
	}
	want := [][2]string{{"0", "30"}, {"0", "10"}, {"0", "20"}, {"0", "40"}}
	for _, p := range []string{"1", "2"} {
		for _, id := range []string{"10", "20", "50", "40", "60", "70", "30"} {
			want = append(want, [2]string{p, id})
		}
	}
	want = append(want, [2]string{"3", "10"}, [2]string{"3", "20"}, [2]string{"3", "50"})
	if !reflect.DeepEqual(reads, want) {
		t.Fatalf("targeted/freshness requests: %v", reads)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed refresh fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	if state, err = finished.RefreshActivityWorkoutsHistory(context.Background(), q); err != nil || !state.Complete || exchanges.Load() != 0 {
		t.Fatal("completed refresh not durable")
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private checkpoint")
		}
		body, _ := os.ReadFile(path)
		assertWorkoutPrivacy(t, body)
	}
}
