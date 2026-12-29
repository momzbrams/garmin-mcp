package garmin

import (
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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func workoutImportQuery() ActivityWorkoutsImportQuery {
	return ActivityWorkoutsImportQuery{"2024-01-01", "2025-01-01", 2, 20}
}
func workoutImportKey(c *Client, q ActivityWorkoutsImportQuery) string {
	return c.cache.key(cacheRequest{"activity-workouts-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
}
func seedWorkoutImportSource(t *testing.T, c *Client, q ActivityWorkoutsImportQuery, ids ...int64) string {
	return seedDetailSource(t, c, ActivityDetailsImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxActivities: q.MaxActivities}, ids...)
}

func TestActivityWorkoutsImportPersistenceManifestResumeAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := workoutImportQuery()
	q.MaxActivities = 1
	var reads []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/activity-service/activity/") || !strings.HasSuffix(r.URL.Path, "/workouts") || r.URL.RawQuery != "" {
			t.Error("unexpected workouts request")
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/activity-service/activity/"), "/workouts")
		reads = append(reads, id)
		switch id {
		case "123":
			fmt.Fprint(w, workoutFixture)
		case "124":
			fmt.Fprint(w, `[]`)
		case "125":
			w.WriteHeader(http.StatusNoContent)
		case "126":
			fmt.Fprint(w, `null`)
		case "127":
			w.WriteHeader(http.StatusNotFound)
		default:
			t.Error("unexpected ID")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	source := seedWorkoutImportSource(t, client, q, 123, 124, 125, 126, 127)
	state, err := client.ImportActivityWorkoutsHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedActivities != 1 || len(state.Data) != 1 || len(state.SourceIDs) != 5 {
		t.Fatalf("first budget: %+v %v", state, err)
	}
	first := state.Data[0].Data
	if len(first) != 2 || len(first[0].Steps) != 5 || *first[0].Steps[0].DurationValue != 300.5 || *first[0].Steps[0].TargetValue != 0 || *first[0].Steps[0].ExerciseWeightValue != 20.5 || first[0].Steps[0].WeightDisplayUnit != "POUND" || *first[0].Steps[1].TargetValue != 3 {
		t.Fatal("workout order, encoded targets/repeats or weight changed")
	}
	state.SourceIDs[0] = 999
	state.Data[0].Data[0].Sport = "invalid"
	*state.Data[0].Data[0].Steps[0].TargetValue = 999
	client.Close()
	// The frozen manifest remains sufficient even when the source is unavailable.
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxActivities = 20
	state, err = resumed.ImportActivityWorkoutsHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedActivities != 5 || len(state.Data) != 5 || state.SourceIDs[0] != 123 || state.Data[0].Data[0].Sport != "RUNNING" || *state.Data[0].Data[0].Steps[0].TargetValue != 0 {
		t.Fatalf("resume changed archive: %+v %v", state, err)
	}
	if state.Data[1].Data == nil || len(state.Data[1].Data) != 0 {
		t.Fatal("empty successful workout list became absent")
	}
	for _, record := range state.Data[2:] {
		if record.Data != nil {
			t.Fatal("absence fabricated workouts")
		}
	}
	if !reflect.DeepEqual(reads, []string{"123", "124", "125", "126", "127"}) {
		t.Fatalf("duplicate or missing reads: %v", reads)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed import fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportActivityWorkoutsHistory(context.Background(), q)
	if err != nil || !state.Complete || exchanges.Load() != 0 {
		t.Fatal("completed archive not durable")
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private file")
		}
		body, _ := os.ReadFile(path)
		assertWorkoutPrivacy(t, body)
	}
}

func TestActivityWorkoutsImportFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "shape", "invalid-code", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := workoutImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reads atomic.Int32
			var checkpoint string
			handler := func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/activity-service/activity/"), "/workouts")
				if id == "2" {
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
					case "shape":
						fmt.Fprint(w, `{}`)
						return
					case "invalid-code":
						fmt.Fprint(w, `[{"sport":"private"}]`)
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
				fmt.Fprint(w, `[{"index":0,"sport":"RUNNING","steps":[{"durationValue":0}]}]`)
			}
			client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
			seedWorkoutImportSource(t, client, q, 1, 2, 3)
			checkpoint = filepath.Join(dir, workoutImportKey(client, q)+".json")
			state, err := client.ImportActivityWorkoutsHistory(ctx, q)
			if err == nil || state.Complete || state.ProcessedActivities != 1 || len(state.Data) != 1 {
				t.Fatalf("failed ID advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				if err := os.Chmod(checkpoint, 0600); err != nil {
					t.Fatal(err)
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/activity-service/activity/"), "/workouts")
				if id == "1" {
					t.Error("committed ID repeated")
				}
				fmt.Fprint(w, `[{"index":0,"sport":"RUNNING","steps":[{"durationValue":0}]}]`)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportActivityWorkoutsHistory(context.Background(), q)
			if err != nil || !state.Complete || len(state.Data) != 3 || !validActivityWorkoutsImport(state, q) {
				t.Fatalf("resume failed: %v", err)
			}
			want := int32(4)
			if failure == "storage" {
				want = 3
			}
			if reads.Load() != want {
				t.Fatalf("unexpected replay count: %d", reads.Load())
			}
		})
	}
}

