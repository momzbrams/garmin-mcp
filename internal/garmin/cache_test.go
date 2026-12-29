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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPersistentReadsSurviveRestart(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"summary", "sleep", "range", "hrv", "body-battery", "weight", "vo2-max", "stress", "heart-rate", "spo2"} {
		t.Run(kind, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "cache")
			var requests atomic.Int32
			fixture := `{"calendarDate":"2026-12-01","totalSteps":0,"sleepTimeSeconds":27000,"awakeCount":0,"latitude":45.0,"longitude":-73.0,"userProfileId":123,"displayName":"synthetic-private-name","unknown":{"coordinates":[1,2]}}`
			client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				if kind == "range" {
					fmt.Fprintf(w, "[%s]", fixture)
				} else if kind == "vo2-max" {
					fmt.Fprint(w, `[{"generic":{"calendarDate":"2026-12-01","vo2MaxValue":0,"vo2MaxPreciseValue":42.75,"userProfileId":123},"cycling":{"calendarDate":"2026-12-02","vo2MaxValue":50,"timestampGMT":123},"rowing":{"vo2MaxValue":38.5,"gps":{"latitude":45}},"unknown":{"displayName":"synthetic-private-name"}}]`)
				} else if kind == "stress" {
					fmt.Fprint(w, `[{"calendarDate":"2026-12-01","values":{"overallStressLevel":0,"highStressDuration":123.5,"latitude":45,"private":"synthetic-private-name","unknown":1},"gps":{"latitude":45},"userProfileId":123}]`)
				} else if kind == "spo2" {
					fmt.Fprint(w, `{"calendarDate":"2026-12-01","averageSpO2":97.25,"lowestSpO2":0,"latestSpO2":98,"spO2SingleValues":[[123,98]],"spO2SingleValuesDescriptorList":[{"key":"synthetic-private-name"}],"spO2HourlyAverages":[[123,98]],"spO2HourlyAveragesDescriptorList":[{"key":"synthetic-private-name"}],"monitoringEnvironmentValues":[[123,1]],"monitoringEnvironmentValuesDescriptorList":[{"key":"synthetic-private-name"}],"userProfilePK":123,"latestSpO2TimestampGMT":"synthetic-private-name","gps":{"latitude":45}}`)
				} else if kind == "heart-rate" {
					fmt.Fprint(w, `{"calendarDate":{"localDate":"2026-12-01","date":"synthetic-private-name"},"restingHeartRate":55,"minHeartRate":0,"maxHeartRate":180,"heartRateValues":[[123,55]],"abnormalHRValuesArray":[[123,180]],"heartRateValueDescriptors":[{"key":"synthetic-private-name"}],"userProfilePK":123,"startTimestampGMT":{"date":"synthetic-private-name"},"gps":{"latitude":45}}`)
				} else if kind == "weight" {
					fmt.Fprint(w, `[{"calendarDate":"2026-12-01","weight":72.5,"bmi":0,"date":123,"timestampGMT":456,"gps":{"latitude":45},"userProfileId":123,"displayName":"synthetic-private-name"}]`)
				} else if kind == "body-battery" {
					fmt.Fprint(w, `[{"date":"2026-12-01","charged":0,"drained":25,"gps":{"latitude":45},"bodyBatteryActivityEvent":[{"shortFeedback":"synthetic-private-name"}]}]`)
				} else if kind == "hrv" {
					fmt.Fprint(w, `{"hrvSummary":{"calendarDate":"2026-12-01","lastNightAvg":0,"weeklyAvg":42,"userProfilePk":123,"feedbackPhrase":"synthetic-private-name"},"userProfilePk":123,"hrvReadings":[{"hrvValue":42}]}`)
				} else {
					fmt.Fprint(w, fixture)
				}
			}, Config{CacheDir: dir})
			read := func(c *Client) (any, error) {
				switch kind {
				case "summary":
					return c.DailySummary(context.Background(), "2026-12-01")
				case "sleep":
					return c.DailySleep(context.Background(), "2026-12-01")
				case "vo2-max":
					return c.VO2MaxSummaries(context.Background(), "2026-12-01", "2026-12-02")
				case "stress":
					return c.StressSummaries(context.Background(), "2026-12-01", "2026-12-02")
				case "spo2":
					return c.DailySpO2(context.Background(), "2026-12-01")
				case "heart-rate":
					return c.DailyHeartRate(context.Background(), "2026-12-01")
				case "weight":
					return c.WeightEntries(context.Background(), "2026-12-01", "2026-12-02")
				case "body-battery":
					return c.BodyBatteryReports(context.Background(), "2026-12-01", "2026-12-02")
				case "hrv":
					return c.DailyHRV(context.Background(), "2026-12-01")
				default:
					return c.SleepSummaries(context.Background(), "2026-12-01", "2026-12-02")
				}
			}
			first, err := read(client)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(first)
			// Mutating a returned value must not poison a future cache hit.
			mutated := int64(999)
			switch value := first.(type) {
			case *DailySummary:
				value.TotalSteps = &mutated
			case *Sleep:
				value.SleepTimeSeconds = &mutated
			case *HRV:
				value.Summary.LastNightAverage = &mutated
			case []VO2MaxSummary:
				changedVO2 := 999.0
				value[0].Generic.VO2MaxValue = &changedVO2
				value[0].Cycling = nil
			case []StressSummary:
				changedStress := 999.0
				value[0].Values.OverallStressLevel = &changedStress
			case *SpO2:
				changedSpO2 := 999.0
				value.AverageSpO2 = &changedSpO2
				value.LowestSpO2 = &mutated
				value.CalendarDate = "2026-12-02"
			case *HeartRate:
				value.RestingHeartRate = &mutated
				value.CalendarDate.LocalDate = "2026-12-02"
			case []WeightEntry:
				changedWeight := 999.0
				value[0].Weight = &changedWeight
			case []BodyBatteryReport:
				value[0].Charged = &mutated
			case []Sleep:
				value[0].SleepTimeSeconds = &mutated
			}
			second, err := read(client)
			got, _ := json.Marshal(second)
			if err != nil || !bytes.Equal(got, want) || requests.Load() != 1 || exchanges.Load() != 1 {
				t.Fatalf("repeat read did not use an independent cached value: %v", err)
			}
			if err := client.Close(); err != nil {
				t.Fatal(err)
			}
			restarted, newExchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) {
				t.Error("fresh persisted read contacted the upstream")
			}, Config{CacheDir: dir})
			value, err := read(restarted)
			got, _ = json.Marshal(value)
			if err != nil || !bytes.Equal(got, want) || newExchanges.Load() != 0 {
				t.Fatalf("restart did not reuse the durable record without authentication: %v", err)
			}
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 1 {
				t.Fatal("expected one committed record and no temporary file")
			}
			info, err := os.Stat(dir)
			if err != nil || info.Mode().Perm() != 0700 {
				t.Fatal("cache directory is not private")
			}
			path := filepath.Join(dir, files[0].Name())
			info, err = os.Stat(path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("cache record is not private")
			}
			body, err := os.ReadFile(path)
			if err != nil || !json.Valid(body) {
				t.Fatal("committed record is not valid JSON")
			}
			if (kind == "weight" || kind == "heart-rate") && bytes.Contains(body, []byte(`"date"`)) {
				t.Fatal("weight epoch date was persisted")
			}
			for _, excluded := range []string{testAPIKey, "synthetic-signature", "latitude", "longitude", "coordinates", "userProfile", "synthetic-private-name", "unknown", "hrvReadings", "feedbackPhrase", "bodyBatteryActivityEvent", "timestampGMT", "heartRateValues", "abnormalHRValuesArray", "heartRateValueDescriptors", "startTimestampGMT", "spO2SingleValues", "spO2HourlyAverages", "monitoringEnvironment", "latestSpO2Timestamp"} {
				if bytes.Contains(body, []byte(excluded)) || strings.Contains(files[0].Name(), excluded) {
					t.Fatalf("forbidden field or credential %q was persisted", excluded)
				}
			}
		})
	}
}

