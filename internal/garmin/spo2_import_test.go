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

func spo2ImportQuery() SpO2ImportQuery {
	return SpO2ImportQuery{StartDate: "2024-02-28", EndDate: "2024-03-01", MaxBatches: 20}
}

func spo2CheckpointKey(c *Client, q SpO2ImportQuery) string {
	return c.cache.key(cacheRequest{"spo2-import-v1", q.StartDate, q.EndDate})
}

func TestSpO2ImportPersistenceResumeAndPrivacy(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	q := spo2ImportQuery()
	q.EndDate, q.MaxBatches = "2024-03-03", 1
	var dates []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		date := strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/")
		if date == r.URL.Path || r.URL.RawQuery != "" {
			t.Error("unexpected SpO2 request")
		}
		dates = append(dates, date)
		switch date {
		case "2024-02-28":
			fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":97.5,"lowestSpO2":0,"lastSevenDaysAvgSpO2":96.75,"latestSpO2":98,"avgSleepSpO2":95.25,"avgTomorrowSleepSpO2":96.5,"spO2HourlyAverages":[{"private":42}],"spO2SingleValues":[[123,44]],"userProfilePk":123,"gps":{"latitude":45},"unknown":"private","startTimestampGMT":"private"}`, date)
		case "2024-02-29":
			fmt.Fprint(w, `null`)
		case "2024-03-01":
			w.WriteHeader(http.StatusNoContent)
		case "2024-03-02":
			fmt.Fprintf(w, `{"calendarDate":%q,"lowestSpO2":null}`, date)
		case "2024-03-03":
			fmt.Fprintf(w, `{"calendarDate":%q,"lowestSpO2":94,"averageSpO2":0}`, date)
		default:
			t.Error("unexpected date")
		}
	}
	client, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	state, err := client.ImportSpO2History(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 || len(state.Data) != 1 {
		t.Fatalf("first batch: %+v %v", state, err)
	}
	item := &state.Data[0]
	if item.LowestSpO2 == nil || *item.LowestSpO2 != 0 || *item.AverageSpO2 != 97.5 || *item.LastSevenDaysAvgSpO2 != 96.75 || *item.LatestSpO2 != 98 || *item.AvgSleepSpO2 != 95.25 || *item.AvgTomorrowSleepSpO2 != 96.5 {
		t.Fatal("SpO2 measurements changed")
	}
	item.CalendarDate = "2023-01-01"
	*item.LowestSpO2 = 999
	*item.AverageSpO2 = 999
	client.Close()
	resumed, _ := newTestClientConfig(t, handler, Config{CacheDir: dir})
	q.MaxBatches = 20
	state, err = resumed.ImportSpO2History(context.Background(), q)
	if err != nil || !state.Complete || state.ProcessedDays != 5 || len(state.Data) != 3 || state.Data[0].CalendarDate != "2024-02-28" || *state.Data[0].LowestSpO2 != 0 || *state.Data[0].AverageSpO2 != 97.5 || state.Data[1].LowestSpO2 != nil || *state.Data[2].LowestSpO2 != 94 || *state.Data[2].AverageSpO2 != 0 {
		t.Fatalf("resume changed SpO2 data: %+v %v", state, err)
	}
	if !reflect.DeepEqual(dates, []string{"2024-02-28", "2024-02-29", "2024-03-01", "2024-03-02", "2024-03-03"}) {
		t.Fatalf("date traversal has gaps or duplicates: %v", dates)
	}
	resumed.Close()
	finished, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("completed import reached network") }, Config{CacheDir: dir})
	clock := useVirtualClock(finished)
	clock.now = clock.now.AddDate(1, 0, 0)
	state, err = finished.ImportSpO2History(context.Background(), q)
	if err != nil || !state.Complete || len(state.Data) != 3 || exchanges.Load() != 0 {
		t.Fatalf("completed archive was not durable: %v", err)
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatal("non-private SpO2 file")
		}
		body, _ := os.ReadFile(path)
		for _, excluded := range []string{"gps", "latitude", "userProfilePk", "spO2HourlyAverages", "spO2SingleValues", "startTimestampGMT", "private", "unknown"} {
			if strings.Contains(string(body), excluded) {
				t.Fatalf("persisted excluded field %s", excluded)
			}
		}
	}
}

