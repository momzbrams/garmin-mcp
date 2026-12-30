package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func exerciseSleepAnalysis(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for range 2 {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_sleep_period", Arguments: map[string]any{"start_date": "2026-12-01", "end_date": "2026-12-31"}})
		if err != nil || result.IsError {
			t.Fatal("sleep analysis failed", result, err)
		}
		body, _ := json.Marshal(result.StructuredContent)
		var out analysis.SleepPeriod
		if json.Unmarshal(body, &out) != nil || out.CalendarDays != 31 || out.SourceDays != 2 || out.Durations["sleep"].MeasuredDays != 1 || *out.Durations["sleep"].Total != 0 || *out.Durations["deep"].Total != 3600 || out.Measurements["heart_rate"].DailyAverage != nil {
			t.Fatal("wrong sleep report", string(body))
		}
		result, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_sleep_periods", Arguments: map[string]any{"baseline_start_date": "2026-12-01", "baseline_end_date": "2026-12-31", "start_date": "2026-12-01", "end_date": "2026-12-31"}})
		if err != nil || result.IsError {
			t.Fatal("sleep comparison failed", result, err)
		}
		body, _ = json.Marshal(result.StructuredContent)
		var comparison analysis.SleepComparison
		if json.Unmarshal(body, &comparison) != nil || *comparison.Changes.Durations["sleep"].Total.Absolute != 0 || comparison.Changes.Durations["sleep"].Total.Percent != nil || *comparison.Changes.Durations["deep"].Total.Percent != 0 {
			t.Fatal("wrong sleep changes", string(body))
		}
		complete, _ := json.Marshal(result)
		for _, excluded := range []string{"private", "gps", "latitude", "synthetic-key", "userProfile"} {
			if strings.Contains(string(complete), excluded) {
				t.Fatal("sleep report leaked data")
			}
		}
	}
}

type sleepAnalysisReader struct {
	HealthReader
	archived   map[string]*garmin.Sleep
	archiveErr error
	scans      int
	reads      [][2]string
	fetch      func(context.Context, string, string) ([]garmin.Sleep, error)
}

func (r *sleepAnalysisReader) ArchivedSleepSummaries(context.Context, string, string) (map[string]*garmin.Sleep, error) {
	r.scans++
	return r.archived, r.archiveErr
}
func (r *sleepAnalysisReader) SleepSummaries(ctx context.Context, start, end string) ([]garmin.Sleep, error) {
	r.reads = append(r.reads, [2]string{start, end})
	if r.fetch != nil {
		return r.fetch(ctx, start, end)
	}
	return nil, nil
}

func TestSleepAnalysisMixedArchiveAndOverlap(t *testing.T) {
	r := &sleepAnalysisReader{archived: map[string]*garmin.Sleep{
		"2024-02-28": {CalendarDate: "2024-02-28", SleepTimeSeconds: testPointer(int64(0))}, "2024-02-29": nil,
	}, fetch: func(_ context.Context, start, end string) ([]garmin.Sleep, error) {
		return []garmin.Sleep{{CalendarDate: start, SleepTimeSeconds: testPointer(int64(28800)), AverageHeartRate: testPointer(55.5)}}, nil
	}}
	input := SleepComparisonInput{BaselineStartDate: "2024-02-28", BaselineEndDate: "2024-03-01", StartDate: "2024-02-29", EndDate: "2024-03-02"}
	_, out, err := compareSleepSources(context.Background(), r, input)
	if err != nil || out.Baseline.SourceDays != 2 || out.Current.SourceDays != 2 || *out.Changes.Durations["sleep"].Total.Absolute != 28800 || out.Changes.Durations["sleep"].MeasuredDaysEqual != true {
		t.Fatal("mixed coverage incorrect", out, err)
	}
	if !reflect.DeepEqual(r.reads, [][2]string{{"2024-03-01", "2024-03-01"}, {"2024-03-02", "2024-03-02"}}) {
		t.Fatal("overlapping/archived dates fetched again", r.reads)
	}
	// A wholly uncovered leap year uses twelve existing range reads, not 366 daily calls.
	r = &sleepAnalysisReader{}
	dates, _ := analysis.PeriodDates("2024-01-01", "2024-12-31")
	sources, err := readSleepSources(context.Background(), r, dates, make(map[string]*garmin.Sleep))
	if err != nil || len(r.reads) != 12 || len(sources) != 366 {
		t.Fatal("year windows incorrect", len(r.reads), err)
	}
	for i, bounds := range r.reads {
		from := i * 31
		end := min(from+30, 365)
		if bounds != [2]string{dates[from], dates[end]} {
			t.Fatal("window gap or overlap", bounds)
		}
	}
}

