package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const workoutFixture = `[{"index":0,"sport":"RUNNING","multisportSet":255,"workoutName":"private-workout","timeCreated":"private-workout","manufacturer":"private-workout","workoutPhrase":"private-workout","userProfileId":987,"gps":{"latitude":45},"steps":[{"stepIndex":0,"intensity":"WARMUP","durationType":"TIME","durationValue":300.5,"targetType":"HEART_RATE","targetValue":0,"targetValueLow":250,"targetValueHigh":270,"equipmentType":"NONE","exerciseCategory":"BENCH_PRESS","exerciseName":"BARBELL_BENCH_PRESS","exerciseWeightValue":20.5,"weightDisplayUnit":"POUND","name":"private-workout","notes":"private-workout","gps":{"longitude":-73}},{"stepIndex":1,"intensity":"ACTIVE","durationType":"REPEAT_UNTIL_STEPS_CMPLT","durationValue":0,"targetType":"OPEN","targetValue":3},{"stepIndex":2,"durationType":"DISTANCE","durationValue":1000.5,"targetType":"POWER","targetValueLow":1200,"targetValueHigh":1300},{"stepIndex":3,"durationType":"REPS","durationValue":10,"exerciseWeightValue":0},{}]},{"index":1,"sport":"CYCLING","multisportSet":100}]`

func assertWorkoutPrivacy(t *testing.T, body []byte) {
	t.Helper()
	for _, word := range []string{"private-workout", "workoutName", "timeCreated", "manufacturer", "workoutPhrase", "userProfile", "gps", "latitude", "longitude", `"name"`, `"notes"`, "unknown"} {
		if strings.Contains(string(body), word) {
			t.Fatalf("workout retained private field %q", word)
		}
	}
}

func TestActivityWorkoutsContractMeasurementsAndPrivacy(t *testing.T) {
	t.Parallel()
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/activity-service/activity/123/workouts" || r.URL.RawQuery != "" {
			t.Error("incorrect workouts request")
		}
		fmt.Fprint(w, workoutFixture)
	})
	items, err := client.ActivityWorkouts(context.Background(), 123)
	if err != nil || len(items) != 2 || len(items[0].Steps) != 5 {
		t.Fatalf("workouts read failed: %v", err)
	}
	body, _ := json.Marshal(items)
	assertWorkoutPrivacy(t, body)
	var expected any
	json.Unmarshal([]byte(workoutFixture), &expected)
	var clean func(any)
	clean = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			for _, key := range []string{"workoutName", "timeCreated", "manufacturer", "workoutPhrase", "userProfileId", "gps", "name", "notes"} {
				delete(value, key)
			}
			for _, child := range value {
				clean(child)
			}
		case []any:
			for _, child := range value {
				clean(child)
			}
		}
	}
	clean(expected)
	want, _ := json.Marshal(expected)
	var actual any
	json.Unmarshal(body, &actual)
	got, _ := json.Marshal(actual)
	if string(got) != string(want) {
		t.Fatalf("workout codes/values/order changed: %s", got)
	}
	first := items[0].Steps[0]
	if first.TargetValue == nil || *first.TargetValue != 0 || first.TargetValueLow == nil || *first.TargetValueLow != 250 || first.ExerciseWeightValue == nil || *first.ExerciseWeightValue != 20.5 || first.WeightDisplayUnit != "POUND" {
		t.Fatal("encoded target, measured zero or kg weight changed")
	}
	repeat := items[0].Steps[1]
	if repeat.DurationValue == nil || *repeat.DurationValue != 0 || repeat.TargetValue == nil || *repeat.TargetValue != 3 {
		t.Fatal("repeat instruction was expanded or converted")
	}
	empty, _ := json.Marshal(items[0].Steps[4])
	if string(empty) != "{}" {
		t.Fatal("missing step values fabricated")
	}
}