func TestCacheFreshnessAndLateData(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"recent", "history", "future", "missing history"} {
		t.Run(kind, func(t *testing.T) {
			var requests atomic.Int32
			policy := CachePolicy{RecentTTL: time.Minute, HistoryTTL: 10 * time.Minute, MissingTTL: 10 * time.Second}
			date := time.Now().UTC().Format(time.DateOnly)
			ttl := policy.RecentTTL
			if kind == "history" || kind == "missing history" {
				date = "2020-01-01"
				ttl = policy.HistoryTTL
			}
			if kind == "future" {
				date = time.Now().UTC().AddDate(0, 0, 2).Format(time.DateOnly)
			}
			if kind == "missing history" {
				ttl = policy.MissingTTL
			}
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
				if requests.Add(1) == 1 && kind == "missing history" {
					w.WriteHeader(204)
					return
				}
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":%d}`, date, requests.Load())
			}, Config{CacheDir: t.TempDir(), CachePolicy: policy})
			clock := useVirtualClock(client)
			first, err := client.DailySummary(context.Background(), date)
			if kind == "missing history" {
				if err != ErrNoData || first != nil {
					t.Fatal("missing data was converted to a measurement")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			clock.now = clock.now.Add(ttl - time.Nanosecond)
			_, err = client.DailySummary(context.Background(), date)
			if (kind == "missing history" && err != ErrNoData) || (kind != "missing history" && err != nil) || requests.Load() != 1 {
				t.Fatal("fresh record was requested again")
			}
			clock.now = clock.now.Add(time.Nanosecond)
			updated, err := client.DailySummary(context.Background(), date)
			if err != nil || requests.Load() != 2 || updated.TotalSteps == nil || *updated.TotalSteps != 2 {
				t.Fatalf("expired or previously missing data was not refreshed: %v", err)
			}
		})
	}
}