func TestSleepAnalysisInvalidInputsAndResponses(t *testing.T) {
	r := &sleepAnalysisReader{}
	session := comparisonSession(t, r)
	for _, args := range []map[string]any{{}, {"start_date": "2023-02-29", "end_date": "2023-03-01"}, {"start_date": "2024-01-01", "end_date": "2025-01-01"}, {"start_date": "2024-03-01", "end_date": "2024-02-29"}, {"start_date": 42, "end_date": "2024-02-29"}, {"start_date": "2024-02-29", "end_date": "2024-02-29", "extra": true}} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_sleep_period", Arguments: args})
		if err == nil && !result.IsError || r.scans != 0 || len(r.reads) != 0 {
			t.Fatal("invalid input reached sources", args)
		}
	}
	for _, args := range []map[string]any{
		{"baseline_start_date": "2024-02-29", "baseline_end_date": "2024-02-29", "start_date": "2023-02-29", "end_date": "2023-03-01"},
		{"baseline_start_date": "2024-01-01", "baseline_end_date": "2025-01-01", "start_date": "2024-02-29", "end_date": "2024-02-29"},
	} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_sleep_periods", Arguments: args})
		if err == nil && !result.IsError || r.scans != 0 {
			t.Fatal("invalid comparison read baseline")
		}
	}
	for _, data := range [][]garmin.Sleep{
		{{CalendarDate: "2024-02-28"}}, {{}}, {{CalendarDate: "2024-02-29"}, {CalendarDate: "2024-02-29"}}, {{CalendarDate: "2024-02-29", SleepTimeSeconds: testPointer(int64(-1))}}, {{CalendarDate: "2024-02-29", AverageSpO2Value: testPointer(101.0)}},
	} {
		r := &sleepAnalysisReader{fetch: func(context.Context, string, string) ([]garmin.Sleep, error) { return data, nil }}
		dates, _ := analysis.PeriodDates("2024-02-29", "2024-02-29")
		if _, err := readSleepSources(context.Background(), r, dates, make(map[string]*garmin.Sleep)); err == nil {
			t.Fatal("invalid response accepted", data)
		}
	}
}

func TestSleepAnalysisErrorsAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		err     error
		message string
	}{{&garmin.HTTPError{StatusCode: 429}, "rate limit"}, {&garmin.HTTPError{StatusCode: 403}, "authorization failed"}, {garmin.ErrCacheIO, "cache unavailable"}, {context.Canceled, "canceled"}, {context.DeadlineExceeded, "timed out"}, {errors.New("private-value synthetic-key https://secret.example"), "data unavailable"}} {
		for _, archiveFailure := range []bool{false, true} {
			r := &sleepAnalysisReader{fetch: func(context.Context, string, string) ([]garmin.Sleep, error) { return nil, tc.err }}
			if archiveFailure {
				r.archiveErr = tc.err
			}
			result, err := comparisonSession(t, r).CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_sleep_period", Arguments: map[string]any{"start_date": "2024-02-29", "end_date": "2024-02-29"}})
			if err != nil || !result.IsError || result.StructuredContent != nil || archiveFailure && len(r.reads) != 0 {
				t.Fatal("failure returned partial data", err)
			}
			body, _ := json.Marshal(result)
			if !strings.Contains(string(body), tc.message) || strings.Contains(string(body), "private-value") || strings.Contains(string(body), "synthetic-key") || strings.Contains(string(body), "secret.example") {
				t.Fatal("unsanitized error", string(body))
			}
		}
	}
	dates, _ := analysis.PeriodDates("2024-01-01", "2024-12-31")
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		r := &sleepAnalysisReader{fetch: func(context.Context, string, string) ([]garmin.Sleep, error) { cancel(); return nil, nil }}
		if before {
			cancel()
		}
		data, err := readSleepSources(ctx, r, dates, make(map[string]*garmin.Sleep))
		cancel()
		want := 1
		if before {
			want = 0
		}
		if err == nil || data != nil || len(r.reads) != want {
			t.Fatal("cancellation ignored")
		}
	}
	r := &sleepAnalysisReader{archived: map[string]*garmin.Sleep{"2024-02-28": {CalendarDate: "2024-02-28", SleepTimeSeconds: testPointer(int64(math.MaxInt64))}, "2024-02-29": {CalendarDate: "2024-02-29", SleepTimeSeconds: testPointer(int64(1))}}}
	if _, out, err := compareSleepSources(context.Background(), r, SleepComparisonInput{BaselineStartDate: "2024-02-28", BaselineEndDate: "2024-02-29", StartDate: "2024-03-01", EndDate: "2024-03-02"}); err == nil || len(r.reads) != 0 || len(out.Baseline.SourceDates) != 0 {
		t.Fatal("baseline overflow fetched current period")
	}
	r = &sleepAnalysisReader{fetch: func(context.Context, string, string) ([]garmin.Sleep, error) { return nil, garmin.ErrNoData }}
	data, err := readSleepSources(context.Background(), r, dates[:1], make(map[string]*garmin.Sleep))
	if err != nil || len(data) != 1 || data[0] != nil {
		t.Fatal("missing range did not remain absent")
	}
}

func TestSleepAnalysisCacheAndOfflineArchive(t *testing.T) {
	fixture, reads := fixtureClient(t)
	session := comparisonSession(t, fixture)
	for range 2 {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_sleep_period", Arguments: map[string]any{"start_date": "2024-02-01", "end_date": "2024-03-02"}})
		if err != nil || result.IsError {
			t.Fatal("cached analysis failed", err)
		}
	}
	if reads.Load() != 1 {
		t.Fatal("analysis did not reuse exact window cache", reads.Load())
	}
	cfg := garmin.Config{APIKey: "synthetic-key", CacheDir: t.TempDir(), MinInterval: time.Nanosecond, CachePolicy: garmin.CachePolicy{RecentTTL: time.Nanosecond, HistoryTTL: time.Nanosecond, MissingTTL: time.Nanosecond}}
	importer, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer importer.Close()
	state, err := importer.ImportSleepHistory(context.Background(), garmin.SleepImportQuery{StartDate: "2024-02-01", EndDate: "2024-03-02", MaxBatches: 1})
	if err != nil || !state.Complete {
		t.Fatal("synthetic import failed", err)
	}
	if err := importer.Close(); err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultTransport
	blocked := &archiveBlockedTransport{}
	http.DefaultTransport = blocked
	defer func() { http.DefaultTransport = previous }()
	restarted, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	offline := comparisonSession(t, restarted)
	for _, name := range []string{"analyze_sleep_period", "compare_sleep_periods"} {
		args := map[string]any{"start_date": "2024-02-01", "end_date": "2024-03-02"}
		if name == "compare_sleep_periods" {
			args["baseline_start_date"] = "2024-02-01"
			args["baseline_end_date"] = "2024-03-02"
		}
		result, err := offline.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError {
			t.Fatal("offline sleep failed", name, result, err)
		}
		body, _ := json.Marshal(result.StructuredContent)
		if name == "analyze_sleep_period" {
			var out analysis.SleepPeriod
			if json.Unmarshal(body, &out) != nil || out.SourceDays != 2 || out.CalendarDays != 31 || *out.Durations["sleep"].Total != 0 || *out.Durations["deep"].Total != 3600 {
				t.Fatal("archive sleep data incorrect", string(body))
			}
		}
		for _, secret := range []string{"private", "latitude", "synthetic-key", "gps"} {
			if strings.Contains(string(body), secret) {
				t.Fatal("archive leaked excluded fields")
			}
		}
	}
	if blocked.calls.Load() != 0 {
		t.Fatal("archive analysis attempted network")
	}
}