func TestActivityWorkoutsImportSourceValidationIsolationAndEmpty(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := workoutImportQuery()
	client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid/empty source fetched") }, Config{CacheDir: dir})
	for _, bad := range []ActivityWorkoutsImportQuery{{"", q.EndDate, 2, 1}, {q.EndDate, q.StartDate, 2, 1}, {q.StartDate, q.EndDate, 0, 1}, {q.StartDate, q.EndDate, 100, 1}, {q.StartDate, q.EndDate, 2, 0}, {q.StartDate, q.EndDate, 2, 21}, {"0001-01-01", "9999-12-31", 2, 1}} {
		if _, err := client.ImportActivityWorkoutsHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportActivityWorkoutsHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled import reached network")
	}
	if _, err := client.ImportActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
		t.Fatal("missing source accepted")
	}
	source := seedWorkoutImportSource(t, client, q)
	state, err := client.ImportActivityWorkoutsHistory(context.Background(), q)
	if err != nil || !state.Complete || state.SourceIDs == nil || state.Data == nil || state.ProcessedActivities != 0 {
		t.Fatalf("empty source: %v", err)
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("isolated source fetched") }, cfg)
		if _, err := other.ImportActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	otherQ := q
	otherQ.PageSize = 3
	if _, err := client.ImportActivityWorkoutsHistory(context.Background(), otherQ); !errors.Is(err, ErrImportSource) {
		t.Fatal("page-size isolation failed")
	}
	otherQ = q
	otherQ.EndDate = "2025-01-02"
	if _, err := client.ImportActivityWorkoutsHistory(context.Background(), otherQ); !errors.Is(err, ErrImportSource) {
		t.Fatal("range isolation failed")
	}
	// Incomplete matching source is refused before manifest creation or detail reads.
	os.Remove(filepath.Join(dir, workoutImportKey(client, q)+".json"))
	bytes, _ := os.ReadFile(source)
	var entry cacheEntry
	json.Unmarshal(bytes, &entry)
	var incomplete ActivityRangeImport
	json.Unmarshal(entry.Data, &incomplete)
	incomplete.ProcessedDays = 366
	incomplete.Complete = false
	entry.Data, _ = json.Marshal(incomplete)
	if err := client.cache.save(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ImportActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.ImportActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import fetched") })
	if _, err := uncached.ImportActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.ImportActivityWorkoutsHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestActivityWorkoutsImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"envelope", "duplicate-source", "invalid-source", "missing-source", "cursor", "complete", "record-id", "invalid-index", "invalid-data", "wrong-range", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := workoutImportQuery()
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			state := ActivityWorkoutsImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, SourceIDs: []int64{1, 2}, ProcessedActivities: 1, Data: []ActivityWorkoutRecord{{ActivityID: 1, Data: []ActivityWorkout{{Sport: "RUNNING"}}}}}
			switch failure {
			case "duplicate-source":
				state.SourceIDs[1] = 1
			case "invalid-source":
				state.SourceIDs[1] = 0
			case "missing-source":
				state.SourceIDs = nil
			case "cursor":
				state.ProcessedActivities = 2
			case "complete":
				state.Complete = true
			case "record-id":
				state.Data[0].ActivityID = 2
			case "invalid-index":
				negative := int64(-1)
				state.Data[0].Data[0].Index = &negative
			case "invalid-data":
				state.Data[0].Data[0].Sport = "private"
			case "wrong-range":
				state.EndDate = "2025-01-02"
			}
			key := workoutImportKey(client, q)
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
			if _, err := client.ImportActivityWorkoutsHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corruption accepted: %v", err)
			}
		})
	}
}

