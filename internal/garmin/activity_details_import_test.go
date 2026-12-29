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
	"time"
)

func detailImportQuery() ActivityDetailsImportQuery {
	return ActivityDetailsImportQuery{"2024-01-01", "2025-01-01", 2, 20}
}
func detailImportKey(c *Client, q ActivityDetailsImportQuery) string {
	return c.cache.key(cacheRequest{"activity-details-import-v1:" + strconv.Itoa(q.PageSize), q.StartDate, q.EndDate})
}
func seedDetailSource(t *testing.T, c *Client, q ActivityDetailsImportQuery, ids ...int64) string {
	t.Helper()
	start, _ := parseDate(q.StartDate)
	end, _ := parseDate(q.EndDate)
	source := ActivityRangeImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, ProcessedDays: int(end.Sub(start)/(24*time.Hour)) + 1, RawRows: len(ids), Complete: true, Activities: []Activity{}}
	for _, id := range ids {
		value := id
		source.Activities = append(source.Activities, Activity{ActivityID: &value})
	}
	key := activityRangeKey(c, ActivityRangeImportQuery{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize})
	data, _ := json.Marshal(source)
	if err := c.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: c.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(c.cache.root.Name(), key+".json")
}

func TestActivityDetailsImportPersistenceManifestResumeAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := detailImportQuery()
	q.MaxActivities = 1
	var reads []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/activity-service/activity/") || r.URL.RawQuery != "" {
			t.Error("unexpected detail request")
		}
		id := strings.TrimPrefix(r.URL.Path, "/activity-service/activity/")
		reads = append(reads, id)
		switch id {
		case "123":
			fmt.Fprint(w, detailFixture)
		case "124":
			fmt.Fprint(w, `{"summaryDTO":{"distance":0,"calories":null},"splitSummaries":[{"splitType":"INTERVAL_REST","noOfSplits":0}]}`)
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
	source := seedDetailSource(t, client, q, 123, 124, 125, 126, 127)
	state, err := client.ImportActivityDetailsHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedActivities != 1 || len(state.Data) != 1 || len(state.SourceIDs) != 5 {
		t.Fatalf("first budget: %+v %v", state, err)
	}
	if *state.Data[0].Data.Summary.Distance != 5000.5 || *state.Data[0].Data.Summary.BMRCalories != 0 || *state.Data[0].Data.SplitSummaries[0].AveragePower != 210.5 {
		t.Fatal("detail measures changed")
	}
	state.SourceIDs[0] = 999
	*state.Data[0].Data.Summary.Distance = 999
	state.Data[0].Data.SplitSummaries[0].SplitType = "invalid"
	client.Close()
	// The frozen manifest remains sufficient even when the source is unavailable.
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxActivities = 20
	state, err = resumed.ImportActivityDetailsHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedActivities != 5 || len(state.Data) != 5 || state.SourceIDs[0] != 123 || *state.Data[0].Data.Summary.Distance != 5000.5 || state.Data[0].Data.SplitSummaries[0].SplitType != "INTERVAL_ACTIVE" {
		t.Fatalf("resume changed archive: %+v %v", state, err)
	}
	if state.Data[1].Data.ActivityID != nil || *state.Data[1].Data.Summary.Distance != 0 || state.Data[1].Data.Summary.Calories != nil {
		t.Fatal("missing ID or null/zero semantics changed")
	}
	for _, record := range state.Data[2:] {
		if record.Data != nil {
			t.Fatal("absence fabricated a detail")
		}
	}
	if !reflect.DeepEqual(reads, []string{"123", "124", "125", "126", "127"}) {
		t.Fatalf("duplicate or missing reads: %v", reads)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed import fetched") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportActivityDetailsHistory(context.Background(), q)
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
		assertDetailPrivacy(t, body)
	}
}

func TestActivityDetailsImportFailureResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "wrong-id", "invalid-split", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := detailImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reads atomic.Int32
			var checkpoint string
			handler := func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				id := strings.TrimPrefix(r.URL.Path, "/activity-service/activity/")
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
					case "wrong-id":
						fmt.Fprint(w, `{"activityId":999}`)
						return
					case "invalid-split":
						fmt.Fprint(w, `{"splitSummaries":[{"splitType":"private"}]}`)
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
				fmt.Fprintf(w, `{"activityId":%s,"summaryDTO":{"distance":0}}`, id)
			}
			client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
			seedDetailSource(t, client, q, 1, 2, 3)
			checkpoint = filepath.Join(dir, detailImportKey(client, q)+".json")
			state, err := client.ImportActivityDetailsHistory(ctx, q)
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
				id := strings.TrimPrefix(r.URL.Path, "/activity-service/activity/")
				if id == "1" {
					t.Error("committed ID repeated")
				}
				fmt.Fprintf(w, `{"activityId":%s,"summaryDTO":{"distance":0}}`, id)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportActivityDetailsHistory(context.Background(), q)
			if err != nil || !state.Complete || len(state.Data) != 3 || !validActivityDetailsImport(state, q) {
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

func TestActivityDetailsImportSourceValidationIsolationAndEmpty(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := detailImportQuery()
	client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid/empty source fetched") }, Config{CacheDir: dir})
	for _, bad := range []ActivityDetailsImportQuery{{"", q.EndDate, 2, 1}, {q.EndDate, q.StartDate, 2, 1}, {q.StartDate, q.EndDate, 0, 1}, {q.StartDate, q.EndDate, 100, 1}, {q.StartDate, q.EndDate, 2, 0}, {q.StartDate, q.EndDate, 2, 21}, {"0001-01-01", "9999-12-31", 2, 1}} {
		if _, err := client.ImportActivityDetailsHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportActivityDetailsHistory(ctx, q); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("cancelled import reached network")
	}
	if _, err := client.ImportActivityDetailsHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
		t.Fatal("missing source accepted")
	}
	source := seedDetailSource(t, client, q)
	state, err := client.ImportActivityDetailsHistory(context.Background(), q)
	if err != nil || !state.Complete || state.SourceIDs == nil || state.Data == nil || state.ProcessedActivities != 0 {
		t.Fatalf("empty source: %v", err)
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("isolated source fetched") }, cfg)
		if _, err := other.ImportActivityDetailsHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
			t.Fatal("owner/region isolation failed")
		}
	}
	otherQ := q
	otherQ.PageSize = 3
	if _, err := client.ImportActivityDetailsHistory(context.Background(), otherQ); !errors.Is(err, ErrImportSource) {
		t.Fatal("page-size isolation failed")
	}
	otherQ = q
	otherQ.EndDate = "2025-01-02"
	if _, err := client.ImportActivityDetailsHistory(context.Background(), otherQ); !errors.Is(err, ErrImportSource) {
		t.Fatal("range isolation failed")
	}
	// Incomplete matching source is refused before manifest creation or detail reads.
	os.Remove(filepath.Join(dir, detailImportKey(client, q)+".json"))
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
	if _, err := client.ImportActivityDetailsHistory(context.Background(), q); !errors.Is(err, ErrImportSource) {
		t.Fatal("incomplete source accepted")
	}
	os.WriteFile(source, []byte(`{`), 0600)
	if _, err := client.ImportActivityDetailsHistory(context.Background(), q); !errors.Is(err, ErrImportState) {
		t.Fatal("corrupt source discarded")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import fetched") })
	if _, err := uncached.ImportActivityDetailsHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("persistence not required")
	}
	client.Close()
	if _, err := client.ImportActivityDetailsHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted")
	}
}

func TestActivityDetailsImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"envelope", "duplicate-source", "invalid-source", "missing-source", "cursor", "complete", "record-id", "detail-id", "detail-data", "wrong-range", "symlink"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := detailImportQuery()
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			id := int64(1)
			state := ActivityDetailsImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, SourceIDs: []int64{1, 2}, ProcessedActivities: 1, Data: []ActivityDetailRecord{{ActivityID: 1, Data: &ActivityDetails{ActivityID: &id}}}}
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
			case "detail-id":
				*state.Data[0].Data.ActivityID = 99
			case "detail-data":
				state.Data[0].Data.SplitSummaries = []ActivitySplit{{SplitType: "private"}}
			case "wrong-range":
				state.EndDate = "2025-01-02"
			}
			key := detailImportKey(client, q)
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
			if _, err := client.ImportActivityDetailsHistory(context.Background(), q); (!errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe)) || exchanges.Load() != 0 {
				t.Fatalf("corruption accepted: %v", err)
			}
		})
	}
}

func TestActivityDetailsImportConcurrencyAndSizeLimit(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	dir := filepath.Join(t.TempDir(), "cache")
	q := detailImportQuery()
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { reads.Add(1); fmt.Fprint(w, `{}`) }, Config{CacheDir: dir})
	seedDetailSource(t, client, q, 1, 2, 3)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportActivityDetailsHistory(context.Background(), q)
			if err != nil || !state.Complete || len(state.Data) != 3 {
				t.Errorf("concurrent import: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent imports repeated IDs")
	}
	// Each response fits the endpoint bound but their combined archive exceeds it.
	var measures ActivityMeasurements
	fields := reflect.ValueOf(&measures).Elem()
	for i := 0; i < fields.NumField(); i++ {
		if fields.Field(i).Type() == reflect.TypeOf((*float64)(nil)) {
			value := math.MaxFloat64
			fields.Field(i).Set(reflect.ValueOf(&value))
		}
	}
	payload := ActivityDetails{SplitSummaries: make([]ActivitySplit, 1000)}
	for i := range payload.SplitSummaries {
		payload.SplitSummaries[i].ActivityMeasurements = measures
	}
	body, _ := json.Marshal(payload)
	dir = filepath.Join(t.TempDir(), "cache")
	oversized, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) { w.Write(body) }, Config{CacheDir: dir})
	seedDetailSource(t, oversized, q, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	state, err := oversized.ImportActivityDetailsHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedActivities == 0 || state.ProcessedActivities >= 10 || state.Complete {
		t.Fatalf("archive size limit: %d %v", state.ProcessedActivities, err)
	}
	processed := state.ProcessedActivities
	oversized.Close()
	resumed, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("uncommitted cached detail fetched") }, Config{CacheDir: dir})
	state, err = resumed.ImportActivityDetailsHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || state.ProcessedActivities != processed || len(state.Data) != processed {
		t.Fatal("limit failure changed durable progress")
	}
}
