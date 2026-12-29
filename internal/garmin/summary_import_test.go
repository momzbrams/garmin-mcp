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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func summaryImportQuery() SummaryImportQuery {
	return SummaryImportQuery{StartDate: "2024-02-28", EndDate: "2024-03-01", MaxBatches: 20}
}

func summaryCheckpointKey(c *Client, q SummaryImportQuery) string {
	return c.cache.key(cacheRequest{"daily-summary-import-v1", q.StartDate, q.EndDate})
}

func TestSummaryImportPersistenceResumeAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := summaryImportQuery()
	q.EndDate, q.MaxBatches = "2024-03-03", 1
	var dates []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		date := r.URL.Query().Get("calendarDate")
		if r.URL.Path != "/usersummary-service/usersummary/daily" || len(r.URL.Query()) != 1 {
			t.Error("unexpected daily summary request")
		}
		dates = append(dates, date)
		switch date {
		case "2024-02-28":
			fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0,"totalKilocalories":2200.25,"activeKilocalories":0,"bmrKilocalories":1600.5,"dailyStepGoal":10000,"gps":{"latitude":45},"userProfileId":123,"displayName":"private","unknown":123}`, date)
		case "2024-02-29":
			fmt.Fprint(w, `null`)
		case "2024-03-01":
			w.WriteHeader(http.StatusNoContent)
		case "2024-03-02":
			fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":null,"totalKilocalories":null}`, date)
		case "2024-03-03":
			fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":1234,"totalKilocalories":2000.75}`, date)
		default:
			t.Error("unexpected date")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	state, err := client.ImportDailySummaryHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 || len(state.Data) != 1 ||
		state.Data[0].TotalSteps == nil || *state.Data[0].TotalSteps != 0 || *state.Data[0].TotalKilocalories != 2200.25 ||
		*state.Data[0].ActiveKilocalories != 0 || *state.Data[0].BMRKilocalories != 1600.5 || *state.Data[0].DailyStepGoal != 10000 {
		t.Fatalf("first batch: %+v %v", state, err)
	}
	state.Data[0].CalendarDate = "2023-01-01"
	*state.Data[0].TotalSteps = 999
	client.Close()
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.ImportDailySummaryHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 5 || len(state.Data) != 3 ||
		state.Data[0].CalendarDate != "2024-02-28" || *state.Data[0].TotalSteps != 0 ||
		state.Data[1].CalendarDate != "2024-03-02" || state.Data[1].TotalSteps != nil || state.Data[1].TotalKilocalories != nil ||
		*state.Data[2].TotalSteps != 1234 || *state.Data[2].TotalKilocalories != 2000.75 {
		t.Fatalf("resume changed data: %+v %v", state, err)
	}
	if !reflect.DeepEqual(dates, []string{"2024-02-28", "2024-02-29", "2024-03-01", "2024-03-02", "2024-03-03"}) {
		t.Fatalf("date traversal has gaps or duplicates: %v", dates)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed import reached network") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportDailySummaryHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 3 || exchanges.Load() != 0 {
		t.Fatalf("completed archive was not durable: %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private summary file")
		}
		body, _ := os.ReadFile(path)
		for _, excluded := range []string{"gps", "latitude", "userProfileId", "displayName", "private", "unknown"} {
			if strings.Contains(string(body), excluded) {
				t.Fatalf("persisted excluded field %s", excluded)
			}
		}
	}
}

func TestSummaryImportFailureResumeWithoutDuplicates(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := summaryImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reads atomic.Int32
			var checkpoint string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := r.URL.Query().Get("calendarDate")
				if date == "2024-02-29" {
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
					case "missing-date":
						fmt.Fprint(w, `{"totalSteps":42}`)
						return
					case "wrong-date":
						fmt.Fprint(w, `{"calendarDate":"2024-02-28"}`)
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
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0}`, date)
			}, Config{CacheDir: dir})
			checkpoint = filepath.Join(dir, summaryCheckpointKey(client, q)+".json")
			state, err := client.ImportDailySummaryHistory(ctx, q)
			if err == nil || state.ProcessedDays != 1 || state.Complete || len(state.Data) != 1 {
				t.Fatalf("failed date advanced cursor: %+v %v", state, err)
			}
			if failure == "storage" {
				if err := os.Chmod(checkpoint, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "missing-date" {
				key := client.cache.key(cacheRequest{"daily-summary", "2024-02-29", "2024-02-29"})
				if err := os.Remove(filepath.Join(dir, key+".json")); err != nil {
					t.Fatal(err)
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := r.URL.Query().Get("calendarDate")
				if date == "2024-02-28" {
					t.Error("committed date fetched again")
				}
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0}`, date)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportDailySummaryHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 3 || len(state.Data) != 3 {
				t.Fatalf("failed date could not resume: %+v %v", state, err)
			}
			if !validSummaryImport(state, q) {
				t.Fatal("resumed archive contains duplicates or invalid dates")
			}
			wantReads := int32(4)
			if failure == "storage" {
				wantReads = 3 // Uncommitted date is replayed from ordinary cache.
			}
			if reads.Load() != wantReads {
				t.Fatalf("unexpected request count: %d, want %d", reads.Load(), wantReads)
			}
		})
	}
}

func TestSummaryImportValidationAndIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}
	client, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	for _, q := range []SummaryImportQuery{
		{"", "2024-01-01", 1}, {"2024-01-02", "2024-01-01", 1}, {"2023-02-29", "2023-03-01", 1},
		{"2024-01-01", "2024-01-01", 0}, {"2024-01-01", "2024-01-01", 21}, {"0001-01-01", "9999-12-31", 1},
	} {
		if _, err := client.ImportDailySummaryHistory(context.Background(), q); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportDailySummaryHistory(ctx, summaryImportQuery()); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query contacted upstream")
	}
	for _, q := range []SummaryImportQuery{{"2024-02-29", "2024-02-29", 1}, {"2026-12-31", "2027-01-01", 2}, {"9999-12-31", "9999-12-31", 1}} {
		state, err := client.ImportDailySummaryHistory(context.Background(), q)
		if err != nil || !state.Complete || len(state.Data) != 0 || state.Data == nil {
			t.Fatalf("empty boundary import failed: %v", err)
		}
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		if _, err := other.ImportDailySummaryHistory(context.Background(), SummaryImportQuery{"2024-02-29", "2024-02-29", 1}); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 6 {
		t.Fatal("owner/region/range archives collided")
	}
	start, _ := parseDate("2024-01-01")
	q := SummaryImportQuery{StartDate: "2024-01-01", EndDate: start.AddDate(0, 0, MaxSummaryImportDays-1).Format("2006-01-02"), MaxBatches: 1}
	state, err := client.ImportDailySummaryHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 {
		t.Fatal("maximum range or budget not respected")
	}
	q.EndDate = start.AddDate(0, 0, MaxSummaryImportDays).Format("2006-01-02")
	if _, err := client.ImportDailySummaryHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) || reads.Load() != 7 {
		t.Fatal("oversized archive contacted upstream")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import requested data") })
	if _, err := uncached.ImportDailySummaryHistory(context.Background(), summaryImportQuery()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("accepted import without persistence")
	}
	client.Close()
	if _, err := client.ImportDailySummaryHistory(context.Background(), summaryImportQuery()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted import")
	}
}

func TestSummaryImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"envelope", "duplicate", "missing-date", "future-date", "wrong-range", "bad-cursor", "false-completion", "symlink"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			q := summaryImportQuery()
			state := SummaryImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: 1, Data: []DailySummary{{CalendarDate: q.StartDate}}}
			switch corruption {
			case "duplicate":
				state.Data = append(state.Data, state.Data[0])
				state.ProcessedDays = 2
			case "missing-date":
				state.Data[0].CalendarDate = ""
			case "future-date":
				state.Data[0].CalendarDate = "2024-02-29"
			case "wrong-range":
				state.EndDate = "2024-03-02"
			case "bad-cursor":
				state.ProcessedDays = -1
			case "false-completion":
				state.Complete = true
			}
			data, _ := json.Marshal(state)
			key := summaryCheckpointKey(client, q)
			if err := client.cache.save(context.Background(), cacheEntry{Version: cacheVersion, Key: key, FetchedAt: client.now(), Data: data}); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, key+".json")
			if corruption == "envelope" {
				os.WriteFile(path, []byte(`{`), 0600)
			}
			if corruption == "symlink" {
				os.Remove(path)
				os.Symlink(filepath.Join(t.TempDir(), "outside"), path)
			}
			_, err := client.ImportDailySummaryHistory(context.Background(), q)
			if !errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe) || exchanges.Load() != 0 {
				t.Fatalf("corruption not rejected: %v", err)
			}
		})
	}
}

func TestSummaryImportConcurrentCalls(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprintf(w, `{"calendarDate":%q}`, r.URL.Query().Get("calendarDate"))
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportDailySummaryHistory(context.Background(), summaryImportQuery())
			if err != nil || !state.Complete || len(state.Data) != 3 || !validSummaryImport(state, summaryImportQuery()) {
				t.Errorf("concurrent import failed: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent imports fetched dates repeatedly")
	}
}
