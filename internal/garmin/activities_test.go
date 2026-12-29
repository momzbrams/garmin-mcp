package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

const activityFixture = `{"activityId":123,"startTimeLocal":"2026-12-01 23:59:59","activityType":{"typeId":1,"typeKey":"running","parentTypeId":17,"displayName":"private"},"distance":5000.5,"duration":1800.25,"elapsedDuration":1900.5,"movingDuration":1799.5,"elevationGain":10.5,"elevationLoss":9.5,"averageSpeed":2.5,"maxSpeed":4.5,"calories":300.5,"bmrCalories":0,"averageHR":140.5,"maxHR":180.5,"steps":6000,"avgPower":200.5,"maxPower":300.5,"aerobicTrainingEffect":3.5,"anaerobicTrainingEffect":0,"activityName":"private","description":"private","ownerId":987,"ownerFullName":"private","ownerProfileImageUrlSmall":"https://private.invalid","startTimeGMT":"2026-12-02 04:59:59","startLatitude":45,"startLongitude":-73,"endLatitude":46,"endLongitude":-74,"gps":{"coordinates":[45,-73]},"comments":[{"text":"private"}],"locationName":"private","polyline":"private","unknown":1}`

func TestSearchActivitiesContractMeasurementsAndPrivacy(t *testing.T) {
	t.Parallel()
	q := ActivitySearch{StartDate: "2026-12-01", EndDate: "2026-12-01", Start: 7, Limit: 2}
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path != "/activitylist-service/activities/search/activities" || len(query) != 7 || query.Get("startDate") != q.StartDate || query.Get("endDate") != q.EndDate || query.Get("start") != "7" || query.Get("limit") != "2" || query.Get("sortBy") != "startLocal" || query.Get("sortOrder") != "desc" || query.Get("excludeChildren") != "true" {
			t.Error("incorrect activity search request")
		}
		fmt.Fprintf(w, "[%s,{}]", activityFixture)
	})
	items, err := client.SearchActivities(context.Background(), q)
	if err != nil || len(items) != 2 {
		t.Fatalf("search failed: %v", err)
	}
	item := items[0]
	if item.ActivityID == nil || *item.ActivityID != 123 || item.StartTimeLocal != "2026-12-01 23:59:59" || item.ActivityType == nil || item.ActivityType.TypeKey != "running" || *item.ActivityType.TypeID != 1 || *item.ActivityType.ParentTypeID != 17 || item.Steps == nil || *item.Steps != 6000 {
		t.Fatal("activity identity, local date, type or steps changed")
	}
	for _, tc := range []struct {
		got  *float64
		want float64
	}{
		{item.Distance, 5000.5}, {item.Duration, 1800.25}, {item.ElapsedDuration, 1900.5}, {item.MovingDuration, 1799.5}, {item.ElevationGain, 10.5}, {item.ElevationLoss, 9.5}, {item.AverageSpeed, 2.5}, {item.MaxSpeed, 4.5}, {item.Calories, 300.5}, {item.BMRCalories, 0}, {item.AverageHR, 140.5}, {item.MaxHR, 180.5}, {item.AvgPower, 200.5}, {item.MaxPower, 300.5}, {item.AerobicTrainingEffect, 3.5}, {item.AnaerobicTrainingEffect, 0},
	} {
		if tc.got == nil || *tc.got != tc.want {
			t.Fatal("activity measurement changed")
		}
	}
	absent, _ := json.Marshal(items[1])
	if string(absent) != "{}" {
		t.Fatal("absent fields fabricated values")
	}
	data, _ := json.Marshal(items)
	assertActivityPrivacy(t, data)
}

func assertActivityPrivacy(t *testing.T, data []byte) {
	t.Helper()
	for _, excluded := range []string{"private", "Latitude", "Longitude", "coordinates", "gps", "owner", "Profile", "activityName", "description", "comments", "locationName", "polyline", "startTimeGMT", "unknown"} {
		if strings.Contains(string(data), excluded) {
			t.Fatalf("activity retained excluded field %q", excluded)
		}
	}
}