func TestEmptyRangeIsRetriedWithoutChangingItsResultSemantics(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			fmt.Fprint(w, `[]`)
			return
		}
		fmt.Fprint(w, `[{"calendarDate":"2020-01-01","sleepTimeSeconds":27000}]`)
	}, Config{CacheDir: t.TempDir(), CachePolicy: CachePolicy{MissingTTL: time.Minute}})
	clock := useVirtualClock(client)
	for range 2 {
		value, err := client.SleepSummaries(context.Background(), "2020-01-01", "2020-01-02")
		if err != nil || value == nil || len(value) != 0 || requests.Load() != 1 {
			t.Fatalf("empty success was not preserved and briefly cached: %v", err)
		}
	}
	clock.now = clock.now.Add(time.Minute)
	value, err := client.SleepSummaries(context.Background(), "2020-01-01", "2020-01-02")
	if err != nil || len(value) != 1 || requests.Load() != 2 {
		t.Fatalf("late historical data stayed hidden behind an empty cache: %v", err)
	}
}

func TestMissingDataAndShorterPolicySurviveRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }, Config{CacheDir: dir})
	if _, err := client.DailySummary(context.Background(), "2020-01-01"); err != ErrNoData {
		t.Fatal(err)
	}
	key := client.cache.key(cacheRequest{"daily-summary", "2020-01-01", "2020-01-01"})
	entry, found, err := client.cache.load(context.Background(), key)
	if err != nil || !found || !entry.Missing {
		t.Fatal("missing data was not persisted")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	restarted, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, `{"calendarDate":"2020-01-01","totalSteps":0}`)
	}, Config{CacheDir: dir, CachePolicy: CachePolicy{MissingTTL: time.Minute}})
	clock := useVirtualClock(restarted)
	clock.now = entry.FetchedAt.Add(time.Minute - time.Nanosecond)
	if _, err := restarted.DailySummary(context.Background(), "2020-01-01"); err != ErrNoData || exchanges.Load() != 0 {
		t.Fatal("fresh missing record did not survive restart")
	}
	clock.now = clock.now.Add(time.Nanosecond)
	value, err := restarted.DailySummary(context.Background(), "2020-01-01")
	if err != nil || value.TotalSteps == nil || *value.TotalSteps != 0 || requests.Load() != 1 {
		t.Fatalf("shorter policy was not applied to the persisted record: %v", err)
	}
}

