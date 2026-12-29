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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func stressRefreshQuery() StressRefreshQuery {
	return StressRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-01-28", RefreshStartDate: "2024-01-01", RefreshEndDate: "2024-02-26", Revision: 1, MaxBatches: 20}
}
func stressRefreshKey(c *Client, q StressRefreshQuery) string {
	return c.cache.key(cacheRequest{"stress-refresh-v1", q.StartDate, q.EndDate})
}
func seedStressRefreshSource(t *testing.T, c *Client, q StressRefreshQuery, items ...StressSummary) string {
	t.Helper()
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	state := StressImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: int(end.Sub(start)/(24*time.Hour)) + 1, Complete: true, Data: append([]StressSummary{}, items...)}
	key := c.cache.key(cacheRequest{"stress-import-v1", q.StartDate, q.EndDate})
	data, _ := json.Marshal(state)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestStressRefreshRevisionsUpsertsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := stressRefreshQuery()
	var phase atomic.Int32
	var requests [][3]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/usersummary-service/stats/stress/daily/"), "/")
		if len(parts) != 2 {
			t.Error("incorrect stress path parameters")
			return
		}
		from, to := parts[0], parts[1]
		if !strings.HasPrefix(r.URL.Path, "/usersummary-service/stats/stress/daily/") || len(r.URL.Query()) != 0 {
			t.Error("incorrect stress request")
		}
		requests = append(requests, [3]string{fmt.Sprint(phase.Load()), from, to})
		switch phase.Load() {
		case 0:
			fmt.Fprint(w, `[{"calendarDate":"2024-01-01","values":{"overallStressLevel":100,"highStressDuration":30}},{"calendarDate":"2024-01-15","values":{"overallStressLevel":30}}]`)
		case 1:
			switch from {
			case "2024-01-01":
				fmt.Fprint(w, `[{"gps":{"latitude":45},"userProfileId":123,"description":"private","stressReadings":[[123,80]],"timestamp":"private","feedback":"private","activityId":456,"calendarDate":"2024-01-28","values":{"overallStressLevel":0,"highStressDuration":98.5,"mediumStressDuration":120.25,"lowStressDuration":0,"restStressDuration":null,"latitude":45,"unknownMetric":99}},{"calendarDate":"2024-01-01","values":{"overallStressLevel":80,"highStressDuration":null}},{"calendarDate":"2024-01-01","values":{"overallStressLevel":99}}]`)
			case "2024-01-29":
				fmt.Fprint(w, `[{"calendarDate":"2024-02-20","values":{"overallStressLevel":null,"highStressDuration":20}},{"calendarDate":"2024-02-25","values":{"overallStressLevel":40}}]`)
			case "2024-02-26":
				fmt.Fprint(w, `[]`)
			default:
				t.Error("unexpected window")
			}
		case 2:
			switch from {
			case "2024-01-01":
				fmt.Fprint(w, `[{"calendarDate":"2024-01-01","values":{"overallStressLevel":80}},{"calendarDate":"2024-01-28","values":{"overallStressLevel":60,"highStressDuration":null}}]`)
			case "2024-01-29":
				fmt.Fprint(w, `[{"calendarDate":"2024-02-20","values":{"highStressDuration":20}},{"calendarDate":"2024-02-24","values":{"overallStressLevel":0}}]`)
			case "2024-02-26":
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Error("unexpected second revision window")
			}
		case 3:
			fmt.Fprint(w, `null`)
		default:
			t.Error("unexpected revision")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	imported, err := client.ImportStressHistory(context.Background(), StressImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 20})
	if err != nil || !imported.Complete || len(imported.Data) != 2 {
		t.Fatalf("source import: %v", err)
	}
	source := filepath.Join(dir, client.cache.key(cacheRequest{"stress-import-v1", q.StartDate, q.EndDate})+".json")
	original, _ := os.ReadFile(source)
	if _, err := client.StressSummaries(context.Background(), "2024-01-01", "2024-01-28"); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	q.MaxBatches = 1
	state, err := client.RefreshStressHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 28 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 3 || *state.Data[0].Values.OverallStressLevel != 80 || *state.Data[2].Values.OverallStressLevel != 0 || *state.Data[2].Values.HighStressDuration != 98.5 || *state.Data[2].Values.MediumStressDuration != 120.25 || *state.Data[2].Values.LowStressDuration != 0 || state.Data[2].Values.RestStressDuration != nil || state.Data[0].Values.HighStressDuration != nil {
		t.Fatalf("first window: %+v %v", state, err)
	}
	other := q
	other.Revision = 2
	if _, err := client.RefreshStressHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("unfinished revision replaced")
	}
	other = q
	other.RefreshEndDate = "2024-02-27"
	if _, err := client.RefreshStressHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("resume changed bounds")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("historical import modified")
	}
	state.SeenDates[0] = "2023-01-01"
	*state.Data[0].Values.OverallStressLevel = 99
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.RefreshStressHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 57 || state.Added != 3 || state.Updated != 1 || len(state.SeenDates) != 4 || len(state.Data) != 5 || *state.Data[0].Values.OverallStressLevel != 80 || *state.Data[1].Values.OverallStressLevel != 30 || state.Data[3].Values.OverallStressLevel != nil {
		t.Fatalf("resume/dedup: %+v %v", state, err)
	}
	if _, err := resumed.RefreshStressHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshStressHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 1 || state.Updated != 1 || len(state.SeenDates)-state.Added-state.Updated != 2 || len(state.Data) != 6 || *state.Data[2].Values.OverallStressLevel != 60 || state.Data[2].Values.HighStressDuration != nil || state.Data[2].Values.MediumStressDuration != nil || *state.Data[4].Values.OverallStressLevel != 0 || *state.Data[5].Values.OverallStressLevel != 40 {
		t.Fatalf("fresh second revision: %+v %v", state, err)
	}
	old := q
	old.Revision = 1
	if _, err := resumed.RefreshStressHistory(context.Background(), old); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("old revision replayed")
	}
	skipped := q
	skipped.Revision = 4
	if _, err := resumed.RefreshStressHistory(context.Background(), skipped); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("skipped revision accepted")
	}
	phase.Store(3)
	q.Revision = 3
	q.RefreshEndDate = "2024-01-01"
	state, err = resumed.RefreshStressHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 1 || state.CoverageEndDate != "2024-02-26" || len(state.Data) != 6 || state.Added != 0 || state.Updated != 0 || !validStressRefresh(state, q) {
		t.Fatal("absent old correction lost newer dates")
	}
	want := [][3]string{{"0", "2024-01-01", "2024-01-28"}, {"1", "2024-01-01", "2024-01-28"}, {"1", "2024-01-29", "2024-02-25"}, {"1", "2024-02-26", "2024-02-26"}, {"2", "2024-01-01", "2024-01-28"}, {"2", "2024-01-29", "2024-02-25"}, {"2", "2024-02-26", "2024-02-26"}, {"3", "2024-01-01", "2024-01-01"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("incorrect/freshness requests: %v", requests)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed catalog fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.RefreshStressHistory(context.Background(), q)
	if err != nil || !state.Complete || exchanges.Load() != 0 {
		t.Fatal("completed refresh not durable")
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private catalog")
		}
		body, _ := os.ReadFile(path)
		for _, word := range []string{"gps", "latitude", "userProfileId", "description", "private", "stressReadings", "timestamp", "feedback", "activityId", "unknownMetric"} {
			if strings.Contains(string(body), word) {
				t.Fatalf("retained private field: %s", word)
			}
		}
	}
}

func TestStressRefreshFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "wrong-type", "bad-values", "bad-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			q := stressRefreshQuery()
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checkpoint string
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if strings.Split(strings.TrimPrefix(r.URL.Path, "/usersummary-service/stats/stress/daily/"), "/")[0] == "2024-01-01" {
					fmt.Fprint(w, `[{"calendarDate":"2024-01-01","values":{"overallStressLevel":0}}]`)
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
				case "missing-date":
					fmt.Fprint(w, `[{"values":{"overallStressLevel":40}}]`)
				case "wrong-date":
					fmt.Fprint(w, `[{"calendarDate":"2024-01-01"}]`)
				case "wrong-type":
					fmt.Fprint(w, `[{"calendarDate":"2024-01-29","values":{"overallStressLevel":"private"}}]`)
				case "bad-values":
					fmt.Fprint(w, `[{"calendarDate":"2024-01-29","values":[]}]`)
				case "bad-date":
					fmt.Fprint(w, `[{"calendarDate":"2024-02-30","values":{"overallStressLevel":10}}]`)
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `[{"calendarDate":"2024-01-29","values":{"overallStressLevel":0}}]`)
				}
			}, Config{CacheDir: dir})
			original := float64(100)
			seedStressRefreshSource(t, client, q, StressSummary{CalendarDate: "2024-01-01", Values: &StressValues{OverallStressLevel: &original}})
			checkpoint = filepath.Join(dir, stressRefreshKey(client, q)+".json")
			state, err := client.RefreshStressHistory(ctx, q)
			if err == nil || state.Complete || state.ProcessedDays != 28 || state.Added != 0 || state.Updated != 1 || len(state.Data) != 1 {
				t.Fatalf("failed window advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				switch strings.Split(strings.TrimPrefix(r.URL.Path, "/usersummary-service/stats/stress/daily/"), "/")[0] {
				case "2024-01-29":
					fmt.Fprint(w, `[{"calendarDate":"2024-01-29","values":{"overallStressLevel":0}}]`)
				case "2024-02-26":
					fmt.Fprint(w, `[]`)
				default:
					t.Error("committed window repeated")
				}
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshStressHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 57 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 2 || !validStressRefresh(state, q) {
				t.Fatalf("resume failed: %+v %v", state, err)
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

func TestStressRefreshValidationSourcesIsolationAndConcurrency(t *testing.T) {
	t.Parallel()
	q := stressRefreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.WriteHeader(http.StatusNoContent) }, Config{CacheDir: dir})
	for _, edit := range []func(*StressRefreshQuery){func(q *StressRefreshQuery) { q.Revision = 0 }, func(q *StressRefreshQuery) { q.MaxBatches = 0 }, func(q *StressRefreshQuery) { q.MaxBatches = 21 }, func(q *StressRefreshQuery) { q.RefreshStartDate = "2023-12-31" }, func(q *StressRefreshQuery) { q.RefreshEndDate = "2024-02-30" }, func(q *StressRefreshQuery) { q.RefreshEndDate = "9999-12-31" }, func(q *StressRefreshQuery) { q.EndDate = "2023-12-31" }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshStressHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid refresh accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshStressHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled/invalid refresh fetched")
	}
	if _, err := client.RefreshStressHistory(context.Background(), q); !errors.Is(err, ErrStressRefreshSource) {
		t.Fatal("missing source accepted")
	}
	source := seedStressRefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshStressHistory(context.Background(), q)
			if err != nil || !state.Complete || state.Data == nil {
				t.Errorf("concurrent refresh: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent refresh repeated windows")
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("isolated refresh fetched") }, cfg)
		if _, err := other.RefreshStressHistory(context.Background(), q); !errors.Is(err, ErrStressRefreshSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	other := q
	other.EndDate = "2024-01-30"
	if _, err := client.RefreshStressHistory(context.Background(), other); !errors.Is(err, ErrStressRefreshSource) {
		t.Fatal("source-range isolation failed")
	}
	checkpoint := filepath.Join(dir, stressRefreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	other = q
	other.Revision = 2
	if _, err := client.RefreshStressHistory(context.Background(), other); err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	state, err := client.RefreshStressHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Revision != 1 {
		t.Fatal("failed revision reset changed progress")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete StressImport
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.Complete = false
	incomplete.ProcessedDays = 0
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshStressHistory(context.Background(), q); !errors.Is(err, ErrStressRefreshSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshStressHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshStressHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.RefreshStressHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestStressRefreshCorruptionAndDateBounds(t *testing.T) {
	t.Parallel()
	q := stressRefreshQuery()
	for _, failure := range []string{"envelope", "duplicate-date", "missing-date", "seen", "cursor", "counter", "complete", "revision", "coverage", "future-seen", "nil-data", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt catalog fetched") }, Config{CacheDir: dir})
			state := StressRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.RefreshEndDate, Revision: 1, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, ProcessedDays: 28, SeenDates: []string{"2024-01-01"}, Updated: 1, Data: []StressSummary{{CalendarDate: "2024-01-01"}}}
			switch failure {
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].CalendarDate = ""
			case "seen":
				state.SeenDates = []string{"2024-01-02"}
			case "cursor":
				state.ProcessedDays = 1
			case "counter":
				state.Added = 1
			case "complete":
				state.Complete = true
			case "revision":
				state.Revision = 0
			case "coverage":
				state.CoverageEndDate = "2024-01-01"
			case "future-seen":
				state.SeenDates[0] = "2024-01-29"
				state.Data[0].CalendarDate = "2024-01-29"
			case "nil-data":
				state.Data = nil
			}
			key := stressRefreshKey(client, q)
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
			if _, err := client.RefreshStressHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt state accepted: %v", err)
			}
		})
	}
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2026-12-31", "2027-01-01"}, {"9999-12-31", "9999-12-31"}} {
		own := StressRefreshQuery{StartDate: dates[0], EndDate: dates[1], RefreshStartDate: dates[0], RefreshEndDate: dates[1], Revision: 1, MaxBatches: 1}
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"calendarDate":%q,"values":{"overallStressLevel":0}}]`, strings.Split(strings.TrimPrefix(r.URL.Path, "/usersummary-service/stats/stress/daily/"), "/")[0])
		}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
		seedStressRefreshSource(t, client, own)
		state, err := client.RefreshStressHistory(context.Background(), own)
		if err != nil || !state.Complete || len(state.Data) != 1 || !validStressRefresh(state, own) {
			t.Fatalf("boundary refresh failed: %v", err)
		}
		if _, err := client.RefreshStressHistory(context.Background(), own); err != nil {
			t.Fatal(err)
		}
	}
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[]`) }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate(q.StartDate)
	q.RefreshEndDate = start.AddDate(0, 0, MaxStressImportDays-1).Format(time.DateOnly)
	q.MaxBatches = 1
	seedStressRefreshSource(t, client, q)
	state, err := client.RefreshStressHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 28 {
		t.Fatal("maximum range or batch budget failed")
	}
	q.RefreshEndDate = start.AddDate(0, 0, MaxStressImportDays).Format(time.DateOnly)
	if _, err := client.RefreshStressHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) {
		t.Fatal("coverage limit accepted")
	}
}

