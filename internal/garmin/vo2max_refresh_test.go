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

func vo2MaxRefreshQuery() VO2MaxRefreshQuery {
	return VO2MaxRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-01-31", RefreshStartDate: "2024-01-01", RefreshEndDate: "2024-03-03", Revision: 1, MaxBatches: 20}
}
func vo2MaxRefreshKey(c *Client, q VO2MaxRefreshQuery) string {
	return c.cache.key(cacheRequest{"vo2-max-refresh-v1", q.StartDate, q.EndDate})
}
func seedVO2MaxRefreshSource(t *testing.T, c *Client, q VO2MaxRefreshQuery, items ...VO2MaxSummary) string {
	t.Helper()
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	state := VO2MaxImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: int(end.Sub(start)/(24*time.Hour)) + 1, Complete: true, Data: append([]VO2MaxSummary{}, items...)}
	key := c.cache.key(cacheRequest{"vo2-max-import-v1", q.StartDate, q.EndDate})
	data, _ := json.Marshal(state)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestVO2MaxRefreshFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "wrong-type", "measurement-shape", "bad-date", "empty-row", "null-row", "null-sports", "empty-sport", "invalid-other-sport", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			q := vo2MaxRefreshQuery()
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checkpoint string
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if strings.Split(strings.TrimPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/"), "/")[0] == "2024-01-01" {
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-01-01","vo2MaxPreciseValue":0}}]`)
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
					fmt.Fprint(w, `[{"generic":{"vo2MaxPreciseValue":40}}]`)
				case "wrong-date":
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-01-01"}}]`)
				case "wrong-type":
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-02-01","vo2MaxPreciseValue":"private"}}]`)
				case "measurement-shape":
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-02-01","vo2MaxPreciseValue":[]}}]`)
				case "bad-date":
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-02-30","vo2MaxPreciseValue":10}}]`)
				case "empty-row":
					fmt.Fprint(w, `[{}]`)
				case "null-row":
					fmt.Fprint(w, `[null]`)
				case "null-sports":
					fmt.Fprint(w, `[{"generic":null,"cycling":null,"rowing":null}]`)
				case "empty-sport":
					fmt.Fprint(w, `[{"cycling":{}}]`)
				case "invalid-other-sport":
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-02-01","vo2MaxValue":50},"rowing":{"calendarDate":"2024-01-01"}}]`)
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-02-01","vo2MaxPreciseValue":0}}]`)
				}
			}, Config{CacheDir: dir})
			original := float64(100)
			seedVO2MaxRefreshSource(t, client, q, VO2MaxSummary{Generic: &VO2MaxMeasurement{CalendarDate: "2024-01-01", VO2MaxPreciseValue: &original}})
			checkpoint = filepath.Join(dir, vo2MaxRefreshKey(client, q)+".json")
			state, err := client.RefreshVO2MaxHistory(ctx, q)
			if err == nil || state.Complete || state.ProcessedDays != 31 || state.Added != 0 || state.Updated != 1 || len(state.Data) != 1 {
				t.Fatalf("failed window advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				switch strings.Split(strings.TrimPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/"), "/")[0] {
				case "2024-02-01":
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-02-01","vo2MaxPreciseValue":0}}]`)
				case "2024-03-03":
					fmt.Fprint(w, `[]`)
				default:
					t.Error("committed window repeated")
				}
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshVO2MaxHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 63 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 2 || !validVO2MaxRefresh(state, q) {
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

func TestVO2MaxRefreshValidationSourcesIsolationAndConcurrency(t *testing.T) {
	t.Parallel()
	q := vo2MaxRefreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.WriteHeader(http.StatusNoContent) }, Config{CacheDir: dir})
	for _, edit := range []func(*VO2MaxRefreshQuery){func(q *VO2MaxRefreshQuery) { q.Revision = 0 }, func(q *VO2MaxRefreshQuery) { q.MaxBatches = 0 }, func(q *VO2MaxRefreshQuery) { q.MaxBatches = 21 }, func(q *VO2MaxRefreshQuery) { q.RefreshStartDate = "2023-12-31" }, func(q *VO2MaxRefreshQuery) { q.RefreshEndDate = "2024-02-30" }, func(q *VO2MaxRefreshQuery) { q.RefreshEndDate = "9999-12-31" }, func(q *VO2MaxRefreshQuery) { q.EndDate = "2023-12-31" }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshVO2MaxHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid refresh accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshVO2MaxHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled/invalid refresh fetched")
	}
	if _, err := client.RefreshVO2MaxHistory(context.Background(), q); !errors.Is(err, ErrVO2MaxRefreshSource) {
		t.Fatal("missing source accepted")
	}
	source := seedVO2MaxRefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshVO2MaxHistory(context.Background(), q)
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
		if _, err := other.RefreshVO2MaxHistory(context.Background(), q); !errors.Is(err, ErrVO2MaxRefreshSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	other := q
	other.EndDate = "2024-01-30"
	if _, err := client.RefreshVO2MaxHistory(context.Background(), other); !errors.Is(err, ErrVO2MaxRefreshSource) {
		t.Fatal("source-range isolation failed")
	}
	checkpoint := filepath.Join(dir, vo2MaxRefreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	other = q
	other.Revision = 2
	if _, err := client.RefreshVO2MaxHistory(context.Background(), other); err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	state, err := client.RefreshVO2MaxHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Revision != 1 {
		t.Fatal("failed revision reset changed progress")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete VO2MaxImport
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.Complete = false
	incomplete.ProcessedDays = 0
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshVO2MaxHistory(context.Background(), q); !errors.Is(err, ErrVO2MaxRefreshSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshVO2MaxHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshVO2MaxHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.RefreshVO2MaxHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestVO2MaxRefreshCorruptionAndDateBounds(t *testing.T) {
	t.Parallel()
	q := vo2MaxRefreshQuery()
	for _, failure := range []string{"envelope", "duplicate-date", "missing-date", "seen", "cursor", "counter", "complete", "revision", "coverage", "future-seen", "nil-data", "mixed-dates", "no-sport", "wrong-seen-sport", "duplicate-seen", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt catalog fetched") }, Config{CacheDir: dir})
			state := VO2MaxRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.RefreshEndDate, Revision: 1, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, ProcessedDays: 31, SeenMeasurements: []string{"2024-01-01:0"}, Updated: 1, Data: []VO2MaxSummary{{Generic: &VO2MaxMeasurement{CalendarDate: "2024-01-01"}}}}
			switch failure {
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].Generic.CalendarDate = ""
			case "seen":
				state.SeenMeasurements = []string{"2024-01-02:0"}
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
				state.SeenMeasurements[0] = "2024-02-01:0"
				state.Data[0].Generic.CalendarDate = "2024-02-01"
			case "mixed-dates":
				state.Data[0].Cycling = &VO2MaxMeasurement{CalendarDate: "2024-01-02"}
			case "no-sport":
				state.Data[0] = VO2MaxSummary{}
			case "wrong-seen-sport":
				state.SeenMeasurements[0] = "2024-01-01:1"
			case "duplicate-seen":
				state.SeenMeasurements = append(state.SeenMeasurements, state.SeenMeasurements[0])
			case "nil-data":
				state.Data = nil
			}
			key := vo2MaxRefreshKey(client, q)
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
			if _, err := client.RefreshVO2MaxHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt state accepted: %v", err)
			}
		})
	}
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2026-12-31", "2027-01-01"}, {"9999-12-31", "9999-12-31"}} {
		own := VO2MaxRefreshQuery{StartDate: dates[0], EndDate: dates[1], RefreshStartDate: dates[0], RefreshEndDate: dates[1], Revision: 1, MaxBatches: 1}
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"generic":{"calendarDate":%q,"vo2MaxPreciseValue":0},"cycling":{"calendarDate":%q},"rowing":{"calendarDate":%q}}]`, strings.Split(strings.TrimPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/"), "/")[0], strings.Split(strings.TrimPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/"), "/")[0], strings.Split(strings.TrimPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/"), "/")[0])
		}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
		seedVO2MaxRefreshSource(t, client, own)
		state, err := client.RefreshVO2MaxHistory(context.Background(), own)
		if err != nil || !state.Complete || len(state.Data) != 1 || state.Added != 3 || len(state.SeenMeasurements) != 3 || !validVO2MaxRefresh(state, own) {
			t.Fatalf("boundary refresh failed: %v", err)
		}
		if _, err := client.RefreshVO2MaxHistory(context.Background(), own); err != nil {
			t.Fatal(err)
		}
	}
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[]`) }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate(q.StartDate)
	q.RefreshEndDate = start.AddDate(0, 0, MaxVO2MaxImportDays-1).Format(time.DateOnly)
	q.MaxBatches = 1
	seedVO2MaxRefreshSource(t, client, q)
	state, err := client.RefreshVO2MaxHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 {
		t.Fatal("maximum range or batch budget failed")
	}
	q.RefreshEndDate = start.AddDate(0, 0, MaxVO2MaxImportDays).Format(time.DateOnly)
	if _, err := client.RefreshVO2MaxHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) {
		t.Fatal("coverage limit accepted")
	}
}

func TestVO2MaxRefreshRevisionsSportsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := vo2MaxRefreshQuery()
	var phase atomic.Int32
	var requests [][3]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/"), "/")
		if len(parts) != 2 || !strings.HasPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/") || r.URL.RawQuery != "" {
			t.Error("incorrect VO2 max request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		from, to := parts[0], parts[1]
		requests = append(requests, [3]string{fmt.Sprint(phase.Load()), from, to})
		switch phase.Load() {
		case 0:
			fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-01-01","vo2MaxPreciseValue":50,"vo2MaxValue":49},"cycling":{"calendarDate":"2024-01-01","vo2MaxValue":40}},{"rowing":{"calendarDate":"2024-01-15","vo2MaxValue":30}}]`)
		case 1, 2:
			switch from {
			case "2024-01-01":
				if phase.Load() == 1 {
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-01-31","vo2MaxValue":0,"gps":{"latitude":45},"userProfileId":123,"description":"private","timestamp":123,"rawReadings":[{"shortFeedback":"private"}],"intervals":[[123,45]]},"rowing":{"calendarDate":"2024-01-01","vo2MaxPreciseValue":42.25}},{"generic":{"calendarDate":"2024-01-01","vo2MaxPreciseValue":55.75,"vo2MaxValue":null}},{"generic":{"calendarDate":"2024-01-01","vo2MaxPreciseValue":99},"rowing":{"calendarDate":"2024-01-01","vo2MaxValue":99}}]`)
				} else {
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-01-01","vo2MaxPreciseValue":55.75},"cycling":{"calendarDate":"2024-01-01","vo2MaxValue":41.5}},{"generic":{"calendarDate":"2024-01-31","vo2MaxValue":0},"rowing":{"calendarDate":"2024-01-01","vo2MaxPreciseValue":42.25}}]`)
				}
			case "2024-02-01":
				fmt.Fprint(w, `[{"generic":{"calendarDate":"2024-02-29","vo2MaxPreciseValue":0},"cycling":{"calendarDate":"2024-03-02","vo2MaxValue":0},"rowing":{"calendarDate":"2024-02-29","vo2MaxPreciseValue":null,"vo2MaxValue":null}}]`)
			case "2024-03-03":
				if phase.Load() == 1 {
					fmt.Fprint(w, `[]`)
				} else {
					w.WriteHeader(http.StatusNoContent)
				}
			default:
				t.Error("unexpected window")
			}
		case 3:
			fmt.Fprint(w, `null`)
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	imported, err := client.ImportVO2MaxHistory(context.Background(), VO2MaxImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 20})
	if err != nil || !imported.Complete || len(imported.Data) != 2 {
		t.Fatalf("source import: %v", err)
	}
	source := filepath.Join(dir, client.cache.key(cacheRequest{"vo2-max-import-v1", q.StartDate, q.EndDate})+".json")
	original, _ := os.ReadFile(source)
	if _, err := client.VO2MaxSummaries(context.Background(), q.StartDate, q.EndDate); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	q.MaxBatches = 1
	state, err := client.RefreshVO2MaxHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 || state.Added != 2 || state.Updated != 1 || len(state.Data) != 3 || *state.Data[0].Generic.VO2MaxPreciseValue != 55.75 || state.Data[0].Generic.VO2MaxValue != nil || *state.Data[0].Cycling.VO2MaxValue != 40 || *state.Data[0].Rowing.VO2MaxPreciseValue != 42.25 || *state.Data[2].Generic.VO2MaxValue != 0 {
		t.Fatalf("sports/first occurrences: %+v %v", state, err)
	}
	other := q
	other.Revision = 2
	if _, err := client.RefreshVO2MaxHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("unfinished revision replaced")
	}
	other = q
	other.RefreshEndDate = "2024-03-04"
	if _, err := client.RefreshVO2MaxHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("changed resume bounds accepted")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("source modified")
	}
	*state.Data[0].Cycling.VO2MaxValue = 999
	state.Data[0].Generic.CalendarDate = "2023-01-01"
	state.SeenMeasurements[0] = "2023-01-01:0"
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.RefreshVO2MaxHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 63 || state.Added != 5 || state.Updated != 1 || len(state.SeenMeasurements) != 6 || len(state.Data) != 5 || *state.Data[0].Cycling.VO2MaxValue != 40 || *state.Data[1].Rowing.VO2MaxValue != 30 || *state.Data[3].Generic.VO2MaxPreciseValue != 0 || state.Data[3].Rowing == nil || state.Data[3].Rowing.VO2MaxValue != nil || *state.Data[4].Cycling.VO2MaxValue != 0 || !validVO2MaxRefresh(state, q) {
		t.Fatalf("resume/mixed dates: %+v %v", state, err)
	}
	if _, err := resumed.RefreshVO2MaxHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshVO2MaxHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 0 || state.Updated != 1 || len(state.SeenMeasurements)-state.Added-state.Updated != 6 || len(state.Data) != 5 || *state.Data[0].Cycling.VO2MaxValue != 41.5 {
		t.Fatalf("fresh revision: %+v %v", state, err)
	}
	for _, rev := range []int64{1, 4} {
		other = q
		other.Revision = rev
		if _, err := resumed.RefreshVO2MaxHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
			t.Fatal("old/skipped revision accepted")
		}
	}
	phase.Store(3)
	q.Revision = 3
	q.RefreshEndDate = q.StartDate
	state, err = resumed.RefreshVO2MaxHistory(context.Background(), q)
	if err != nil || !state.Complete || state.CoverageEndDate != "2024-03-03" || len(state.Data) != 5 || state.Updated != 0 || !validVO2MaxRefresh(state, q) {
		t.Fatal("absent correction lost newer dates")
	}
	want := [][3]string{{"0", "2024-01-01", "2024-01-31"}, {"1", "2024-01-01", "2024-01-31"}, {"1", "2024-02-01", "2024-03-02"}, {"1", "2024-03-03", "2024-03-03"}, {"2", "2024-01-01", "2024-01-31"}, {"2", "2024-02-01", "2024-03-02"}, {"2", "2024-03-03", "2024-03-03"}, {"3", "2024-01-01", "2024-01-01"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("targeted/freshness requests: %v", requests)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed refresh fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.RefreshVO2MaxHistory(context.Background(), q)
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
		for _, word := range []string{"gps", "latitude", "userProfile", "description", "private", "timestamp", "rawReadings", "shortFeedback", "intervals"} {
			if strings.Contains(string(body), word) {
				t.Fatalf("private field retained: %s", word)
			}
		}
	}
}
