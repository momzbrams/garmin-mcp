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

func spo2RefreshQuery() SpO2RefreshQuery {
	return SpO2RefreshQuery{StartDate: "2024-02-27", EndDate: "2024-02-28", RefreshStartDate: "2024-02-27", RefreshEndDate: "2024-03-01", Revision: 1, MaxBatches: 20}
}
func spo2RefreshKey(c *Client, q SpO2RefreshQuery) string {
	return c.cache.key(cacheRequest{"spo2-refresh-v1", q.StartDate, q.EndDate})
}
func seedSpO2RefreshSource(t *testing.T, c *Client, q SpO2RefreshQuery, items ...SpO2) string {
	t.Helper()
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	state := SpO2Import{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: int(end.Sub(start)/(24*time.Hour)) + 1, Complete: true, Data: append([]SpO2{}, items...)}
	key := c.cache.key(cacheRequest{"spo2-import-v1", q.StartDate, q.EndDate})
	data, _ := json.Marshal(state)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestSpO2RefreshRevisionsUpsertsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := spo2RefreshQuery()
	var phase atomic.Int32
	var requests [][2]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		date := strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/")
		if r.URL.Path != "/wellness-service/wellness/daily/spo2acclimation/"+date || len(r.URL.Query()) != 0 {
			t.Error("incorrect SpO2 request")
		}
		requests = append(requests, [2]string{fmt.Sprint(phase.Load()), date})
		if phase.Load() == 0 {
			if date == q.StartDate {
				fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":100,"latestSpO2":99}`, date)
			} else {
				fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":30}`, date)
			}
			return
		}
		switch date {
		case "2024-02-27":
			fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":98.5,"lowestSpO2":null}`, date)
		case "2024-02-28":
			if phase.Load() == 2 {
				fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":96.25}`, date)
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
		case "2024-02-29":
			fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":0,"latestSpO2":99,"lowestSpO2":0,"lastSevenDaysAvgSpO2":97.25,"avgSleepSpO2":96.5,"avgTomorrowSleepSpO2":95.75,"spO2SingleValues":[[123,99]],"spO2SingleValuesDescriptorList":["private"],"spO2HourlyAverages":[[123,99]],"monitoringEnvironmentValues":[[123,1]],"latestSpO2TimestampGMT":"private-time","gps":{"latitude":45},"userProfileId":123,"description":"private"}`, date)
		case "2024-03-01":
			fmt.Fprint(w, `null`)
		default:
			t.Error("unexpected day")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	imported, err := client.ImportSpO2History(context.Background(), SpO2ImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 20})
	if err != nil || !imported.Complete || len(imported.Data) != 2 {
		t.Fatalf("source import: %v", err)
	}
	source := filepath.Join(dir, client.cache.key(cacheRequest{"spo2-import-v1", q.StartDate, q.EndDate})+".json")
	original, _ := os.ReadFile(source)
	if _, err := client.DailySpO2(context.Background(), q.StartDate); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	q.MaxBatches = 1
	state, err := client.RefreshSpO2History(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 || state.Updated != 1 || state.Added != 0 || *state.Data[0].AverageSpO2 != 98.5 || state.Data[0].LatestSpO2 != nil || state.Data[0].LowestSpO2 != nil {
		t.Fatalf("first day: %+v %v", state, err)
	}
	other := q
	other.Revision = 2
	if _, err := client.RefreshSpO2History(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("unfinished revision replaced")
	}
	other = q
	other.RefreshEndDate = "2024-03-02"
	if _, err := client.RefreshSpO2History(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("changed resume bounds accepted")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("source modified")
	}
	*state.Data[0].AverageSpO2 = 999
	state.Data[0].CalendarDate = "2023-01-01"
	state.SeenDates[0] = "2023-01-01"
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.RefreshSpO2History(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 4 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 3 || len(state.SeenDates) != 2 || *state.Data[0].AverageSpO2 != 98.5 || *state.Data[1].AverageSpO2 != 30 || *state.Data[2].AverageSpO2 != 0 || *state.Data[2].LatestSpO2 != 99 || *state.Data[2].LowestSpO2 != 0 || *state.Data[2].LastSevenDaysAvgSpO2 != 97.25 || *state.Data[2].AvgSleepSpO2 != 96.5 || *state.Data[2].AvgTomorrowSleepSpO2 != 95.75 {
		t.Fatalf("resume: %+v %v", state, err)
	}
	if _, err := resumed.RefreshSpO2History(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshSpO2History(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 0 || state.Updated != 1 || len(state.SeenDates)-state.Updated != 2 || len(state.Data) != 3 || *state.Data[1].AverageSpO2 != 96.25 {
		t.Fatalf("fresh revision: %+v %v", state, err)
	}
	for _, rev := range []int64{1, 4} {
		other = q
		other.Revision = rev
		if _, err := resumed.RefreshSpO2History(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
			t.Fatal("old/skipped revision accepted")
		}
	}
	q.Revision = 3
	q.RefreshEndDate = q.StartDate
	state, err = resumed.RefreshSpO2History(context.Background(), q)
	if err != nil || !state.Complete || state.CoverageEndDate != "2024-03-01" || len(state.Data) != 3 || state.Updated != 0 || !validSpO2Refresh(state, q) {
		t.Fatal("old correction lost newer dates")
	}
	want := [][2]string{{"0", "2024-02-27"}, {"0", "2024-02-28"}, {"1", "2024-02-27"}, {"1", "2024-02-28"}, {"1", "2024-02-29"}, {"1", "2024-03-01"}, {"2", "2024-02-27"}, {"2", "2024-02-28"}, {"2", "2024-02-29"}, {"2", "2024-03-01"}, {"2", "2024-02-27"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("freshness/targeted requests: %v", requests)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed refresh fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.RefreshSpO2History(context.Background(), q)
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
		for _, word := range []string{"gps", "latitude", "userProfileId", "description", "private", "spO2SingleValues", "spO2HourlyAverages", "monitoringEnvironment", "Timestamp"} {
			if strings.Contains(string(body), word) {
				t.Fatalf("private field retained: %s", word)
			}
		}
	}
}

func TestSpO2RefreshFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "wrong-type", "object-date", "null-date", "empty-date", "bad-date", "fraction", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			q := spo2RefreshQuery()
			q.RefreshEndDate = "2024-02-29"
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checkpoint string
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/")
				if date == q.StartDate {
					fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":0}`, date)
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
					fmt.Fprint(w, `{"averageSpO2":300}`)
				case "wrong-date":
					fmt.Fprintf(w, `{"calendarDate":%q}`, q.StartDate)
				case "wrong-type":
					fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":"private"}`, date)
				case "object-date":
					fmt.Fprintf(w, `{"calendarDate":{"localDate":%q},"averageSpO2":60}`, date)
				case "null-date":
					fmt.Fprint(w, `{"calendarDate":null,"averageSpO2":60}`)
				case "empty-date":
					fmt.Fprint(w, `{"calendarDate":{},"averageSpO2":60}`)
				case "bad-date":
					fmt.Fprint(w, `{"calendarDate":"2024-02-30","averageSpO2":60}`)
				case "fraction":
					fmt.Fprintf(w, `{"calendarDate":%q,"latestSpO2":60.5}`, date)
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":0}`, date)
				}
			}, Config{CacheDir: dir})
			old := float64(100)
			seedSpO2RefreshSource(t, client, q, SpO2{CalendarDate: q.StartDate, AverageSpO2: &old})
			checkpoint = filepath.Join(dir, spo2RefreshKey(client, q)+".json")
			state, err := client.RefreshSpO2History(ctx, q)
			if err == nil || state.Complete || state.ProcessedDays != 1 || state.Updated != 1 || state.Added != 0 || len(state.Data) != 1 {
				t.Fatalf("failure advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/")
				if date == q.StartDate {
					t.Error("committed day repeated")
				}
				fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":0}`, date)
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshSpO2History(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 3 || state.Added != 2 || state.Updated != 1 || len(state.Data) != 3 || !validSpO2Refresh(state, q) {
				t.Fatalf("resume: %+v %v", state, err)
			}
			want := int32(4)
			if failure == "storage" {
				want = 3
			}
			if reads.Load() != want {
				t.Fatalf("replay requests %d want %d", reads.Load(), want)
			}
		})
	}
}

func TestSpO2RefreshValidationSourcesIsolationAndConcurrency(t *testing.T) {
	t.Parallel()
	q := spo2RefreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.WriteHeader(http.StatusNoContent) }, Config{CacheDir: dir})
	for _, edit := range []func(*SpO2RefreshQuery){func(q *SpO2RefreshQuery) { q.Revision = 0 }, func(q *SpO2RefreshQuery) { q.MaxBatches = 0 }, func(q *SpO2RefreshQuery) { q.MaxBatches = 21 }, func(q *SpO2RefreshQuery) { q.RefreshStartDate = "2023-12-31" }, func(q *SpO2RefreshQuery) { q.RefreshEndDate = "2024-02-30" }, func(q *SpO2RefreshQuery) { q.RefreshEndDate = "9999-12-31" }, func(q *SpO2RefreshQuery) { q.EndDate = "2023-12-31" }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshSpO2History(context.Background(), bad); err == nil {
			t.Fatal("invalid refresh accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshSpO2History(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled/invalid refresh fetched")
	}
	if _, err := client.RefreshSpO2History(context.Background(), q); !errors.Is(err, ErrSpO2RefreshSource) {
		t.Fatal("missing source accepted")
	}
	source := seedSpO2RefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshSpO2History(context.Background(), q)
			if err != nil || !state.Complete || state.Data == nil {
				t.Errorf("concurrent refresh: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 4 {
		t.Fatal("concurrent refresh repeated windows")
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("isolated refresh fetched") }, cfg)
		if _, err := other.RefreshSpO2History(context.Background(), q); !errors.Is(err, ErrSpO2RefreshSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	other := q
	other.EndDate = "2024-02-27"
	if _, err := client.RefreshSpO2History(context.Background(), other); !errors.Is(err, ErrSpO2RefreshSource) {
		t.Fatal("source-range isolation failed")
	}
	checkpoint := filepath.Join(dir, spo2RefreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	other = q
	other.Revision = 2
	if _, err := client.RefreshSpO2History(context.Background(), other); err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	state, err := client.RefreshSpO2History(context.Background(), q)
	if err != nil || !state.Complete || state.Revision != 1 {
		t.Fatal("failed revision reset changed progress")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete SpO2Import
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.Complete = false
	incomplete.ProcessedDays = 0
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshSpO2History(context.Background(), q); !errors.Is(err, ErrSpO2RefreshSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshSpO2History(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshSpO2History(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.RefreshSpO2History(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestSpO2RefreshCorruptionAndDateBounds(t *testing.T) {
	t.Parallel()
	q := spo2RefreshQuery()
	for _, failure := range []string{"envelope", "duplicate-date", "missing-date", "seen", "cursor", "counter", "complete", "revision", "coverage", "future-seen", "nil-data", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt catalog fetched") }, Config{CacheDir: dir})
			state := SpO2Refresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.RefreshEndDate, Revision: 1, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, ProcessedDays: 1, SeenDates: []string{"2024-02-27"}, Updated: 1, Data: []SpO2{{CalendarDate: "2024-02-27"}}}
			switch failure {
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].CalendarDate = ""
			case "seen":
				state.SeenDates = []string{"2024-02-28"}
			case "cursor":
				state.ProcessedDays = 5
			case "counter":
				state.Added = 1
			case "complete":
				state.Complete = true
			case "revision":
				state.Revision = 0
			case "coverage":
				state.CoverageEndDate = "2024-02-27"
			case "future-seen":
				state.SeenDates[0] = "2024-02-29"
				state.Data[0].CalendarDate = "2024-02-29"
			case "nil-data":
				state.Data = nil
			}
			key := spo2RefreshKey(client, q)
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
			if _, err := client.RefreshSpO2History(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt state accepted: %v", err)
			}
		})
	}
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2026-12-31", "2027-01-01"}, {"9999-12-31", "9999-12-31"}} {
		own := SpO2RefreshQuery{StartDate: dates[0], EndDate: dates[1], RefreshStartDate: dates[0], RefreshEndDate: dates[1], Revision: 1, MaxBatches: 20}
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":0}`, strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/"))
		}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
		seedSpO2RefreshSource(t, client, own)
		state, err := client.RefreshSpO2History(context.Background(), own)
		if err != nil || !state.Complete || len(state.Data) != state.ProcessedDays || !validSpO2Refresh(state, own) {
			t.Fatalf("boundary refresh failed: %v", err)
		}
		if _, err := client.RefreshSpO2History(context.Background(), own); err != nil {
			t.Fatal(err)
		}
	}
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `null`) }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate(q.StartDate)
	q.RefreshEndDate = start.AddDate(0, 0, MaxSpO2ImportDays-1).Format(time.DateOnly)
	q.MaxBatches = 1
	seedSpO2RefreshSource(t, client, q)
	state, err := client.RefreshSpO2History(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 {
		t.Fatal("maximum range or batch budget failed")
	}
	q.RefreshEndDate = start.AddDate(0, 0, MaxSpO2ImportDays).Format(time.DateOnly)
	if _, err := client.RefreshSpO2History(context.Background(), q); !errors.Is(err, ErrInvalidRange) {
		t.Fatal("coverage limit accepted")
	}
}
