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

func weightRefreshQuery() WeightRefreshQuery {
	return WeightRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-01-31", RefreshStartDate: "2024-01-01", RefreshEndDate: "2025-12-29", Revision: 1, MaxBatches: 20}
}
func weightRefreshKey(c *Client, q WeightRefreshQuery) string {
	return c.cache.key(cacheRequest{"weight-refresh-v1", q.StartDate, q.EndDate})
}
func seedWeightRefreshSource(t *testing.T, c *Client, q WeightRefreshQuery, items ...WeightEntry) string {
	t.Helper()
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	state := WeightImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: int(end.Sub(start)/(24*time.Hour)) + 1, Complete: true, Data: append([]WeightEntry{}, items...)}
	key := c.cache.key(cacheRequest{"weight-import-v1", q.StartDate, q.EndDate})
	data, _ := json.Marshal(state)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestWeightRefreshFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "wrong-type", "fraction", "bad-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			q := weightRefreshQuery()
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var checkpoint string
			var reads atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				if strings.Split(strings.TrimPrefix(r.URL.Path, "/weight-service/weight/all/"), "/")[0] == "2024-01-01" {
					fmt.Fprint(w, `[{"calendarDate":"2024-01-01","weight":0}]`)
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
					fmt.Fprint(w, `[{"weight":40}]`)
				case "wrong-date":
					fmt.Fprint(w, `[{"calendarDate":"2024-01-01"}]`)
				case "wrong-type":
					fmt.Fprint(w, `[{"calendarDate":"2024-12-30","weight":"private"}]`)
				case "fraction":
					fmt.Fprint(w, `[{"calendarDate":"2024-12-30","boneMass":1.5}]`)
				case "bad-date":
					fmt.Fprint(w, `[{"calendarDate":"2025-02-30","weight":10}]`)
				case "cancel":
					cancel()
					<-r.Context().Done()
				case "storage":
					if err := os.Chmod(checkpoint, 0644); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `[{"calendarDate":"2024-12-30","weight":0}]`)
				}
			}, Config{CacheDir: dir})
			original := float64(100)
			seedWeightRefreshSource(t, client, q, WeightEntry{CalendarDate: "2024-01-01", Weight: &original})
			checkpoint = filepath.Join(dir, weightRefreshKey(client, q)+".json")
			state, err := client.RefreshWeightHistory(ctx, q)
			if err == nil || state.Complete || state.ProcessedDays != 364 || state.Added != 0 || state.Updated != 1 || len(state.Data) != 1 {
				t.Fatalf("failed window advanced: %+v %v", state, err)
			}
			if failure == "storage" {
				os.Chmod(checkpoint, 0600)
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				switch strings.Split(strings.TrimPrefix(r.URL.Path, "/weight-service/weight/all/"), "/")[0] {
				case "2024-12-30":
					fmt.Fprint(w, `[{"calendarDate":"2024-12-30","weight":0}]`)
				case "2025-12-29":
					fmt.Fprint(w, `[]`)
				default:
					t.Error("committed window repeated")
				}
			}, Config{CacheDir: dir})
			state, err = resumed.RefreshWeightHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 729 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 2 || !validWeightRefresh(state, q) {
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

func TestWeightRefreshValidationSourcesIsolationAndConcurrency(t *testing.T) {
	t.Parallel()
	q := weightRefreshQuery()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); w.WriteHeader(http.StatusNoContent) }, Config{CacheDir: dir})
	for _, edit := range []func(*WeightRefreshQuery){func(q *WeightRefreshQuery) { q.Revision = 0 }, func(q *WeightRefreshQuery) { q.MaxBatches = 0 }, func(q *WeightRefreshQuery) { q.MaxBatches = 21 }, func(q *WeightRefreshQuery) { q.RefreshStartDate = "2023-12-31" }, func(q *WeightRefreshQuery) { q.RefreshEndDate = "2025-02-30" }, func(q *WeightRefreshQuery) { q.RefreshEndDate = "9999-12-31" }, func(q *WeightRefreshQuery) { q.EndDate = "2023-12-31" }} {
		bad := q
		edit(&bad)
		if _, err := client.RefreshWeightHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid refresh accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.RefreshWeightHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled/invalid refresh fetched")
	}
	if _, err := client.RefreshWeightHistory(context.Background(), q); !errors.Is(err, ErrWeightRefreshSource) {
		t.Fatal("missing source accepted")
	}
	source := seedWeightRefreshSource(t, client, q)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.RefreshWeightHistory(context.Background(), q)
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
		if _, err := other.RefreshWeightHistory(context.Background(), q); !errors.Is(err, ErrWeightRefreshSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	other := q
	other.EndDate = "2024-01-30"
	if _, err := client.RefreshWeightHistory(context.Background(), other); !errors.Is(err, ErrWeightRefreshSource) {
		t.Fatal("source-range isolation failed")
	}
	checkpoint := filepath.Join(dir, weightRefreshKey(client, q)+".json")
	os.Chmod(checkpoint, 0644)
	other = q
	other.Revision = 2
	if _, err := client.RefreshWeightHistory(context.Background(), other); err == nil {
		t.Fatal("unsafe checkpoint accepted")
	}
	os.Chmod(checkpoint, 0600)
	state, err := client.RefreshWeightHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Revision != 1 {
		t.Fatal("failed revision reset changed progress")
	}
	os.Remove(checkpoint)
	body, _ := os.ReadFile(source)
	var envelope cacheEntry
	json.Unmarshal(body, &envelope)
	var incomplete WeightImport
	json.Unmarshal(envelope.Data, &incomplete)
	incomplete.Complete = false
	incomplete.ProcessedDays = 0
	envelope.Data, _ = json.Marshal(incomplete)
	client.cache.save(context.Background(), envelope)
	if _, err := client.RefreshWeightHistory(context.Background(), q); !errors.Is(err, ErrWeightRefreshSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.RefreshWeightHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached refresh fetched") })
	if _, err := uncached.RefreshWeightHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.RefreshWeightHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestWeightRefreshCorruptionAndDateBounds(t *testing.T) {
	t.Parallel()
	q := weightRefreshQuery()
	for _, failure := range []string{"envelope", "unsorted-date", "missing-date", "seen", "cursor", "counter", "complete", "revision", "coverage", "future-seen", "nil-data", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt catalog fetched") }, Config{CacheDir: dir})
			state := WeightRefresh{StartDate: q.StartDate, EndDate: q.EndDate, CoverageEndDate: q.RefreshEndDate, Revision: 1, RefreshStartDate: q.RefreshStartDate, RefreshEndDate: q.RefreshEndDate, ProcessedDays: 364, SeenDates: []string{"2024-01-01"}, Updated: 1, Data: []WeightEntry{{CalendarDate: "2024-01-01"}}}
			switch failure {
			case "unsorted-date":
				state.Data = append([]WeightEntry{{CalendarDate: "2024-01-02"}}, state.Data...)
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
				state.SeenDates[0] = "2024-12-30"
				state.Data[0].CalendarDate = "2024-12-30"
			case "nil-data":
				state.Data = nil
			}
			key := weightRefreshKey(client, q)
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
			if _, err := client.RefreshWeightHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corrupt state accepted: %v", err)
			}
		})
	}
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2026-12-31", "2027-01-01"}, {"9999-12-31", "9999-12-31"}} {
		own := WeightRefreshQuery{StartDate: dates[0], EndDate: dates[1], RefreshStartDate: dates[0], RefreshEndDate: dates[1], Revision: 1, MaxBatches: 1}
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `[{"calendarDate":%q,"weight":0}]`, strings.Split(strings.TrimPrefix(r.URL.Path, "/weight-service/weight/all/"), "/")[0])
		}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
		seedWeightRefreshSource(t, client, own)
		state, err := client.RefreshWeightHistory(context.Background(), own)
		if err != nil || !state.Complete || len(state.Data) != 1 || !validWeightRefresh(state, own) {
			t.Fatalf("boundary refresh failed: %v", err)
		}
		if _, err := client.RefreshWeightHistory(context.Background(), own); err != nil {
			t.Fatal(err)
		}
	}
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[]`) }, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	start, _ := parseDate(q.StartDate)
	q.RefreshEndDate = start.AddDate(0, 0, MaxWeightImportDays-1).Format(time.DateOnly)
	q.MaxBatches = 1
	seedWeightRefreshSource(t, client, q)
	state, err := client.RefreshWeightHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 364 {
		t.Fatal("maximum range or batch budget failed")
	}
	q.RefreshEndDate = start.AddDate(0, 0, MaxWeightImportDays).Format(time.DateOnly)
	if _, err := client.RefreshWeightHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) {
		t.Fatal("coverage limit accepted")
	}
}

func TestWeightRefreshRevisionsGroupsRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := weightRefreshQuery()
	var phase atomic.Int32
	var requests [][3]string
	handler := func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/weight-service/weight/all/"), "/")
		if len(parts) != 2 || !strings.HasPrefix(r.URL.Path, "/weight-service/weight/all/") || r.URL.RawQuery != "" {
			t.Error("incorrect weight request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		from, to := parts[0], parts[1]
		requests = append(requests, [3]string{fmt.Sprint(phase.Load()), from, to})
		switch phase.Load() {
		case 0:
			fmt.Fprint(w, `[{"calendarDate":"2024-01-01","weight":80,"bmi":25},{"calendarDate":"2024-01-01","weight":81},{"calendarDate":"2024-01-15","weight":75}]`)
		case 1:
			switch from {
			case "2024-01-01":
				fmt.Fprint(w, `[{"calendarDate":"2024-01-31","weight":0,"bodyFat":0,"bodyWater":60.5,"boneMass":0,"muscleMass":30,"physiqueRating":2,"visceralFat":0,"metabolicAge":35.5,"weightDelta":-0.25,"gps":{"latitude":45},"userProfileId":123,"samplePk":456,"date":123456,"timestamp":"private","description":"private"},{"calendarDate":"2024-01-01","weight":79.5,"bmi":null},{"calendarDate":"2024-01-31","weight":0,"bodyFat":0,"bodyWater":60.5,"boneMass":0,"muscleMass":30,"physiqueRating":2,"visceralFat":0,"metabolicAge":35.5,"weightDelta":-0.25}]`)
			case "2024-12-30":
				fmt.Fprint(w, `[{"calendarDate":"2025-01-01","weight":91},{"calendarDate":"2025-01-01","weight":90}]`)
			case "2025-12-29":
				fmt.Fprint(w, `[]`)
			default:
				t.Error("unexpected window")
			}
		case 2:
			switch from {
			case "2024-01-01":
				fmt.Fprint(w, `[{"calendarDate":"2024-01-01","weight":79.5},{"calendarDate":"2024-01-31","weight":60}]`)
			case "2024-12-30":
				fmt.Fprint(w, `[{"calendarDate":"2025-01-01","weight":91},{"calendarDate":"2025-01-02","weight":0},{"calendarDate":"2025-01-01","weight":90}]`)
			case "2025-12-29":
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Error("unexpected revision window")
			}
		case 3:
			fmt.Fprint(w, `null`)
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	imported, err := client.ImportWeightHistory(context.Background(), WeightImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, MaxBatches: 20})
	if err != nil || !imported.Complete || len(imported.Data) != 3 {
		t.Fatalf("source import: %v", err)
	}
	source := filepath.Join(dir, client.cache.key(cacheRequest{"weight-import-v1", q.StartDate, q.EndDate})+".json")
	original, _ := os.ReadFile(source)
	// Seed an exact ordinary cache entry to prove refresh bypasses fresh caches.
	if _, err := client.WeightEntries(context.Background(), "2024-01-01", "2024-12-29"); err != nil {
		t.Fatal(err)
	}
	phase.Store(1)
	q.MaxBatches = 1
	state, err := client.RefreshWeightHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 364 || state.Added != 1 || state.Updated != 1 || len(state.Data) != 4 || *state.Data[0].Weight != 79.5 || state.Data[0].BMI != nil || !reflect.DeepEqual(state.Data[2], state.Data[3]) {
		t.Fatalf("group replacement/multiplicity: %+v %v", state, err)
	}
	entry := state.Data[2]
	if *entry.Weight != 0 || *entry.BodyFat != 0 || *entry.BodyWater != 60.5 || *entry.BoneMass != 0 || *entry.MuscleMass != 30 || *entry.PhysiqueRating != 2 || *entry.VisceralFat != 0 || *entry.MetabolicAge != 35.5 || *entry.WeightDelta != -0.25 {
		t.Fatal("composition measurements changed")
	}
	other := q
	other.Revision = 2
	if _, err := client.RefreshWeightHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("unfinished revision replaced")
	}
	other = q
	other.RefreshEndDate = "2025-12-30"
	if _, err := client.RefreshWeightHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
		t.Fatal("changed resume bounds accepted")
	}
	after, _ := os.ReadFile(source)
	if !bytes.Equal(original, after) {
		t.Fatal("source modified")
	}
	*state.Data[0].Weight = 999
	state.SeenDates[0] = "2023-01-01"
	client.Close()
	os.Remove(source)
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.RefreshWeightHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 729 || state.Added != 2 || state.Updated != 1 || len(state.SeenDates) != 3 || len(state.Data) != 6 || *state.Data[0].Weight != 79.5 || *state.Data[1].Weight != 75 || *state.Data[4].Weight != 91 || *state.Data[5].Weight != 90 {
		t.Fatalf("resume/groups: %+v %v", state, err)
	}
	if _, err := resumed.RefreshWeightHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	phase.Store(2)
	q.Revision = 2
	state, err = resumed.RefreshWeightHistory(context.Background(), q)
	if err != nil || !state.Complete || state.Added != 1 || state.Updated != 1 || len(state.SeenDates)-state.Added-state.Updated != 2 || len(state.Data) != 6 || *state.Data[2].Weight != 60 || state.Data[2].BodyFat != nil || *state.Data[3].Weight != 91 || *state.Data[4].Weight != 90 || *state.Data[5].Weight != 0 {
		t.Fatalf("fresh revision/group shrink: %+v %v", state, err)
	}
	for _, rev := range []int64{1, 4} {
		other = q
		other.Revision = rev
		if _, err := resumed.RefreshWeightHistory(context.Background(), other); !errors.Is(err, ErrRefreshRevision) {
			t.Fatal("old/skipped revision accepted")
		}
	}
	phase.Store(3)
	q.Revision = 3
	q.RefreshEndDate = q.StartDate
	state, err = resumed.RefreshWeightHistory(context.Background(), q)
	if err != nil || !state.Complete || state.CoverageEndDate != "2025-12-29" || len(state.Data) != 6 || state.Updated != 0 || !validWeightRefresh(state, q) {
		t.Fatal("absent old correction lost newer dates")
	}
	want := [][3]string{{"0", "2024-01-01", "2024-01-31"}, {"0", "2024-01-01", "2024-12-29"}, {"1", "2024-01-01", "2024-12-29"}, {"1", "2024-12-30", "2025-12-28"}, {"1", "2025-12-29", "2025-12-29"}, {"2", "2024-01-01", "2024-12-29"}, {"2", "2024-12-30", "2025-12-28"}, {"2", "2025-12-29", "2025-12-29"}, {"3", "2024-01-01", "2024-01-01"}}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("targeted/freshness requests: %v", requests)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed refresh fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.RefreshWeightHistory(context.Background(), q)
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
		for _, word := range []string{"gps", "latitude", "userProfile", "samplePk", "timestamp", "description", "private", `"date":`} {
			if strings.Contains(string(body), word) {
				t.Fatalf("private field retained: %s", word)
			}
		}
	}
}

func TestWeightRefreshRowLimitPreservesCheckpoint(t *testing.T) {
	t.Parallel()
	q := weightRefreshQuery()
	q.RefreshEndDate = q.StartDate
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprint(w, `[{"calendarDate":"2024-01-01","weight":70}]`)
	}, Config{CacheDir: dir})
	items := make([]WeightEntry, maxImportRows)
	for i := range items {
		items[i] = WeightEntry{CalendarDate: "2024-01-15"}
	}
	seedWeightRefreshSource(t, client, q, items...)
	state, err := client.RefreshWeightHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedDays != 0 || state.Added != 0 || state.Updated != 0 || len(state.Data) != maxImportRows {
		t.Fatalf("row limit advanced: %v", err)
	}
	checkpoint := filepath.Join(dir, weightRefreshKey(client, q)+".json")
	before, err := os.ReadFile(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	client.Close()
	resumed, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("cached failed window fetched again") }, Config{CacheDir: dir})
	state, err = resumed.RefreshWeightHistory(context.Background(), q)
	after, _ := os.ReadFile(checkpoint)
	if !errors.Is(err, ErrImportLimit) || !bytes.Equal(before, after) || state.ProcessedDays != 0 || len(state.SeenDates) != 0 || reads.Load() != 1 {
		t.Fatal("limit/restart changed committed checkpoint")
	}
}
