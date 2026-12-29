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

func heartRateImportQuery() HeartRateImportQuery {
	return HeartRateImportQuery{StartDate: "2024-02-28", EndDate: "2024-03-01", MaxBatches: 20}
}

func heartRateCheckpointKey(c *Client, q HeartRateImportQuery) string {
	return c.cache.key(cacheRequest{"heart-rate-import-v1", q.StartDate, q.EndDate})
}

func TestHeartRateImportPersistenceResumeAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := heartRateImportQuery()
	q.EndDate, q.MaxBatches = "2024-03-03", 1
	var dates []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		date := r.URL.Query().Get("date")
		if r.URL.Path != "/wellness-service/wellness/dailyHeartRate" || len(r.URL.Query()) != 1 {
			t.Error("unexpected HeartRate request")
		}
		dates = append(dates, date)
		switch date {
		case "2024-02-28":
			fmt.Fprintf(w, `{"calendarDate":{"localDate":%q,"date":"private"},"maxHeartRate":160,"minHeartRate":0,"restingHeartRate":55,"lastSevenDaysAvgRestingHeartRate":54,"abnormalHrThresholdValue":120,"lowAbnormalHrThresholdValue":40,"heartRateValues":[[123,44]],"heartRateValueDescriptors":[{"key":"private"}],"userProfilePk":123,"gps":{"latitude":45},"unknown":"private"}`, date)
		case "2024-02-29":
			fmt.Fprint(w, `null`)
		case "2024-03-01":
			w.WriteHeader(http.StatusNoContent)
		case "2024-03-02":
			fmt.Fprintf(w, `{"calendarDate":{"localDate":%q},"minHeartRate":null}`, date)
		case "2024-03-03":
			fmt.Fprintf(w, `{"calendarDate":{"localDate":%q},"minHeartRate":50,"restingHeartRate":0}`, date)
		default:
			t.Error("unexpected date")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	state, err := client.ImportHeartRateHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 || len(state.Data) != 1 {
		t.Fatalf("first batch: %+v %v", state, err)
	}
	item := &state.Data[0]
	if item.CalendarDate == nil || item.MinHeartRate == nil || *item.MinHeartRate != 0 || *item.MaxHeartRate != 160 || *item.RestingHeartRate != 55 || *item.LastSevenDaysAvgRestingHeartRate != 54 || *item.AbnormalHrThresholdValue != 120 || *item.LowAbnormalHrThresholdValue != 40 {
		t.Fatal("heart rate measures or thresholds changed")
	}
	item.CalendarDate.LocalDate = "2023-01-01"
	*item.MinHeartRate = 999
	client.Close()
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.ImportHeartRateHistory(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 5 || len(state.Data) != 3 || state.Data[0].CalendarDate.LocalDate != "2024-02-28" || *state.Data[0].MinHeartRate != 0 || state.Data[1].MinHeartRate != nil || *state.Data[2].MinHeartRate != 50 || *state.Data[2].RestingHeartRate != 0 {
		t.Fatalf("resume changed heart rate data: %+v %v", state, err)
	}
	if !reflect.DeepEqual(dates, []string{"2024-02-28", "2024-02-29", "2024-03-01", "2024-03-02", "2024-03-03"}) {
		t.Fatalf("date traversal has gaps or duplicates: %v", dates)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed import reached network") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportHeartRateHistory(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 3 || exchanges.Load() != 0 {
		t.Fatalf("completed archive was not durable: %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private HeartRate file")
		}
		body, _ := os.ReadFile(path)
		for _, excluded := range []string{"gps", "latitude", "userProfilePk", "heartRateValues", "heartRateValueDescriptors", "private", "unknown"} {
			if strings.Contains(string(body), excluded) {
				t.Fatalf("persisted excluded field %s", excluded)
			}
		}
	}
}

