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

// Extends the real-client STDIO/HTTP sessions; the second call must use cache.
func exerciseYearlyActivityComparison(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for range 2 {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_yearly_activity", Arguments: map[string]any{"baseline_date": "2027-01-01", "date": "2027-12-31"}})
		if err != nil || result.IsError {
			t.Fatalf("yearly comparison failed: %+v %v", result, err)
		}
		body, _ := json.Marshal(result.StructuredContent)
		var out analysis.YearlyActivityComparison
		if json.Unmarshal(body, &out) != nil || out.Baseline.CalendarDays != 365 || out.Current.SourceDays != 335 || *out.Current.Steps.Total != 1326547 || *out.Changes.Steps.Total.Absolute != 0 || *out.Changes.Steps.Total.Percent != 0 {
			t.Fatal("wrong yearly result", string(body))
		}
		complete, _ := json.Marshal(result)
		for _, excluded := range []string{"private", "latitude", "gps", "synthetic-key", "userProfile"} {
			if strings.Contains(string(complete), excluded) {
				t.Fatal("yearly response leaked data")
			}
		}
	}
}

func TestYearlyComparisonArchivesAndDailyFallback(t *testing.T) {
	archived := make(map[string]*garmin.DailySummary)
	dates, _ := analysis.YearDates("2023-01-01")
	for _, date := range dates {
		archived[date] = nil
	}
	archived["2023-12-31"] = &garmin.DailySummary{CalendarDate: "2023-12-31", TotalSteps: testPointer(int64(0)), TotalKilocalories: testPointer(0.0)}
	reader := &archivedActivityReader{archived: archived, live: map[string]*garmin.DailySummary{"2024-02-29": {CalendarDate: "2024-02-29", TotalSteps: testPointer(int64(200)), TotalKilocalories: testPointer(21.0)}}}
	session := comparisonSession(t, reader)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_yearly_activity", Arguments: map[string]any{"baseline_date": "2023-12-31", "date": "2024-02-29"}})
	if err != nil || result.IsError {
		t.Fatalf("mixed yearly comparison failed: %+v %v", result, err)
	}
	body, _ := json.Marshal(result.StructuredContent)
	var out analysis.YearlyActivityComparison
	if json.Unmarshal(body, &out) != nil || out.Baseline.SourceDays != 1 || out.Current.SourceDays != 1 || *out.Changes.Steps.Total.Absolute != 200 || out.Changes.Steps.Total.Percent != nil || !out.Changes.Steps.MeasuredDaysEqual || *out.Changes.TotalKilocalories.Total.Absolute != 21 {
		t.Fatal("mixed source coverage lost", string(body))
	}
	leapDates, _ := analysis.YearDates("2024-02-29")
	if !reflect.DeepEqual(reader.reads, leapDates) || reader.scans != 2 {
		t.Fatal("unexpected fallback reads")
	}
	reader.reads = nil
	reader.scans = 0
	_, same, err := compareYearlyActivity(context.Background(), reader, YearlyComparisonInput{BaselineDate: "2023-01-01", Date: "2023-12-31"})
	if err != nil || reader.scans != 1 || len(reader.reads) != 0 || *same.Changes.Steps.Total.Absolute != 0 {
		t.Fatal("same archived year read twice", err)
	}
}