func TestSpO2ImportFailureResumeWithoutDuplicates(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"403", "429", "json", "missing-date", "wrong-date", "null-calendar", "object-date", "invalid-date", "metric-type", "cancel", "storage"} {
		t.Run(failure, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			q := spo2ImportQuery()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var reads atomic.Int32
			var checkpoint string
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/")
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
						fmt.Fprint(w, `{"lowestSpO2":42}`)
						return
					case "null-calendar":
						fmt.Fprint(w, `{"calendarDate":null,"lowestSpO2":42}`)
						return
					case "object-date":
						fmt.Fprint(w, `{"calendarDate":{"localDate":"2024-02-29"}}`)
						return
					case "invalid-date":
						fmt.Fprint(w, `{"calendarDate":"2024-02-30"}`)
						return
					case "metric-type":
						fmt.Fprint(w, `{"calendarDate":"2024-02-29","averageSpO2":"private"}`)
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
				fmt.Fprintf(w, `{"calendarDate":%q,"lowestSpO2":0}`, date)
			}, Config{CacheDir: dir})
			checkpoint = filepath.Join(dir, spo2CheckpointKey(client, q)+".json")
			state, err := client.ImportSpO2History(ctx, q)
			if err == nil || state.ProcessedDays != 1 || state.Complete || len(state.Data) != 1 {
				t.Fatalf("failed date advanced cursor: %+v %v", state, err)
			}
			if failure == "storage" {
				if err := os.Chmod(checkpoint, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if failure == "missing-date" || failure == "null-calendar" {
				key := client.cache.key(cacheRequest{"daily-spo2", "2024-02-29", "2024-02-29"})
				if err := os.Remove(filepath.Join(dir, key+".json")); err != nil {
					t.Fatal(err)
				}
			}
			client.Close()
			resumed, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
				reads.Add(1)
				date := strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/")
				if date == "2024-02-28" {
					t.Error("committed date fetched again")
				}
				fmt.Fprintf(w, `{"calendarDate":%q,"lowestSpO2":0}`, date)
			}, Config{CacheDir: dir})
			state, err = resumed.ImportSpO2History(context.Background(), q)
			if err != nil || !state.Complete || state.ProcessedDays != 3 || len(state.Data) != 3 {
				t.Fatalf("failed date could not resume: %+v %v", state, err)
			}
			if !validSpO2Import(state, q) {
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

func TestSpO2ImportValidationAndIsolation(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "cache")
	var reads atomic.Int32
	handler := func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}
	client, exchanges := newTestClientConfig(t, handler, Config{CacheDir: dir})
	for _, q := range []SpO2ImportQuery{
		{"", "2024-01-01", 1}, {"2024-01-02", "2024-01-01", 1}, {"2023-02-29", "2023-03-01", 1},
		{"2024-01-01", "2024-01-01", 0}, {"2024-01-01", "2024-01-01", 21}, {"0001-01-01", "9999-12-31", 1},
	} {
		if _, err := client.ImportSpO2History(context.Background(), q); err == nil {
			t.Fatal("invalid query accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ImportSpO2History(ctx, spo2ImportQuery()); !errors.Is(err, context.Canceled) || exchanges.Load() != 0 {
		t.Fatal("invalid/cancelled query contacted upstream")
	}
	for _, q := range []SpO2ImportQuery{{"2024-02-29", "2024-02-29", 1}, {"2026-12-31", "2027-01-01", 2}, {"9999-12-31", "9999-12-31", 1}} {
		state, err := client.ImportSpO2History(context.Background(), q)
		if err != nil || !state.Complete || len(state.Data) != 0 || state.Data == nil {
			t.Fatalf("empty boundary import failed: %v", err)
		}
	}
	for _, cfg := range []Config{{APIKey: "other-synthetic-key", CacheDir: dir}, {Region: China, CacheDir: dir}} {
		other, _ := newTestClientConfig(t, handler, cfg)
		if _, err := other.ImportSpO2History(context.Background(), SpO2ImportQuery{"2024-02-29", "2024-02-29", 1}); err != nil {
			t.Fatal(err)
		}
	}
	if reads.Load() != 6 {
		t.Fatal("owner/region/range archives collided")
	}
	start, _ := parseDate("2024-01-01")
	q := SpO2ImportQuery{StartDate: "2024-01-01", EndDate: start.AddDate(0, 0, MaxSpO2ImportDays-1).Format("2006-01-02"), MaxBatches: 1}
	state, err := client.ImportSpO2History(context.Background(), q)
	if err != nil || state.Complete || state.ProcessedDays != 1 {
		t.Fatal("maximum range or budget not respected")
	}
	q.EndDate = start.AddDate(0, 0, MaxSpO2ImportDays).Format("2006-01-02")
	if _, err := client.ImportSpO2History(context.Background(), q); !errors.Is(err, ErrInvalidRange) || reads.Load() != 7 {
		t.Fatal("oversized archive contacted upstream")
	}
	uncached, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("uncached import requested data") })
	if _, err := uncached.ImportSpO2History(context.Background(), spo2ImportQuery()); !errors.Is(err, ErrInvalidConfig) {
		t.Fatal("accepted import without persistence")
	}
	client.Close()
	if _, err := client.ImportSpO2History(context.Background(), spo2ImportQuery()); !errors.Is(err, ErrClosed) {
		t.Fatal("closed client accepted import")
	}
}

func TestSpO2ImportCorruptionFailsClosed(t *testing.T) {
	t.Parallel()
	for _, corruption := range []string{"envelope", "duplicate", "missing-date", "future-date", "wrong-range", "bad-cursor", "false-completion", "symlink"} {
		t.Run(corruption, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("corrupt archive fetched") }, Config{CacheDir: dir})
			q := spo2ImportQuery()
			state := SpO2Import{StartDate: q.StartDate, EndDate: q.EndDate, ProcessedDays: 1, Data: []SpO2{{CalendarDate: q.StartDate}}}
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
			key := spo2CheckpointKey(client, q)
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
			_, err := client.ImportSpO2History(context.Background(), q)
			if !errors.Is(err, ErrImportState) && !errors.Is(err, ErrCacheUnsafe) || exchanges.Load() != 0 {
				t.Fatalf("corruption not rejected: %v", err)
			}
		})
	}
}

func TestSpO2ImportConcurrentCalls(t *testing.T) {
	t.Parallel()
	var reads atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		fmt.Fprintf(w, `{"calendarDate":%q}`, strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/"))
	}, Config{CacheDir: filepath.Join(t.TempDir(), "cache")})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			state, err := client.ImportSpO2History(context.Background(), spo2ImportQuery())
			if err != nil || !state.Complete || len(state.Data) != 3 || !validSpO2Import(state, spo2ImportQuery()) {
				t.Errorf("concurrent import failed: %v", err)
			}
		})
	}
	wg.Wait()
	if reads.Load() != 3 {
		t.Fatal("concurrent imports fetched dates repeatedly")
	}
}
