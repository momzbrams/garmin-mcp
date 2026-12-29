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

func bodyBatteryRefreshQuery() BodyBatteryRefreshQuery {
	return BodyBatteryRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-01-31", RefreshStartDate: "2024-01-01", RefreshEndDate: "2024-03-03", Revision: 1, MaxBatches: 20}
}
func bodyBatteryRefreshKey(c *Client, q BodyBatteryRefreshQuery) string {
	return c.cache.key(cacheRequest{"body-battery-refresh-v1", q.StartDate, q.EndDate})
}
func seedBodyBatteryRefreshSource(t *testing.T, c *Client, q BodyBatteryRefreshQuery, items ...BodyBatteryReport) string {
	t.Helper()
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	state := BodyBatteryImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: int(end.Sub(start)/(24*time.Hour)) + 1, Complete: true, Data: append([]BodyBatteryReport{}, items...)}
	key := c.cache.key(cacheRequest{"body-battery-import-v1", q.StartDate, q.EndDate})
	data, _ := json.Marshal(state)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestBodyBatteryRefreshRevisionsUpsertsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := bodyBatteryRefreshQuery()
	var phase atomic.Int32
	var requests [][3]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		from, to := query.Get("startDate"), query.Get("endDate")
		if r.URL.Path != "/wellness-service/wellness/bodyBattery/reports/daily" || len(query) != 2 {
			t.Error("incorrect body-battery request")
		}
		requests = append(requests, [3]string{fmt.Sprint(phase.Load()), from, to})
		switch phase.Load() {
		case 0:
			fmt.Fprint(w, `[{"date":"2024-01-01","charged":100,"drained":30},{"date":"2024-01-15","charged":30}]`)
		case 1:
			switch from {
			case "2024-01-01":
				fmt.Fprint(w, `[{"date":"2024-01-31","charged":0,"drained":98,"gps":{"latitude":45},"userProfileId":123,"description":"private","bodyBatteryValues":[[123,80]],"timestamp":"private","feedback":"private","activityId":456},{"date":"2024-01-01","charged":80,"drained":null},{"date":"2024-01-01","charged":99}]`)
			case "2024-02-01":
				fmt.Fprint(w, `[{"date":"2024-02-29","charged":null,"drained":20},{"date":"2024-03-02","charged":40}]`)
			case "2024-03-03":
				fmt.Fprint(w, `[]`)
			default:
				t.Error("unexpected window")
			}
		case 2:
			switch from {
			case "2024-01-01":
				fmt.Fprint(w, `[{"date":"2024-01-01","charged":80},{"date":"2024-01-31","charged":60,"drained":null}]`)
			case "2024-02-01":
				fmt.Fprint(w, `[{"date":"2024-02-29","drained":20},{"date":"2024-03-01","charged":0}]`)
			case "2024-03-03":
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
	imported, err := client.ImportBodyBatteryHistory(context.Background(), BodyBatteryImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 20})
	if err != nil || !imported.Complete || len(imported.Data) != 2 {
		t.Fatalf("source import: %v", err)
	}
	source := filepath.Join(dir, client.cache.key(cacheRequest{"body-battery-import-v1", q.StartDate, q.EndDate})+".json")
	original, _ := os.ReadFile(source)
	if _, err := client.BodyBatteryReports(context.Background(), "2024-01-01", "2024-01-31"); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	q.MaxBatches = 1
	state, err := client.RefreshBodyBatteryHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 3 || *state.Data[0].Charged != 80 || *state.Data[2].Charged != 0 || *state.Data[2].Drained != 98 || state.Data[0].Drained != nil {
		t.Fatalf("first window: %+v %v", state, err)
	}
	other := q
	other.Revision = 2
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("unfinished revision replaced")
	}
	other = q
	other.RefreshEndDate = "2024-03-04"
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("resume changed bounds")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("historical import modified")
	}
	state.SeenDates[0] = "2023-01-01"
	*state.Data[0].Charged = 99
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.RefreshBodyBatteryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 63 || state.Added != 3 || state.Updated != 1 || len(state.SeenDates) != 4 || len(state.Data) != 5 || *state.Data[0].Charged != 80 || *state.Data[1].Charged != 30 || state.Data[3].Charged != nil {
		t.Fatalf("resume/dedup: %+v %v", state, err)
	}
	if _, err := resumed.RefreshBodyBatteryHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshBodyBatteryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 1 || state.Updated != 1 || len(state.SeenDates)-state.Added-state.Updated != 2 || len(state.Data) != 6 || *state.Data[2].Charged != 60 || state.Data[2].Drained != nil || *state.Data[4].Charged != 0 || *state.Data[5].Charged != 40 {
		t.Fatalf("fresh second revision: %+v %v", state, err)
	}
	old := q
	old.Revision = 1
	if _, err := resumed.RefreshBodyBatteryHistory(context.Background(), old); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("old revision replayed")
	}
	skipped := q
	skipped.Revision = 4
	if _, err := resumed.RefreshBodyBatteryHistory(context.Background(), skipped); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("skipped revision accepted")
	}
	phase.Store(3)
	q.Revision = 3
	q.RefreshEndDate = "2024-01-01"
	state, err = resumed.RefreshBodyBatteryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 1 || state.CoverageEndDate != "2024-03-03" || len(state.Data) != 6 || state.Added != 0 || state.Updated != 0 || !validBodyBatteryRefresh(state, q) {
		t.Fatal("absent old correction lost newer dates")
	}
	want := [][3]string{{"0", "2024-01-01", "2024-01-31"}, {"1", "2024-01-01", "2024-01-31"}, {"1", "2024-02-01", "2024-03-02"}, {"1", "2024-03-03", "2024-03-03"}, {"2", "2024-01-01", "2024-01-31"}, {"2", "2024-02-01", "2024-03-02"}, {"2", "2024-03-03", "2024-03-03"}, {"3", "2024-01-01", "2024-01-01"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("incorrect/freshness requests: %v", requests)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed catalog fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.RefreshBodyBatteryHistory(context.Background(), q)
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
		for _, word := range []string{"gps", "latitude", "userProfileId", "description", "private", "bodyBatteryValues", "timestamp", "feedback", "activityId"} {
			if strings.Contains(string(body), word) {
				t.Fatalf("retained private field: %s", word)
			}
		}
	}
}

func TestBodyBatteryRefreshFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "wrong-type", "fraction", "bad-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			q := bodyBatteryRefreshQuery()
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checkpoint string
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if r.URL.Query().Get("startDate") == "2024-01-01" {
					fmt.Fprint(w, `[{"date":"2024-01-01","charged":0}]`)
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
					fmt.Fprint(w, `[{"charged":40}]`)
				case "wrong-date":
					fmt.Fprint(w, `[{"date":"2024-01-01"}]`)
				case "wrong-type":
					fmt.Fprint(w, `[{"date":"2024-02-01","charged":"private"}]`)
				case "fraction":
					fmt.Fprint(w, `[{"date":"2024-02-01","charged":1.5}]`)
				case "bad-date":
					fmt.Fprint(w, `[{"date":"2024-02-30","charged":10}]`)
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `[{"date":"2024-02-01","charged":0}]`)
				}
			}, Config{CacheDir: dir})
			original := int64(100)
			seedBodyBatteryRefreshSource(t, client, q, BodyBatteryReport{Date: "2024-01-01", Charged: &original})
			checkpoint = filepath.Join(dir, bodyBatteryRefreshKey(client, q)+".json")
			state, err := client.RefreshBodyBatteryHistory(ctx, q)
			if err == nil || state.Complete || state.ProcessedDays != 31 || state.Added != 0 || state.Updated != 1 || len(state.Data) != 1 {
				t.Fatalf("failed window advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				switch r.URL.Query().Get("startDate") {
				case "2024-02-01":
					fmt.Fprint(w, `[{"date":"2024-02-01","charged":0}]`)
				case "2024-03-03":
					fmt.Fprint(w, `[]`)
				default:
					t.Error("committed window repeated")
				}
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshBodyBatteryHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 63 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 2 || !validBodyBatteryRefresh(state, q) {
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

func TestBodyBatteryRefreshValidationSourcesIsolationAndConcurrency(t *testing.T) {
	t.Parallel()
	q := bodyBatteryRefreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.WriteHeader(http.StatusNoContent) }, Config{CacheDir: dir})
	for _, edit := range []func(*BodyBatteryRefreshQuery){func(q *BodyBatteryRefreshQuery) { q.Revision = 0 }, func(q *BodyBatteryRefreshQuery) { q.MaxBatches = 0 }, func(q *BodyBatteryRefreshQuery) { q.MaxBatches = 21 }, func(q *BodyBatteryRefreshQuery) { q.RefreshStartDate = "2023-12-31" }, func(q *BodyBatteryRefreshQuery) { q.RefreshEndDate = "2024-02-30" }, func(q *BodyBatteryRefreshQuery) { q.RefreshEndDate = "9999-12-31" }, func(q *BodyBatteryRefreshQuery) { q.EndDate = "2023-12-31" }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshBodyBatteryHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid refresh accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshBodyBatteryHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled/invalid refresh fetched")
	}
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), q); !errors.Is(err, ErrBodyBatteryRefreshSource) {
		t.Fatal("missing source accepted")
	}
	source := seedBodyBatteryRefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshBodyBatteryHistory(context.Background(), q)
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
		if _, err := other.RefreshBodyBatteryHistory(context.Background(), q); !errors.Is(err, ErrBodyBatteryRefreshSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	other := q
	other.EndDate = "2024-01-30"
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), other); !errors.Is(err, ErrBodyBatteryRefreshSource) {
		t.Fatal("source-range isolation failed")
	}
	checkpoint := filepath.Join(dir, bodyBatteryRefreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	other = q
	other.Revision = 2
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), other); err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	state, err := client.RefreshBodyBatteryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Revision != 1 {
		t.Fatal("failed revision reset changed progress")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete BodyBatteryImport
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.Complete = false
	incomplete.ProcessedDays = 0
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), q); !errors.Is(err, ErrBodyBatteryRefreshSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshBodyBatteryHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestBodyBatteryRefreshCorruptionAndDateBounds(t *testing.T) {
	t.Parallel()
	q := bodyBatteryRefreshQuery()
	for _, failure := range []string{"envelope", "duplicate-date", "missing-date", "seen", "cursor", "counter", "complete", "revision", "coverage", "future-seen", "nil-data", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt catalog fetched") }, Config{CacheDir: dir})
			state := BodyBatteryRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.RefreshEndDate, Revision: 1, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, ProcessedDays: 31, SeenDates: []string{"2024-01-01"}, Updated: 1, Data: []BodyBatteryReport{{Date: "2024-01-01"}}}
			switch failure {
			case "duplicate-date":
				state.Data = append(state.Data, state.Data[0])
			case "missing-date":
				state.Data[0].Date = ""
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
				state.SeenDates[0] = "2024-02-01"
				state.Data[0].Date = "2024-02-01"
			case "nil-data":
				state.Data = nil
			}
			key := bodyBatteryRefreshKey(client, q)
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
			if _, err := client.RefreshBodyBatteryHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt state accepted: %v", err)
			}
		})
	}
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2026-12-31", "2027-01-01"}, {"9999-12-31", "9999-12-31"}} {
		own := BodyBatteryRefreshQuery{StartDate: dates[0], EndDate: dates[1], RefreshStartDate: dates[0], RefreshEndDate: dates[1], Revision: 1, MaxBatches: 1}
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"date":%q,"charged":0}]`, r.URL.Query().Get("startDate"))
		}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
		seedBodyBatteryRefreshSource(t, client, own)
		state, err := client.RefreshBodyBatteryHistory(context.Background(), own)
		if err != nil || !state.Complete || len(state.Data) != 1 || !validBodyBatteryRefresh(state, own) {
			t.Fatalf("boundary refresh failed: %v", err)
		}
		if _, err := client.RefreshBodyBatteryHistory(context.Background(), own); err != nil {
			t.Fatal(err)
		}
	}
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[]`) }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate(q.StartDate)
	q.RefreshEndDate = start.AddDate(0, 0, MaxBodyBatteryImportDays-1).Format(time.DateOnly)
	q.MaxBatches = 1
	seedBodyBatteryRefreshSource(t, client, q)
	state, err := client.RefreshBodyBatteryHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 31 {
		t.Fatal("maximum range or batch budget failed")
	}
	q.RefreshEndDate = start.AddDate(0, 0, MaxBodyBatteryImportDays).Format(time.DateOnly)
	if _, err := client.RefreshBodyBatteryHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) {
		t.Fatal("coverage limit accepted")
	}
}