func TestHeartRateImportFailureResumeWithoutDuplicates(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "missing-calendar", "wrong-date", "null-calendar", "flat-date", "invalid-date", "metric-type", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := heartRateImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reads atomic.Int32
			var checkpoint string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := r.URL.Query().Get("date")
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
						fmt.Fprint(w, `{"calendarDate":{},"restingHeartRate":42}`)
						return
					case "missing-calendar":
						fmt.Fprint(w, `{}`)
						return
					case "null-calendar":
						fmt.Fprint(w, `{"calendarDate":null,"restingHeartRate":42}`)
						return
					case "flat-date":
						fmt.Fprint(w, `{"calendarDate":"2024-02-29"}`)
						return
					case "invalid-date":
						fmt.Fprint(w, `{"calendarDate":{"localDate":"2024-02-30"}}`)
						return
					case "metric-type":
						fmt.Fprint(w, `{"calendarDate":{"localDate":"2024-02-29"},"restingHeartRate":"private"}`)
						return
					case "wrong-date":
						fmt.Fprint(w, `{"calendarDate":{"localDate":"2024-02-28"}}`)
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
				fmt.Fprintf(w, `{"calendarDate":{"localDate":%q},"minHeartRate":0}`, date)
			}, Config{CacheDir: dir})
			checkpoint = filepath.Join(dir, heartRateCheckpointKey(client, q)+".json")
			state, err := client.ImportHeartRateHistory(ctx, q)
			if err == nil || state.ProcessedDays != 1 || state.Complete || len(state.Data) != 1 {
				t.Fatalf("failed date advanced cursor: %+v %v", state, err)
			}
			if failure == "storage" {
				if err := os.Chmod(checkpoint, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "missing-date" || failure == "missing-calendar" || failure == "null-calendar" {
				key := client.cache.key(cacheRequest{"daily-heart-rate", "2024-02-29", "2024-02-29"})
				if err := os.Remove(filepath.Join(dir, key+".json")); err != nil {
					t.Fatal(err)
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := r.URL.Query().Get("date")
				if date == "2024-02-28" {
					t.Error("committed date fetched again")
				}
				fmt.Fprintf(w, `{"calendarDate":{"localDate":%q},"minHeartRate":0}`, date)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportHeartRateHistory(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 3 || len(state.Data) != 3 {
				t.Fatalf("failed date could not resume: %+v %v", state, err)
			}
			if !validHeartRateImport(state, q) {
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

func TestHeartRateImportValidationAndIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}
	client, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	for _, q := range []HeartRateImportQuery{
		{"", "2024-01-01", 1}, {"2024-01-02", "2024-01-01", 1}, {"2023-02-29", "2023-03-01", 1},
		{"2024-01-01", "2024-01-01", 0}, {"2024-01-01", "2024-01-01", 21}, {"0001-01-01", "9999-12-31", 1},
	} {
		if _, err := client.ImportHeartRateHistory(context.Background(), q); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportHeartRateHistory(ctx, heartRateImportQuery()); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query contacted upstream")
	}
	for _, q := range []HeartRateImportQuery{{"2024-02-29", "2024-02-29", 1}, {"2026-12-31", "2027-01-01", 2}, {"9999-12-31", "9999-12-31", 1}} {
		state, err := client.ImportHeartRateHistory(context.Background(), q)
		if err != nil || !state.Complete || len(state.Data) != 0 || state.Data == nil {
			t.Fatalf("empty boundary import failed: %v", err)
		}
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		if _, err := other.ImportHeartRateHistory(context.Background(), HeartRateImportQuery{"2024-02-29", "2024-02-29", 1}); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 6 {
		t.Fatal("owner/region/range archives collided")
	}
	start, _ := parseDate("2024-01-01")
	q := HeartRateImportQuery{StartDate: "2024-01-01", EndDate: start.AddDate(0, 0, MaxHeartRateImportDays-1).Format("2006-01-02"), MaxBatches: 1}
	state, err := client.ImportHeartRateHistory(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 {
		t.Fatal("maximum range or budget not respected")
	}
	q.EndDate = start.AddDate(0, 0, MaxHeartRateImportDays).Format("2006-01-02")
	if _, err := client.ImportHeartRateHistory(context.Background(), q); !errors.Is(err, ErrInvalidRange) || reads.Load() != 7 {
		t.Fatal("oversized archive contacted upstream")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import requested data") })
	if _, err := uncached.ImportHeartRateHistory(context.Background(), heartRateImportQuery()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("accepted import without persistence")
	}
	client.Close()
	if _, err := client.ImportHeartRateHistory(context.Background(), heartRateImportQuery()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted import")
	}
}

func TestHeartRateImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"envelope", "duplicate", "missing-date", "missing-calendar", "future-date", "wrong-range", "bad-cursor", "false-completion", "symlink"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			q := heartRateImportQuery()
			state := HeartRateImport{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: 1, Data: []HeartRate{{CalendarDate: &LocalCalendarDate{LocalDate: q.StartDate}}}}
			switch corruption {
			case "duplicate":
				state.Data = append(state.Data, state.Data[0])
				state.ProcessedDays = 2
			case "missing-date":
				state.Data[0].CalendarDate.LocalDate = ""
			case "missing-calendar":
				state.Data[0].CalendarDate = nil
			case "future-date":
				state.Data[0].CalendarDate.LocalDate = "2024-02-29"
			case "wrong-range":
				state.EndDate = "2024-03-02"
			case "bad-cursor":
				state.ProcessedDays = -1
			case "false-completion":
				state.Complete = true
			}
			data, _ := json.Marshal(state)
			key := heartRateCheckpointKey(client, q)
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
			_, err := client.ImportHeartRateHistory(context.Background(), q)
			if !errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe) || exchanges.Load() != 0 {
				t.Fatalf("corruption not rejected: %v", err)
			}
		})
	}
}

func TestHeartRateImportConcurrentCalls(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprintf(w, `{"calendarDate":{"localDate":%q}}`, r.URL.Query().Get("date"))
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportHeartRateHistory(context.Background(), heartRateImportQuery())
			if err != nil || !state.Complete || len(state.Data) != 3 || !validHeartRateImport(state, heartRateImportQuery()) {
				t.Errorf("concurrent import failed: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent imports fetched dates repeatedly")
	}
}
