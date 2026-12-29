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

const detailFixture = `{"activityId":123,"activityTypeDTO":{"typeId":1,"typeKey":"running","parentTypeId":17,"label":"private"},"summaryDTO":{"startTimeLocal":"2024-02-29T23:59:59.031","distance":5000.5,"duration":1800.25,"movingDuration":1790.5,"elapsedDuration":1900.5,"elevationGain":10.5,"elevationLoss":9.5,"averageSpeed":2.5,"maxSpeed":4.5,"calories":300.5,"bmrCalories":0,"averageHR":140.5,"maxHR":180.5,"minHR":60.5,"averagePower":200.5,"maxPower":300.5,"normalizedPower":210.5,"trainingEffect":3.5,"anaerobicTrainingEffect":0,"trainingStressScore":45.5,"intensityFactor":80.5,"averageRunCadence":170.5,"maxRunCadence":180.5,"averageBikeCadence":90.5,"averageSwimCadence":30.5,"steps":6000,"totalReps":0,"totalSets":2,"activeSets":1,"startLatitude":45,"endLongitude":-73,"startTimeGMT":"private","unknown":1},"splitSummaries":[{"messageIndex":0,"splitType":"INTERVAL_ACTIVE","noOfSplits":2,"startTimeLocal":"2024-03-01T00:01:00.000000001","distance":1000.5,"duration":360.5,"averagePower":210.5,"calories":0,"steps":null,"startLatitude":45,"endLongitude":-73,"description":"private"},{}],"activityUUID":"private","activityName":"private","description":"private","userProfileId":456,"metadataDTO":{"deviceId":987,"gps":{"latitude":45}},"locationName":"private","comments":[{"text":"private"}],"polyline":"private","unknown":1}`

func assertDetailPrivacy(t *testing.T, data []byte) {
	t.Helper()
	for _, word := range []string{"private", "Latitude", "Longitude", "coordinates", "gps", "polyline", "userProfile", "metadataDTO", "deviceId", "activityUUID", "activityName", "description", "locationName", "comments", "startTimeGMT", "unknown"} {
		if strings.Contains(string(data), word) {
			t.Fatalf("excluded activity detail field %q retained", word)
		}
	}
}

func TestActivityDetailsContractMeasurementsAndFiltering(t *testing.T) {
	t.Parallel()
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/activity-service/activity/123" || r.URL.RawQuery != "" {
			t.Error("incorrect detail request")
		}
		fmt.Fprint(w, detailFixture)
	})
	result, err := client.ActivityDetails(context.Background(), 123)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(result)
	assertDetailPrivacy(t, body)
	var raw, got map[string]any
	json.Unmarshal([]byte(detailFixture), &raw)
	json.Unmarshal(body, &got)
	expected := raw["summaryDTO"].(map[string]any)
	delete(expected, "startLatitude")
	delete(expected, "endLongitude")
	delete(expected, "startTimeGMT")
	delete(expected, "unknown")
	a, _ := json.Marshal(expected)
	b, _ := json.Marshal(got["summaryDTO"])
	if string(a) != string(b) {
		t.Fatalf("detail measurements changed: %s", b)
	}
	if result.ActivityID == nil || *result.ActivityID != 123 || result.ActivityType == nil || result.ActivityType.TypeKey != "running" || result.Summary == nil || len(result.SplitSummaries) != 2 {
		t.Fatal("missing detail structure")
	}
	split := result.SplitSummaries[0]
	if split.MessageIndex == nil || *split.MessageIndex != 0 || split.NoOfSplits == nil || *split.NoOfSplits != 2 || split.SplitType != "INTERVAL_ACTIVE" || split.Distance == nil || *split.Distance != 1000.5 || split.Calories == nil || *split.Calories != 0 || split.Steps != nil || split.StartTimeLocal != "2024-03-01T00:01:00.000000001" {
		t.Fatal("split measures or local time changed")
	}
	empty, _ := json.Marshal(result.SplitSummaries[1])
	if string(empty) != "{}" {
		t.Fatal("absent split measurements fabricated")
	}
}