func TestSearchActivitiesInvalidInputBeforeNetwork(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected activity request") })
	for _, q := range []ActivitySearch{
		{"", "2026-12-01", 0, 20}, {"2026-12-01", "../profile", 0, 20}, {"2026-02-29", "2026-03-01", 0, 20}, {"2026-12-02", "2026-12-01", 0, 20}, {"2024-01-01", "2025-01-01", 0, 20}, {"0001-01-01", "9999-12-31", 0, 20},
		{"2026-12-01", "2026-12-01", -1, 20}, {"2026-12-01", "2026-12-01", MaxActivityOffset + 1, 20}, {"2026-12-01", "2026-12-01", 0, 0}, {"2026-12-01", "2026-12-01", 0, -1}, {"2026-12-01", "2026-12-01", 0, 100},
	} {
		if result, err := client.SearchActivities(context.Background(), q); err == nil || result != nil {
			t.Fatal("invalid activity query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.SearchActivities(ctx, ActivitySearch{"2026-12-01", "2026-12-01", 0, 20}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled search accepted")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid search authenticated")
	}
}

func TestSearchActivitiesCalendarAndPaginationBoundaries(t *testing.T) {
	t.Parallel()
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2024-01-01", "2024-12-31"}, {"2026-12-31", "2027-01-01"}} {
		t.Run(dates[0], func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `[{"startTimeLocal":%q,"distance":0,"steps":0}]`, dates[1]+" 00:00:00")
			})
			items, err := client.SearchActivities(context.Background(), ActivitySearch{dates[0], dates[1], MaxActivityOffset, 99})
			if err != nil || len(items) != 1 || items[0].Distance == nil || *items[0].Distance != 0 || items[0].Steps == nil || *items[0].Steps != 0 {
				t.Fatalf("boundary query failed: %v", err)
			}
		})
	}
}

func TestSearchActivitiesErrorsAndMissingFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty", "[]", 200, nil}, {"optional fields", `[{"activityId":null,"startTimeLocal":null,"activityType":null,"distance":null}]`, 200, nil},
		{"no content", "", 204, ErrNoData}, {"null", "null", 200, ErrNoData}, {"malformed", `[{"private":"secret"`, 200, ErrInvalidResponse}, {"wrong shape", `{}`, 200, ErrInvalidResponse},
		{"wrong metric", `[{"duration":"private"}]`, 200, ErrInvalidResponse}, {"fractional id", `[{"activityId":1.5}]`, 200, ErrInvalidResponse}, {"negative id", `[{"activityId":-1}]`, 200, ErrInvalidResponse},
		{"date only", `[{"startTimeLocal":"2026-12-01"}]`, 200, ErrInvalidResponse}, {"invalid time", `[{"startTimeLocal":"2026-12-01 24:00:00"}]`, 200, ErrInvalidResponse}, {"UTC rejected", `[{"startTimeLocal":"2026-12-01T00:00:00Z"}]`, 200, ErrInvalidResponse},
		{"outside date", `[{"startTimeLocal":"2026-12-02 00:00:00"}]`, 200, ErrInvalidResponse}, {"invalid date", `[{"startTimeLocal":"2026-02-29 00:00:00"}]`, 200, ErrInvalidResponse},
		{"type text", `[{"activityType":{"typeKey":"private secret"}}]`, 200, ErrInvalidResponse}, {"type URL", `[{"activityType":{"typeKey":"https://private.invalid"}}]`, 200, ErrInvalidResponse}, {"negative type", `[{"activityType":{"typeId":-1}}]`, 200, ErrInvalidResponse},
		{"type shape", `[{"activityType":[]}]`, 200, ErrInvalidResponse}, {"excess page", `[{},{}]`, 200, ErrInvalidResponse},
		{"forbidden", "private", 403, &HTTPError{StatusCode: 403}}, {"rate limited", "private", 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}, Config{CacheDir: dir})
			items, err := client.SearchActivities(context.Background(), ActivitySearch{"2026-12-01", "2026-12-01", 0, 1})
			var expectedHTTP *HTTPError
			if errors.As(tc.want, &expectedHTTP) {
				assertHTTPError(t, err, expectedHTTP.StatusCode)
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("want %v got %v", tc.want, err)
			}
			if err != nil && (items != nil || strings.Contains(err.Error(), "private")) {
				t.Fatal("partial result or private error")
			}
			if err == nil && items == nil {
				t.Fatal("successful dataset became null")
			}
			if tc.want == ErrInvalidResponse {
				files, _ := os.ReadDir(dir)
				if len(files) != 0 {
					t.Fatal("invalid page was cached")
				}
			}
		})
	}
}

func TestSearchActivitiesPersistentPageIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		start, _ := strconv.Atoi(r.URL.Query().Get("start"))
		fmt.Fprintf(w, "[%s]", strings.Replace(activityFixture, `"activityId":123`, `"activityId":`+strconv.Itoa(123+start), 1))
	}, Config{CacheDir: dir})
	q := ActivitySearch{"2026-12-01", "2026-12-01", 0, 1}
	first, err := client.SearchActivities(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(first)
	*first[0].Distance = 999
	first[0].ActivityType.TypeKey = "cycling"
	first[0].StartTimeLocal = "2026-12-02 00:00:00"
	for range 2 {
		items, err := client.SearchActivities(context.Background(), q)
		got, _ := json.Marshal(items)
		if err != nil || string(got) != string(want) {
			t.Fatal("mutable cached page", err)
		}
	}
	second := q
	second.Start = 1
	items, err := client.SearchActivities(context.Background(), second)
	if err != nil || *items[0].ActivityID != 124 {
		t.Fatal("offset reused another page")
	}
	resized := q
	resized.Limit = 2
	if _, err := client.SearchActivities(context.Background(), resized); err != nil {
		t.Fatal(err)
	}
	expanded := q
	expanded.EndDate = "2026-12-02"
	if _, err := client.SearchActivities(context.Background(), expanded); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 4 {
		t.Fatal("page/range keys not isolated")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("cached page contacted upstream") }, Config{CacheDir: dir})
	result, err := restarted.SearchActivities(context.Background(), q)
	got, _ := json.Marshal(result)
	if err != nil || string(got) != string(want) || exchanges.Load() != 0 {
		t.Fatal("restart missed private cache", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 4 {
		t.Fatal("unexpected cache records")
	}
	info, _ := os.Stat(dir)
	if info.Mode().Perm() != 0700 {
		t.Fatal("cache directory not private")
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("record not private")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		assertActivityPrivacy(t, body)
	}
}

func TestSearchActivitiesRejectsInvalidCachedPages(t *testing.T) {
	t.Parallel()
	for _, body := range []string{`[{},{}]`, `[{"startTimeLocal":"2026-12-02 00:00:00"}]`, `[{"activityType":{"typeKey":"private text"}}]`} {
		t.Run(body, func(t *testing.T) {
			var reads atomic.Int32
			dir := t.TempDir()
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); fmt.Fprintf(w, "[%s]", activityFixture) }, Config{CacheDir: dir})
			q := ActivitySearch{"2026-12-01", "2026-12-01", 0, 1}
			if _, err := client.SearchActivities(context.Background(), q); err != nil {
				t.Fatal(err)
			}
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 1 {
				t.Fatal("missing cache page")
			}
			filename := files[0].Name()
			stored, err := client.cache.root.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			var entry cacheEntry
			if json.Unmarshal(stored, &entry) != nil {
				t.Fatal("invalid cache metadata")
			}
			entry.Data = json.RawMessage(body)
			if err := client.cache.save(context.Background(), entry); err != nil {
				t.Fatal(err)
			}
			items, err := client.SearchActivities(context.Background(), q)
			if err != nil || len(items) != 1 || items[0].ActivityID == nil || *items[0].ActivityID != 123 || reads.Load() != 2 {
				t.Fatal("invalid cached activity page was served", err)
			}
		})
	}
}