func TestCacheIsolatesRequestKeyAndRegion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, cfg := range []Config{
		{APIKey: testAPIKey, CacheDir: dir},
		{APIKey: "another-synthetic-key", CacheDir: dir},
		{APIKey: testAPIKey, Region: China, CacheDir: dir},
	} {
		var requests atomic.Int32
		client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			fmt.Fprint(w, `{"calendarDate":"2026-12-01","sleepTimeSeconds":28000}`)
		}, cfg)
		if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != nil {
			t.Fatal(err)
		}
		if exchanges.Load() != 1 || requests.Load() != 1 {
			t.Fatal("different credentials or regions shared a cached record")
		}
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 3 {
		t.Fatal("expected separate opaque records per credential and region")
	}
}

func TestCacheExactRangeIsolation(t *testing.T) {
	t.Parallel()
	var singles, ranges atomic.Int32
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "SummariesByDate") {
			ranges.Add(1)
			fmt.Fprint(w, `[]`)
		} else {
			singles.Add(1)
			fmt.Fprint(w, `{"calendarDate":"2026-12-01"}`)
		}
	}, Config{CacheDir: t.TempDir()})
	if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := client.SleepSummaries(context.Background(), "2026-12-01", "2026-12-02"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.SleepSummaries(context.Background(), "2026-12-01", "2026-12-03"); err != nil {
		t.Fatal(err)
	}
	if singles.Load() != 1 || ranges.Load() != 2 {
		t.Fatal("exact range coverage was confused with a daily or overlapping record")
	}
}

func TestConcurrentCacheMissIsFetchedOnce(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	client, exchanges := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		fmt.Fprint(w, `{"sleepTimeSeconds":27000}`)
	}, Config{CacheDir: t.TempDir()})
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			value, err := client.DailySleep(context.Background(), "2026-12-01")
			if err != nil || value.SleepTimeSeconds == nil || *value.SleepTimeSeconds != 27000 {
				t.Errorf("concurrent read failed: %v", err)
			}
		})
	}
	group.Wait()
	if requests.Load() != 1 || exchanges.Load() != 1 {
		t.Fatal("concurrent misses caused duplicate upstream requests")
	}
}