func TestActivityDetailsInvalidIDAndCancellation(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected detail read") })
	for _, id := range []int64{0, -1, -9223372036854775808} {
		if _, err := client.ActivityDetails(context.Background(), id); err != ErrInvalidActivityID {
			t.Fatal("invalid activity ID accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ActivityDetails(ctx, 123); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid request authenticated")
	}
}

func TestActivityDetailsErrorsAndOptionalValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty", "{}", 200, nil}, {"null fields", `{"activityId":null,"activityTypeDTO":null,"summaryDTO":null,"splitSummaries":null}`, 200, nil},
		{"no content", "", 204, ErrNoData}, {"null", "null", 200, ErrNoData}, {"malformed", `{"private":`, 200, ErrInvalidResponse}, {"array", "[]", 200, ErrInvalidResponse},
		{"wrong id", `{"activityId":124}`, 200, ErrInvalidResponse}, {"negative id", `{"activityId":-1}`, 200, ErrInvalidResponse}, {"fractional id", `{"activityId":123.5}`, 200, ErrInvalidResponse},
		{"metric type", `{"summaryDTO":{"duration":"private"}}`, 200, ErrInvalidResponse}, {"summary shape", `{"summaryDTO":[]}`, 200, ErrInvalidResponse}, {"split shape", `{"splitSummaries":{}}`, 200, ErrInvalidResponse},
		{"date only", `{"summaryDTO":{"startTimeLocal":"2024-02-29"}}`, 200, ErrInvalidResponse}, {"search time rejected", `{"summaryDTO":{"startTimeLocal":"2024-02-29 23:59:59"}}`, 200, ErrInvalidResponse},
		{"invalid date", `{"summaryDTO":{"startTimeLocal":"2026-02-29T12:00:00.001"}}`, 200, ErrInvalidResponse}, {"UTC rejected", `{"summaryDTO":{"startTimeLocal":"2024-02-29T12:00:00.001Z"}}`, 200, ErrInvalidResponse},
		{"invalid split time", `{"splitSummaries":[{"startTimeLocal":"private"}]}`, 200, ErrInvalidResponse}, {"invalid split type", `{"splitSummaries":[{"splitType":"private"}]}`, 200, ErrInvalidResponse}, {"invalid type", `{"activityTypeDTO":{"typeKey":"private text"}}`, 200, ErrInvalidResponse},
		{"negative split count", `{"splitSummaries":[{"noOfSplits":-1}]}`, 200, ErrInvalidResponse}, {"too many splits", `{"splitSummaries":[` + strings.Repeat(`{},`, 1000) + `{}]}`, 200, ErrInvalidResponse},
		{"forbidden", "private", 403, &HTTPError{StatusCode: 403}}, {"not found", "private", 404, &HTTPError{StatusCode: 404}}, {"rate limited", "private", 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}, Config{CacheDir: dir})
			result, err := client.ActivityDetails(context.Background(), 123)
			var wantHTTP *HTTPError
			if errors.As(tc.want, &wantHTTP) {
				assertHTTPError(t, err, wantHTTP.StatusCode)
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("want %v got %v", tc.want, err)
			}
			if err != nil && (result != nil || strings.Contains(err.Error(), "private")) {
				t.Fatal("partial data or private error returned")
			}
			if err == nil && (result == nil || result.Summary != nil || len(result.SplitSummaries) != 0) {
				t.Fatal("missing measurements fabricated")
			}
			if tc.want == ErrInvalidResponse {
				files, _ := os.ReadDir(dir)
				if len(files) != 0 {
					t.Fatal("invalid detail persisted")
				}
			}
		})
	}
}

func TestActivityDetailsCacheIsolationRestartAndFreshness(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprint(w, strings.Replace(detailFixture, `"activityId":123`, `"activityId":`+strings.TrimPrefix(r.URL.Path, "/activity-service/activity/"), 1))
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir, CachePolicy: CachePolicy{RecentTTL: time.Second}})
	clock := useVirtualClock(client)
	first, err := client.ActivityDetails(context.Background(), 123)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(first)
	*first.Summary.Distance = 999
	first.ActivityType.TypeKey = "cycling"
	first.SplitSummaries[0].SplitType = "INTERVAL_REST"
	*first.ActivityID = 999
	second, err := client.ActivityDetails(context.Background(), 123)
	got, _ := json.Marshal(second)
	if err != nil || string(got) != string(want) || reads.Load() != 1 {
		t.Fatal("detail cache mutated", err)
	}
	if _, err := client.ActivityDetails(context.Background(), 124); err != nil || reads.Load() != 2 {
		t.Fatal("ID cache isolation failed", err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir, CachePolicy: CachePolicy{RecentTTL: time.Second}})
	restarted.now = func() time.Time { return clock.now }
	second, err = restarted.ActivityDetails(context.Background(), 123)
	got, _ = json.Marshal(second)
	if err != nil || string(got) != string(want) || exchanges.Load() != 0 || reads.Load() != 2 {
		t.Fatal("restart cache miss", err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 2 {
		t.Fatal("unexpected detail records")
	}
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("detail cache not private")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		assertDetailPrivacy(t, body)
	}
	clock.now = clock.now.Add(time.Second)
	if _, err := restarted.ActivityDetails(context.Background(), 123); err != nil || reads.Load() != 3 {
		t.Fatal("historical ID read did not expire on recent TTL", err)
	}
}

func TestActivityDetailsRejectsMismatchedCachedID(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); fmt.Fprint(w, detailFixture) }, Config{CacheDir: dir})
	if _, err := client.ActivityDetails(context.Background(), 123); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal("missing cache record")
	}
	body, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var entry cacheEntry
	if json.Unmarshal(body, &entry) != nil {
		t.Fatal("invalid cache metadata")
	}
	entry.Data = json.RawMessage(`{"activityId":124,"summaryDTO":{"distance":999}}`)
	if err := client.cache.save(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	value, err := client.ActivityDetails(context.Background(), 123)
	if err != nil || reads.Load() != 2 || value.ActivityID == nil || *value.ActivityID != 123 || value.Summary == nil || *value.Summary.Distance != 5000.5 {
		t.Fatal("mismatched cached activity returned", err)
	}
}