func TestActivityWorkoutsErrorsAndOptionalFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty", `[]`, 200, nil}, {"missing fields", `[{}]`, 200, nil}, {"null fields", `[{"index":null,"sport":null,"multisportSet":null,"steps":null}]`, 200, nil},
		{"null steps", `[{"steps":[{"stepIndex":null,"durationValue":null,"targetValue":null,"exerciseWeightValue":null}]}]`, 200, nil},
		{"no data", "", 204, ErrNoData}, {"null", "null", 200, ErrNoData}, {"malformed", `[{"private-workout":`, 200, ErrInvalidResponse}, {"object", `{}`, 200, ErrInvalidResponse},
		{"steps object", `[{"steps":{}}]`, 200, ErrInvalidResponse}, {"wrong numeric type", `[{"steps":[{"durationValue":"private-workout"}]}]`, 200, ErrInvalidResponse},
		{"fractional index", `[{"index":0.5}]`, 200, ErrInvalidResponse}, {"negative index", `[{"index":-1}]`, 200, ErrInvalidResponse}, {"overflow index", `[{"index":2147483648}]`, 200, ErrInvalidResponse}, {"negative step", `[{"steps":[{"stepIndex":-1}]}]`, 200, ErrInvalidResponse},
		{"invalid sport", `[{"sport":"private workout"}]`, 200, ErrInvalidResponse}, {"lowercase code", `[{"steps":[{"targetType":"power"}]}]`, 200, ErrInvalidResponse}, {"long code", `[{"steps":[{"intensity":"` + strings.Repeat("A", 65) + `"}]}]`, 200, ErrInvalidResponse},
		{"URL code", `[{"steps":[{"exerciseName":"https://private.invalid"}]}]`, 200, ErrInvalidResponse}, {"invalid grouping", `[{"multisportSet":256}]`, 200, ErrInvalidResponse}, {"negative grouping", `[{"multisportSet":-1}]`, 200, ErrInvalidResponse},
		{"too many workouts", `[` + strings.Repeat(`{},`, 100) + `{}]`, 200, ErrInvalidResponse}, {"too many steps", `[{"steps":[` + strings.Repeat(`{},`, 1000) + `{}]}]`, 200, ErrInvalidResponse},
		{"forbidden", "private-workout", 403, &HTTPError{StatusCode: 403}}, {"not found", "private-workout", 404, &HTTPError{StatusCode: 404}}, {"rate limited", "private-workout", 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}, Config{CacheDir: dir})
			items, err := client.ActivityWorkouts(context.Background(), 123)
			var wantHTTP *HTTPError
			if errors.As(tc.want, &wantHTTP) {
				assertHTTPError(t, err, wantHTTP.StatusCode)
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("want %v got %v", tc.want, err)
			}
			if err != nil && (items != nil || strings.Contains(err.Error(), "private-workout")) {
				t.Fatal("partial workout or private error returned")
			}
			if err == nil && items == nil {
				t.Fatal("successful workouts became null")
			}
			if tc.want == ErrInvalidResponse {
				files, _ := os.ReadDir(dir)
				if len(files) != 0 {
					t.Fatal("invalid workouts persisted")
				}
			}
		})
	}
}

func TestActivityWorkoutsInputAndBoundaries(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/activity-service/activity/9223372036854775807/workouts" {
			t.Error("int64 activity ID changed")
		}
		fmt.Fprint(w, `[{"index":2147483647,"sport":"`+"A"+strings.Repeat("_1", 31)+"A"+`","multisportSet":0,"steps":[`+strings.Repeat(`{},`, 999)+`{}]},`+strings.Repeat(`{},`, 98)+`{}]`)
	})
	for _, id := range []int64{0, -1} {
		if _, err := client.ActivityWorkouts(context.Background(), id); err != ErrInvalidActivityID {
			t.Fatal("invalid activity ID accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ActivityWorkouts(ctx, 123); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/canceled request authenticated")
	}
	items, err := client.ActivityWorkouts(context.Background(), 9223372036854775807)
	if err != nil || len(items) != 100 || len(items[0].Steps) != 1000 {
		t.Fatal("valid workout boundary rejected", err)
	}
}

func TestActivityWorkoutsPersistentCache(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		body := workoutFixture
		if strings.Contains(r.URL.Path, "/124/") {
			body = `[{"index":10}]`
		}
		fmt.Fprint(w, body)
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir, CachePolicy: CachePolicy{RecentTTL: time.Second}})
	clock := useVirtualClock(client)
	items, err := client.ActivityWorkouts(context.Background(), 123)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(items)
	*items[0].Index = 999
	items[0].Sport = "CHANGED"
	*items[0].Steps[0].TargetValueLow = 999
	items[0].Steps[1].DurationType = "CHANGED"
	second, err := client.ActivityWorkouts(context.Background(), 123)
	got, _ := json.Marshal(second)
	if err != nil || string(got) != string(want) || reads.Load() != 1 {
		t.Fatal("mutable workout cache", err)
	}
	other, err := client.ActivityWorkouts(context.Background(), 124)
	if err != nil || *other[0].Index != 10 || reads.Load() != 2 {
		t.Fatal("workout ID cache isolation failed", err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir, CachePolicy: CachePolicy{RecentTTL: time.Second}})
	restarted.now = func() time.Time { return clock.now }
	second, err = restarted.ActivityWorkouts(context.Background(), 123)
	got, _ = json.Marshal(second)
	if err != nil || string(got) != string(want) || exchanges.Load() != 0 || reads.Load() != 2 {
		t.Fatal("workout restart cache miss", err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 2 {
		t.Fatal("expected independent workout records")
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("workout directory not private")
	}
	var firstRecord cacheEntry
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("workout record not private")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		assertWorkoutPrivacy(t, body)
		var entry cacheEntry
		if json.Unmarshal(body, &entry) != nil {
			t.Fatal("invalid metadata")
		}
		if strings.Contains(string(entry.Data), "RUNNING") {
			firstRecord = entry
		}
	}
	firstRecord.Data = json.RawMessage(`[{"steps":[{"targetType":"private text"}]}]`)
	if err := restarted.cache.save(context.Background(), firstRecord); err != nil {
		t.Fatal(err)
	}
	second, err = restarted.ActivityWorkouts(context.Background(), 123)
	got, _ = json.Marshal(second)
	if err != nil || string(got) != string(want) || reads.Load() != 3 {
		t.Fatal("invalid cached workout was served", err)
	}
	clock.now = clock.now.Add(time.Second)
	if _, err := restarted.ActivityWorkouts(context.Background(), 123); err != nil || reads.Load() != 4 {
		t.Fatal("workout cache did not expire", err)
	}
}