func TestCacheRepairsInvalidRecords(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"truncated", "oversized", "wrong version", "wrong key", "future timestamp", "wrong data type", "wrong date", "missing payload", "contradiction", "trailing JSON", "unknown metadata"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			var requests atomic.Int32
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				fmt.Fprint(w, `{"calendarDate":"2026-12-01","sleepTimeSeconds":27000}`)
			}, Config{CacheDir: dir})
			if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != nil {
				t.Fatal(err)
			}
			key := client.cache.key(cacheRequest{"daily-sleep", "2026-12-01", "2026-12-01"})
			path := filepath.Join(dir, key+".json")
			body, _ := os.ReadFile(path)
			var entry cacheEntry
			if json.Unmarshal(body, &entry) != nil {
				t.Fatal("initial cache record is invalid")
			}
			switch kind {
			case "wrong version":
				entry.Version++
			case "wrong key":
				entry.Key = "unrelated-record"
			case "future timestamp":
				entry.FetchedAt = time.Now().Add(time.Hour)
			case "wrong data type":
				entry.Data = json.RawMessage(`{"sleepTimeSeconds":"synthetic-sensitive-value"}`)
			case "wrong date":
				entry.Data = json.RawMessage(`{"calendarDate":"2026-12-02"}`)
			case "missing payload":
				entry.Data = nil
			case "contradiction":
				entry.Missing = true
			}
			body, _ = json.Marshal(entry)
			switch kind {
			case "truncated":
				body = []byte(`{"version":`)
			case "oversized":
				body = bytes.Repeat([]byte("x"), maxCacheBytes+1)
			case "trailing JSON":
				body = append(body, []byte(` {}`)...)
			case "unknown metadata":
				body = append(body[:len(body)-1], []byte(`,"unknown":true}`)...)
			}
			if os.WriteFile(path, body, 0600) != nil {
				t.Fatal("cannot seed invalid cache fixture")
			}
			value, err := client.DailySleep(context.Background(), "2026-12-01")
			if err != nil || requests.Load() != 2 || value.SleepTimeSeconds == nil || *value.SleepTimeSeconds != 27000 {
				t.Fatalf("invalid record was not safely replaced: %v", err)
			}
			if _, found, err := client.cache.load(context.Background(), key); err != nil || !found {
				t.Fatal("replacement cache record is not readable")
			}
		})
	}
}

func TestFailedRefreshPreservesRecordWithoutServingStaleData(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	dir := t.TempDir()
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) > 1 {
			w.WriteHeader(503)
			return
		}
		fmt.Fprint(w, `{"totalSteps":100}`)
	}, Config{CacheDir: dir, CachePolicy: CachePolicy{RecentTTL: time.Second, HistoryTTL: time.Second}})
	client.maxRetries = 0
	clock := useVirtualClock(client)
	if _, err := client.DailySummary(context.Background(), "2026-12-01"); err != nil {
		t.Fatal(err)
	}
	key := client.cache.key(cacheRequest{"daily-summary", "2026-12-01", "2026-12-01"})
	path := filepath.Join(dir, key+".json")
	before, _ := os.ReadFile(path)
	clock.now = clock.now.Add(time.Second)
	result, err := client.DailySummary(context.Background(), "2026-12-01")
	assertHTTPError(t, err, 503)
	if result != nil {
		t.Fatal("failed refresh silently returned stale health data")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("failed refresh modified the previous committed record")
	}
}

func TestCacheDoesNotPersistUpstreamErrorsOrInvalidDates(t *testing.T) {
	t.Parallel()
	for _, fixture := range []string{"HTTP error", `not JSON`, `{"calendarDate":"synthetic-sensitive-value"}`, `{"calendarDate":"2026-12-02"}`} {
		t.Run(fixture, func(t *testing.T) {
			dir := t.TempDir()
			client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
				if fixture == "HTTP error" {
					w.WriteHeader(403)
				}
				fmt.Fprint(w, fixture)
			}, Config{CacheDir: dir})
			result, err := client.DailySleep(context.Background(), "2026-12-01")
			if err == nil || result != nil || strings.Contains(err.Error(), "synthetic-sensitive-value") {
				t.Fatal("invalid upstream data was not safely rejected")
			}
			files, _ := os.ReadDir(dir)
			if len(files) != 0 {
				t.Fatal("an upstream error or invalid result was cached")
			}
		})
	}
}