func TestStressRefreshMissingAndEmptyValuesReplaceMeasurements(t *testing.T) {
	t.Parallel()
	q := stressRefreshQuery()
	q.EndDate = q.StartDate
	q.RefreshEndDate = q.StartDate
	var phase atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		switch phase.Load() {
		case 0:
			fmt.Fprintf(w, `[{"calendarDate":%q,"values":null}]`, q.StartDate)
		case 1:
			fmt.Fprintf(w, `[{"calendarDate":%q,"values":{}}]`, q.StartDate)
		case 2:
			fmt.Fprintf(w, `[{"calendarDate":%q,"values":{"overallStressLevel":12.5,"highStressDuration":0,"mediumStressDuration":30.5,"lowStressDuration":60.25,"restStressDuration":120.75}}]`, q.StartDate)
		}
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	value := 20.0
	seedStressRefreshSource(t, client, q, StressSummary{CalendarDate: q.StartDate, Values: &StressValues{OverallStressLevel: &value}})
	state, err := client.RefreshStressHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Updated != 1 || len(state.Data) != 1 || state.Data[0].Values != nil {
		t.Fatalf("null values did not replace old metrics: %+v %v", state, err)
	}
	phase.Store(1)
	q.Revision++
	state, err = client.RefreshStressHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Updated != 1 || state.Data[0].Values == nil || state.Data[0].Values.OverallStressLevel != nil {
		t.Fatalf("empty values became zero or absence: %+v %v", state, err)
	}
	phase.Store(2)
	q.Revision++
	state, err = client.RefreshStressHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Updated != 1 || len(state.Data) != 1 {
		t.Fatalf("fractional metrics update failed: %+v %v", state, err)
	}
	values := state.Data[0].Values
	if *values.OverallStressLevel != 12.5 || *values.HighStressDuration != 0 || *values.MediumStressDuration != 30.5 || *values.LowStressDuration != 60.25 || *values.RestStressDuration != 120.75 {
		t.Fatal("stress metrics changed")
	}
}