func TestActivityWorkoutsImportConcurrencyAndSizeLimit(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	dir := filepath.Join(t.TempDir(), "cache")
	q := workoutImportQuery()
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); fmt.Fprint(w, `[]`) }, Config{CacheDir: dir})
	seedWorkoutImportSource(t, client, q, 1, 2, 3)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportActivityWorkoutsHistory(context.Background(), q)
			if err != nil || !state.Complete || len(state.Data) != 3 {
				t.Errorf("concurrent import: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent imports repeated IDs")
	}
	// Each response fits the endpoint bound, but the combined archive exceeds it.
	var step WorkoutStep
	fields := reflect.ValueOf(&step).Elem()
	for i := 0; i < fields.NumField(); i++ {
		if fields.Field(i).Type() == reflect.TypeOf((*float64)(nil)) {
			value := math.MaxFloat64
			fields.Field(i).Set(reflect.ValueOf(&value))
		} else if fields.Field(i).Kind() == reflect.String {
			fields.Field(i).SetString(strings.Repeat("A", 64))
		}
	}
	payload := []ActivityWorkout{{Sport: "RUNNING", Steps: make([]WorkoutStep, 1000)}}
	for i := range payload[0].Steps {
		payload[0].Steps[i] = step
	}
	body, _ := json.Marshal(payload)
	dir = filepath.Join(t.TempDir(), "cache")
	oversized, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { w.Write(body) }, Config{CacheDir: dir})
	seedWorkoutImportSource(t, oversized, q, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	state, err := oversized.ImportActivityWorkoutsHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedActivities == 0 || state.ProcessedActivities >= 10 || state.Complete {
		t.Fatalf("archive size limit: %d %v", state.ProcessedActivities, err)
	}
	processed := state.ProcessedActivities
	oversized.Close()
	resumed, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("uncommitted cached workouts fetched") }, Config{CacheDir: dir})
	state, err = resumed.ImportActivityWorkoutsHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedActivities != processed || len(state.Data) != processed {
		t.Fatal("limit failure changed durable progress")
	}
}

func TestActivityWorkoutsImportPreservesRepeatedWorkoutsAndSeparateDetails(t *testing.T) {
	t.Parallel()
	q := workoutImportQuery()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		switch r.URL.Path {
		case "/activity-service/activity/1":
			fmt.Fprint(w, `{"activityId":1,"summaryDTO":{"distance":0}}`)
		case "/activity-service/activity/1/workouts":
			fmt.Fprint(w, `[{"index":0,"sport":"RUNNING","steps":[{"stepIndex":0,"durationType":"TIME","durationValue":0},{"stepIndex":0,"durationType":"TIME","durationValue":0}]},{"index":0,"sport":"RUNNING"}]`)
		default:
			t.Error("unexpected endpoint")
		}
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	seedWorkoutImportSource(t, client, q, 1)
	detailsQ := ActivityDetailsImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, MaxActivities: 1}
	details, err := client.ImportActivityDetailsHistory(context.Background(), detailsQ)
	if err != nil || !details.Complete {
		t.Fatalf("details import: %v", err)
	}
	state, err := client.ImportActivityWorkoutsHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 1 || len(state.Data[0].Data) != 2 || len(state.Data[0].Data[0].Steps) != 2 {
		t.Fatalf("workouts collapsed or caches collided: %v", err)
	}
	for range 2 {
		if _, err := client.ImportActivityDetailsHistory(context.Background(), detailsQ); err != nil {
			t.Fatal(err)
		}
		if _, err := client.ImportActivityWorkoutsHistory(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 2 {
		t.Fatal("separate completed imports fetched again")
	}
}