func TestYearlyComparisonInputErrorsAndCancellation(t *testing.T) {
	reader := &archivedActivityReader{}
	session := comparisonSession(t, reader)
	for _, args := range []map[string]any{{}, {"baseline_date": "2023-01-01"}, {"baseline_date": "2023-02-29", "date": "2024-01-01"}, {"baseline_date": "2023-01-01", "date": "10000-01-01"}, {"baseline_date": "2023-01-01", "date": nil}, {"baseline_date": "2023-01-01", "date": 42}, {"baseline_date": "2023-01-01", "date": "2024-01-01", "extra": true}} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_yearly_activity", Arguments: args})
		if err == nil && !result.IsError || reader.scans != 0 || len(reader.reads) != 0 {
			t.Fatal("invalid input reached source", args)
		}
	}
	for _, tc := range []struct {
		err     error
		message string
	}{{&garmin.HTTPError{StatusCode: 429}, "rate limit"}, {&garmin.HTTPError{StatusCode: 403}, "authorization failed"}, {garmin.ErrCacheIO, "cache unavailable"}, {context.DeadlineExceeded, "timed out"}, {context.Canceled, "canceled"}, {errors.New("private-value synthetic-key https://secret.example"), "data unavailable"}} {
		for _, date := range []string{"2023-01-01", "2024-12-31"} {
			r := &comparisonReader{errors: map[string]error{date: tc.err}}
			result, err := comparisonSession(t, r).CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_yearly_activity", Arguments: map[string]any{"baseline_date": "2023-01-01", "date": "2024-02-29"}})
			if err != nil || !result.IsError || result.StructuredContent != nil || r.calls[len(r.calls)-1] != date {
				t.Fatal("failure returned partial data", err)
			}
			body, _ := json.Marshal(result)
			if !strings.Contains(string(body), tc.message) || strings.Contains(string(body), "private-value") || strings.Contains(string(body), "synthetic-key") || strings.Contains(string(body), "secret.example") {
				t.Fatal("incorrect public error", string(body))
			}
		}
	}
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		r := &comparisonReader{afterRead: cancel}
		if before {
			cancel()
		}
		_, out, err := compareYearlyActivity(ctx, r, YearlyComparisonInput{BaselineDate: "2023-01-01", Date: "2024-02-29"})
		cancel()
		want := 1
		if before {
			want = 0
		}
		if err == nil || len(r.calls) != want || len(out.Baseline.Days) != 0 {
			t.Fatal("cancellation ignored")
		}
	}
	r := &comparisonReader{data: map[string]*garmin.DailySummary{"2023-01-01": {CalendarDate: "2023-01-01", TotalSteps: testPointer(int64(math.MaxInt64))}, "2023-01-02": {CalendarDate: "2023-01-02", TotalSteps: testPointer(int64(1))}}}
	if _, _, err := compareYearlyActivity(context.Background(), r, YearlyComparisonInput{BaselineDate: "2023-01-01", Date: "2024-02-29"}); err == nil || len(r.calls) != 365 {
		t.Fatal("overflow triggered second-year reads")
	}
	archiveError := &archivedActivityReader{err: errors.New("private-value")}
	if _, _, err := compareYearlyActivity(context.Background(), archiveError, YearlyComparisonInput{BaselineDate: "2023-01-01", Date: "2024-02-29"}); err == nil || strings.Contains(err.Error(), "private-value") || len(archiveError.reads) != 0 {
		t.Fatal("archive error not sanitized")
	}
}

func TestYearlyComparisonPersistedArchivesOffline(t *testing.T) {
	fixtureClient(t) // Existing synthetic transport; no real Garmin traffic.
	cfg := garmin.Config{APIKey: "synthetic-key", CacheDir: t.TempDir(), MinInterval: time.Nanosecond, CachePolicy: garmin.CachePolicy{RecentTTL: time.Nanosecond, HistoryTTL: time.Nanosecond, MissingTTL: time.Nanosecond}}
	importer, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer importer.Close()
	query := garmin.SummaryImportQuery{StartDate: "2023-01-01", EndDate: "2024-12-31", MaxBatches: 20}
	for {
		state, err := importer.ImportDailySummaryHistory(context.Background(), query)
		if err != nil {
			t.Fatal(err)
		}
		if state.Complete {
			break
		}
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
	result, err := comparisonSession(t, restarted).CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_yearly_activity", Arguments: map[string]any{"baseline_date": "2023-12-31", "date": "2024-02-29"}})
	if err != nil || result.IsError {
		t.Fatalf("offline yearly comparison failed: %+v %v", result, err)
	}
	body, _ := json.Marshal(result.StructuredContent)
	var out analysis.YearlyActivityComparison
	if json.Unmarshal(body, &out) != nil || out.Baseline.SourceDays != 365 || out.Current.SourceDays != 366 || *out.Changes.Steps.Total.Absolute != 4321 || *out.Changes.Steps.DailyAverage.Absolute != 0 || blocked.calls.Load() != 0 {
		t.Fatal("offline yearly archives not used", string(body))
	}
}
