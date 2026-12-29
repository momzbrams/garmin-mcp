package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
)

func importQuery() ActivityImportQuery {
	return ActivityImportQuery{"2026-12-01", "2026-12-31", 2, 20}
}

func importCheckpointKey(c *Client, q ActivityImportQuery) string {
	return c.cache.key(cacheRequest{fmt.Sprintf("activity-import-v1:%d", q.PageSize), q.StartDate, q.EndDate})
}

func TestActivityImportPaginationRestartAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var offsets []string
	q := importQuery()
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		offset := r.URL.Query().Get("start")
		offsets = append(offsets, offset)
		switch offset {
		case "0":
			fmt.Fprintf(w, `[%s,{"activityId":124}]`, activityFixture)
		case "2":
			fmt.Fprint(w, `[{"activityId":124,"distance":999}]`) // Short overlap: still continue.
		case "3":
			fmt.Fprint(w, `[{"activityId":125,"distance":0}]`)
		case "4":
			fmt.Fprint(w, `[]`)
		default:
			t.Error("unexpected offset")
		}
	}, Config{CacheDir: dir})
	q.MaxPages = 1
	state, err := client.ImportActivityHistory(context.Background(), q)
	if err != nil || state.Complete || state.NextStart != 2 || len(state.Activities) != 2 {
		t.Fatalf("first batch: %+v %v", state, err)
	}
	// Returned values must not mutate the durable archive.
	*state.Activities[0].ActivityID = 999
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		offset := r.URL.Query().Get("start")
		offsets = append(offsets, offset)
		switch offset {
		case "2":
			fmt.Fprint(w, `[{"activityId":124,"distance":999}]`)
		case "3":
			fmt.Fprint(w, `[{"activityId":125,"distance":0}]`)
		case "4":
			fmt.Fprint(w, `[]`)
		default:
			t.Error("repeated completed page")
		}
	}, Config{CacheDir: dir})
	q.MaxPages = 20
	state, err = resumed.ImportActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || state.NextStart != 4 || len(state.Activities) != 3 ||
		*state.Activities[0].ActivityID != 123 || state.Activities[1].Distance != nil ||
		state.Activities[2].Distance == nil || *state.Activities[2].Distance != 0 {
		t.Fatalf("resumed import: %+v %v", state, err)
	}
	if !reflect.DeepEqual(offsets, []string{"0", "2", "3", "4"}) {
		t.Fatalf("incorrect pagination: %v", offsets)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) {
		t.Error("completed checkpoint contacted upstream")
	}, Config{CacheDir: dir})
	state, err = finished.ImportActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Activities) != 3 || exchanges.Load() != 0 {
		t.Fatalf("completed checkpoint was not reused: %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private import file")
		}
		body, _ := os.ReadFile(path)
		assertActivityPrivacy(t, body)
	}
}

func TestActivityImportFailedPageResume(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"http", "missing-id", "cancel"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var fail atomic.Bool
			fail.Store(true)
			var offsets []string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				offset := r.URL.Query().Get("start")
				offsets = append(offsets, offset)
				if offset == "0" {
					fmt.Fprint(w, `[{"activityId":1},{"activityId":2}]`)
				} else if offset == "2" && fail.Load() {
					switch failure {
					case "http":
						w.WriteHeader(http.StatusForbidden)
					case "missing-id":
						fmt.Fprint(w, `[{}]`)
					case "cancel":
						cancel()
						<-r.Context().Done()
					}
				} else {
					fmt.Fprint(w, `[]`)
				}
			}, Config{CacheDir: dir})
			q := importQuery()
			state, err := client.ImportActivityHistory(ctx, q)
			if err == nil || state.NextStart != 2 || len(state.Activities) != 2 || state.Complete {
				t.Fatalf("failed page advanced progress: %+v %v", state, err)
			}
			fail.Store(false)
			// A valid search cache containing a missing-ID page must not cause the
			// importer to advance either. Remove only that disposable page record.
			if failure == "missing-id" {
				files, _ := os.ReadDir(dir)
				for _, file := range files {
					if file.Name() != importCheckpointKey(client, q)+".json" {
						os.Remove(filepath.Join(dir, file.Name()))
					}
				}
			}
			state, err = client.ImportActivityHistory(context.Background(), q)
			if err != nil || !state.Complete || state.NextStart != 2 || !reflect.DeepEqual(offsets, []string{"0", "2", "2"}) {
				t.Fatalf("failed page not resumed: %+v %v offsets=%v", state, err, offsets)
			}
		})
	}
}

func TestActivityImportValidationAndIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var requests atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}, Config{CacheDir: dir})
	q := importQuery()
	for _, bad := range []ActivityImportQuery{
		{"", q.EndDate, 2, 1}, {q.StartDate, q.EndDate, 0, 1}, {q.StartDate, q.EndDate, 100, 1},
		{q.StartDate, q.EndDate, 2, 0}, {q.StartDate, q.EndDate, 2, 21}, {q.EndDate, q.StartDate, 2, 1},
		{"2024-01-01", "2025-01-01", 2, 1},
	} {
		if _, err := client.ImportActivityHistory(context.Background(), bad); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportActivityHistory(ctx, q); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation not honored: %v", err)
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid input reached upstream")
	}
	for _, dates := range [][2]string{{"2024-02-29", "2024-02-29"}, {"2026-12-31", "2027-01-01"}} {
		q.StartDate, q.EndDate = dates[0], dates[1]
		state, err := client.ImportActivityHistory(context.Background(), q)
		if err != nil || !state.Complete || len(state.Activities) != 0 {
			t.Fatalf("empty date boundary import: %v", err)
		}
	}
	q = importQuery()
	for _, size := range []int{1, 2} {
		q.PageSize = size
		if _, err := client.ImportActivityHistory(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	other, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, `[]`)
	}, Config{APIKey: "other-synthetic-key", CacheDir: dir})
	if _, err := other.ImportActivityHistory(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 5 {
		t.Fatal("date, page size or owner namespaces collided")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import requested data") })
	if _, err := uncached.ImportActivityHistory(context.Background(), q); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("import without persistence accepted")
	}
	client.Close()
	if _, err := client.ImportActivityHistory(context.Background(), q); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted import")
	}
}

func TestActivityImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"malformed-envelope", "missing", "duplicate", "wrong-date", "bad-cursor", "symlink"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt checkpoint reached upstream") }, Config{CacheDir: dir})
			q := importQuery()
			key := importCheckpointKey(client, q)
			id := int64(1)
			state := ActivityImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, NextStart: 1, Activities: []Activity{{ActivityID: &id}}}
			switch corruption {
			case "duplicate":
				state.Activities = append(state.Activities, state.Activities[0])
				state.NextStart = 2
			case "wrong-date":
				state.StartDate = "2025-01-01"
			case "bad-cursor":
				state.NextStart = -1
			}
			data, _ := json.Marshal(state)
			entry := cacheEntry{Version: cacheVersion, Key: key, FetchedAt: client.now(), Data: data}
			if corruption == "missing" {
				entry.Missing, entry.Data = true, nil
			}
			if err := client.cache.save(context.Background(), entry); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, key+".json")
			if corruption == "malformed-envelope" {
				os.WriteFile(path, []byte(`{`), 0600)
			}
			if corruption == "symlink" {
				os.Remove(path)
				os.Symlink(filepath.Join(t.TempDir(), "outside"), path)
			}
			_, err := client.ImportActivityHistory(context.Background(), q)
			if !errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe) || exchanges.Load() != 0 {
				t.Fatalf("corrupt checkpoint accepted: %v", err)
			}
		})
	}
}

func TestActivityImportConcurrentCallsSerialize(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.URL.Query().Get("start") == "0" {
			fmt.Fprint(w, `[{"activityId":1}]`)
		} else {
			fmt.Fprint(w, `[]`)
		}
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportActivityHistory(context.Background(), importQuery())
			if err != nil || !state.Complete || len(state.Activities) != 1 {
				t.Errorf("concurrent import: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 2 {
		t.Fatal("concurrent imports repeated pages")
	}
}

func TestActivityImportStorageFailureReplaysCachedPage(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := importQuery()
	q.MaxPages = 1
	var checkpoint string
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		switch r.URL.Query().Get("start") {
		case "0":
			fmt.Fprint(w, `[{"activityId":1}]`)
		case "1":
			if err := os.Chmod(checkpoint, 0644); err != nil {
				t.Error(err)
			}
			fmt.Fprint(w, `[{"activityId":1},{"activityId":2}]`)
		default:
			fmt.Fprint(w, `[]`)
		}
	}, Config{CacheDir: dir})
	checkpoint = filepath.Join(dir, importCheckpointKey(client, q)+".json")
	state, err := client.ImportActivityHistory(context.Background(), q)
	if err != nil || state.NextStart != 1 {
		t.Fatalf("initial import: %v", err)
	}
	state, err = client.ImportActivityHistory(context.Background(), q)
	if !errors.Is(err, ErrCacheUnsafe) || state.NextStart != 1 || len(state.Activities) != 1 {
		t.Fatalf("storage failure advanced cursor: %+v %v", state, err)
	}
	if err := os.Chmod(checkpoint, 0600); err != nil {
		t.Fatal(err)
	}
	state, err = client.ImportActivityHistory(context.Background(), q)
	if err != nil || state.NextStart != 3 || len(state.Activities) != 2 || reads.Load() != 2 {
		t.Fatalf("page replay failed: %+v %v", state, err)
	}
	state, err = client.ImportActivityHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Activities) != 2 {
		t.Fatalf("replayed import did not finish: %v", err)
	}
}

func TestActivityImportRowLimitDoesNotAdvance(t *testing.T) {
	t.Parallel()
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("start") != "10000" {
			t.Error("wrong limit cursor")
		}
		fmt.Fprint(w, `[{"activityId":2}]`)
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	q := importQuery()
	id := int64(1)
	state := ActivityImport{StartDate: q.StartDate, EndDate: q.EndDate, PageSize: q.PageSize, NextStart: maxImportRows, Activities: []Activity{{ActivityID: &id}}}
	data, _ := json.Marshal(state)
	key := importCheckpointKey(client, q)
	if err := client.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: client.now(), Data: data}); err != nil {
		t.Fatal(err)
	}
	result, err := client.ImportActivityHistory(context.Background(), q)
	if !errors.Is(err, ErrImportLimit) || result.NextStart != maxImportRows || result.Complete || len(result.Activities) != 1 {
		t.Fatalf("row limit advanced import: %+v %v", result, err)
	}
	entry, found, err := client.cache.load(context.Background(), key)
	if err != nil || !found || string(entry.Data) != string(data) {
		t.Fatal("limit failure replaced checkpoint")
	}
}