func TestCacheRejectsUnsafeFilesystemObjects(t *testing.T) {
	t.Parallel()
	t.Run("root symlink", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside")
		if os.Mkdir(outside, 0700) != nil || os.Symlink(outside, filepath.Join(base, "cache")) != nil {
			t.Fatal("cannot create symlink fixture")
		}
		if _, err := NewClient(Config{APIKey: testAPIKey, CacheDir: filepath.Join(base, "cache")}); err != ErrCacheUnsafe {
			t.Fatal("symlink cache root accepted")
		}
	})
	t.Run("public directory", func(t *testing.T) {
		dir := t.TempDir()
		if os.Chmod(dir, 0755) != nil {
			t.Fatal("cannot set fixture permissions")
		}
		if _, err := NewClient(Config{APIKey: testAPIKey, CacheDir: dir}); err != ErrCacheUnsafe {
			t.Fatal("publicly accessible cache directory accepted")
		}
	})
	t.Run("permissions changed after opening", func(t *testing.T) {
		dir := t.TempDir()
		client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) {
			t.Error("unsafe directory should fail before contacting upstream")
		}, Config{CacheDir: dir})
		if os.Chmod(dir, 0755) != nil {
			t.Fatal("cannot change fixture permissions")
		}
		if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != ErrCacheUnsafe || exchanges.Load() != 0 {
			t.Fatal("cache ignored unsafe permissions after initialization")
		}
	})
	for _, kind := range []string{"symlink", "public file", "directory"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			client, exchanges := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) {
				t.Error("unsafe cache object should fail before contacting upstream")
			}, Config{CacheDir: dir})
			key := client.cache.key(cacheRequest{"daily-sleep", "2026-12-01", "2026-12-01"})
			path := filepath.Join(dir, key+".json")
			outside := filepath.Join(t.TempDir(), "private.json")
			marker := []byte("synthetic-sensitive-value")
			if os.WriteFile(outside, marker, 0600) != nil {
				t.Fatal("cannot create outside fixture")
			}
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(outside, path)
			case "public file":
				err = os.WriteFile(path, []byte(`{}`), 0644)
				if err == nil {
					err = os.Chmod(path, 0644)
				}
			case "directory":
				err = os.Mkdir(path, 0700)
			}
			if err != nil {
				t.Fatal("cannot create unsafe fixture")
			}
			_, err = client.DailySleep(context.Background(), "2026-12-01")
			if err != ErrCacheUnsafe || exchanges.Load() != 0 {
				t.Fatal("unsafe cache object was followed or ignored")
			}
			body, _ := os.ReadFile(outside)
			if !bytes.Equal(body, marker) {
				t.Fatal("outside file was modified")
			}
		})
	}
}

func TestCacheRootHandleSurvivesDirectoryReplacement(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dir, moved, outside := filepath.Join(base, "cache"), filepath.Join(base, "moved"), filepath.Join(base, "outside")
	client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{}`) }, Config{CacheDir: dir})
	if os.Rename(dir, moved) != nil || os.Mkdir(outside, 0700) != nil || os.Symlink(outside, dir) != nil {
		t.Fatal("cannot replace directory fixture")
	}
	if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(outside)
	committed, _ := os.ReadDir(moved)
	if len(files) != 0 || len(committed) != 1 {
		t.Fatal("cache write escaped its original opened root")
	}
}

func TestCacheAtomicReplacementAndAbandonedTemporaryFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	client, _ := newTestClientConfig(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected upstream call") }, Config{CacheDir: dir})
	key := client.cache.key(cacheRequest{"daily-summary", "2026-12-01", "2026-12-01"})
	entry := cacheEntry{Version: cacheVersion, Key: key, FetchedAt: time.Now(), Data: json.RawMessage(`{"totalSteps":0}`)}
	if err := client.cache.save(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	if os.WriteFile(filepath.Join(dir, ".tmp-abandoned"), []byte(`{"truncated":`), 0600) != nil {
		t.Fatal("cannot seed interrupted write fixture")
	}
	var group sync.WaitGroup
	for worker := range 4 {
		group.Go(func() {
			for step := range 10 {
				updated := entry
				updated.Data = json.RawMessage(fmt.Sprintf(`{"totalSteps":%d}`, worker*10+step))
				if err := client.cache.save(context.Background(), updated); err != nil {
					t.Error(err)
				}
			}
		})
	}
	for range 40 {
		loaded, found, err := client.cache.load(context.Background(), key)
		if err != nil || !found || !json.Valid(loaded.Data) {
			t.Errorf("reader observed an incomplete atomic replacement: %v", err)
		}
	}
	group.Wait()
	result, err := client.DailySummary(context.Background(), "2026-12-01")
	if err != nil || result.TotalSteps == nil {
		t.Fatalf("interrupted temporary file interfered with a committed read: %v", err)
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 2 {
		t.Fatal("successful atomic writes left unexpected temporary files")
	}
}

func TestCacheFailureAndClose(t *testing.T) {
	t.Parallel()
	t.Run("storage error is explicit and sanitized", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permission denial requires an unprivileged user")
		}
		dir := t.TempDir()
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{}`) }, Config{CacheDir: dir})
		if os.Chmod(dir, 0500) != nil {
			t.Fatal("cannot make fixture read-only")
		}
		t.Cleanup(func() { os.Chmod(dir, 0700) })
		result, err := client.DailySleep(context.Background(), "2026-12-01")
		if err != ErrCacheIO || result != nil || strings.Contains(err.Error(), dir) {
			t.Fatalf("cache write failure was hidden or exposed a private path: %v", err)
		}
	})
	t.Run("cancellation and close", func(t *testing.T) {
		dir := t.TempDir()
		var requests atomic.Int32
		client, _ := newTestClientConfig(t, func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			fmt.Fprint(w, `{}`)
		}, Config{CacheDir: dir})
		if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := client.DailySleep(ctx, "2026-12-01"); !errors.Is(err, context.Canceled) {
			t.Fatal("canceled operation returned cached data")
		}
		if client.Close() != nil || client.Close() != nil {
			t.Fatal("close is not idempotent")
		}
		if _, err := client.DailySleep(context.Background(), "2026-12-01"); err != ErrClosed {
			t.Fatal("closed client accepted a cache read")
		}
		files, _ := os.ReadDir(dir)
		if requests.Load() != 1 || len(files) != 1 || client.apiKey != "" || client.accessToken != "" {
			t.Fatal("close deleted persisted data, retained credentials, or made an upstream request")
		}
	})
}

func TestCachePolicyBoundaries(t *testing.T) {
	t.Parallel()
	policy, err := (CachePolicy{}).withDefaults()
	if err != nil || policy.RecentTTL != 15*time.Minute || policy.HistoryTTL != 30*24*time.Hour || policy.MissingTTL != 5*time.Minute {
		t.Fatal("unexpected default freshness policy")
	}
	fetched := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name    string
		end     string
		missing bool
		elapsed time.Duration
		fresh   bool
	}{
		{"recent before expiry", "2026-12-01", false, 15*time.Minute - 1, true},
		{"recent expired", "2026-12-01", false, 15 * time.Minute, false},
		{"recent cutoff", "2026-11-24", false, 15 * time.Minute, false},
		{"history before expiry", "2026-11-23", false, 30*24*time.Hour - 1, true},
		{"history expired", "2026-11-23", false, 30 * 24 * time.Hour, false},
		{"history missing", "2020-01-01", true, 5 * time.Minute, false},
		{"recent cannot become fresh again", "2026-12-01", false, 8 * 24 * time.Hour, false},
		{"clock moved backwards", "2020-01-01", false, -time.Second, false},
		{"future uses short TTL", "2026-12-10", false, 15 * time.Minute, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			entry := cacheEntry{FetchedAt: fetched, Missing: test.missing}
			req := cacheRequest{"daily-summary", test.end, test.end}
			if policy.fresh(entry, req, fetched.Add(test.elapsed)) != test.fresh {
				t.Fatal("incorrect freshness decision")
			}
		})
	}
	for _, policy := range []CachePolicy{{RecentTTL: -1}, {HistoryTTL: -1}, {MissingTTL: -1}} {
		if _, err := NewClient(Config{APIKey: testAPIKey, CachePolicy: policy}); err != ErrInvalidConfig {
			t.Fatal("negative cache policy accepted")
		}
	}
}
