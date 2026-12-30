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

// Runs after yearly comparison in the existing real-client STDIO/HTTP sessions.
// Both anchors must reuse its daily cache entries, including absent dates.
func exerciseYearlyActivityAnalysis(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, anchor := range []string{"2027-01-01", "2027-12-31"} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_yearly_activity", Arguments: map[string]any{"date": anchor}})
		if err != nil || result.IsError {
			t.Fatalf("yearly analysis failed: %+v %v", result, err)
		}
		body, _ := json.Marshal(result.StructuredContent)
		var out analysis.YearlyActivity
		if json.Unmarshal(body, &out) != nil || out.StartDate != "2027-01-01" || out.EndDate != "2027-12-31" || out.CalendarDays != 365 || out.SourceDays != 335 || out.Steps.MeasuredDays != 335 || *out.Steps.Total != 1326547 || len(out.Days) != 365 {
			t.Fatal("wrong annual coverage", string(body))
		}
		complete, _ := json.Marshal(result)
		for _, excluded := range []string{"private", "gps", "latitude", "synthetic-key", "userProfile"} {
			if strings.Contains(string(complete), excluded) {
				t.Fatal("yearly analysis leaked data")
			}
		}
	}
}

func TestYearlyAnalysisArchiveAndDailyCoverage(t *testing.T) {
	archived := make(map[string]*garmin.DailySummary)
	dates, _ := analysis.YearDates("2024-02-29")
	for _, date := range dates {
		archived[date] = nil
	}
	archived["2024-01-01"] = &garmin.DailySummary{CalendarDate: "2024-01-01", TotalSteps: testPointer(int64(0)), TotalKilocalories: testPointer(0.0)}
	archived["2024-02-28"] = &garmin.DailySummary{CalendarDate: "2024-02-28"}
	delete(archived, "2024-02-29")
	reader := &archivedActivityReader{archived: archived, live: map[string]*garmin.DailySummary{"2024-02-29": {CalendarDate: "2024-02-29", TotalSteps: testPointer(int64(100)), TotalKilocalories: testPointer(20.5), ActiveKilocalories: testPointer(5.125)}}}
	session := comparisonSession(t, reader)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_yearly_activity", Arguments: map[string]any{"date": "2024-02-29"}})
	if err != nil || result.IsError {
		t.Fatal("mixed source analysis failed", result, err)
	}
	body, _ := json.Marshal(result.StructuredContent)
	var out analysis.YearlyActivity
	if json.Unmarshal(body, &out) != nil || out.CalendarDays != 366 || out.SourceDays != 3 || out.Steps.MeasuredDays != 2 || *out.Steps.Total != 100 || *out.Steps.DailyAverage != 50 || out.ActiveKilocalories.MeasuredDays != 1 || *out.ActiveKilocalories.DailyAverage != 5.125 || out.BasalKilocalories.Total != nil || out.Days[60].SourceAvailable {
		t.Fatal("missing/zero/per-metric coverage lost", string(body))
	}
	if reader.scans != 1 || !reflect.DeepEqual(reader.reads, []string{"2024-02-29"}) {
		t.Fatal("unexpected daily fallback", reader.reads, reader.scans)
	}
	for _, tc := range []struct {
		anchor string
		days   int
	}{{"1900-12-31", 365}, {"2000-02-29", 366}, {"0000-02-29", 366}, {"9999-12-31", 365}} {
		r := &comparisonReader{}
		_, out, err := analyzeYearlyActivity(context.Background(), r, DateInput{Date: tc.anchor})
		dates, _ := analysis.YearDates(tc.anchor)
		if err != nil || out.CalendarDays != tc.days || out.SourceDays != 0 || out.Steps.Total != nil || !reflect.DeepEqual(r.calls, dates) {
			t.Fatal("empty year traversal failed", tc, err)
		}
	}
}

func TestYearlyAnalysisInvalidInputAndErrors(t *testing.T) {
	r := &archivedActivityReader{}
	session := comparisonSession(t, r)
	for _, args := range []map[string]any{{}, {"date": "2023-02-29"}, {"date": "10000-01-01"}, {"date": "2024-01-01T00:00:00Z"}, {"date": nil}, {"date": 42}, {"date": "2024-02-29", "extra": true}} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_yearly_activity", Arguments: args})
		if err == nil && !result.IsError || r.scans != 0 || len(r.reads) != 0 {
			t.Fatal("invalid argument reached source", args)
		}
	}
	dates, _ := analysis.YearDates("2024-02-29")
	for _, tc := range []struct {
		err     error
		message string
	}{{&garmin.HTTPError{StatusCode: 429}, "rate limit"}, {&garmin.HTTPError{StatusCode: 403}, "authorization failed"}, {garmin.ErrCacheIO, "cache unavailable"}, {context.Canceled, "canceled"}, {context.DeadlineExceeded, "timed out"}, {errors.New("private-value synthetic-key https://secret.example"), "data unavailable"}} {
		for _, index := range []int{0, 59, 365} {
			r := &comparisonReader{errors: map[string]error{dates[index]: tc.err}}
			result, err := comparisonSession(t, r).CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_yearly_activity", Arguments: map[string]any{"date": "2024-02-29"}})
			if err != nil || !result.IsError || result.StructuredContent != nil || !reflect.DeepEqual(r.calls, dates[:index+1]) {
				t.Fatal("failed analysis returned partial data or continued", err)
			}
			body, _ := json.Marshal(result)
			if !strings.Contains(string(body), tc.message) || strings.Contains(string(body), "private-value") || strings.Contains(string(body), "synthetic-key") || strings.Contains(string(body), "secret.example") {
				t.Fatal("error not sanitized", string(body))
			}
		}
	}
	archiveError := &archivedActivityReader{err: garmin.ErrCacheIO}
	if _, out, err := analyzeYearlyActivity(context.Background(), archiveError, DateInput{Date: "2024-02-29"}); err == nil || len(archiveError.reads) != 0 || len(out.Days) != 0 {
		t.Fatal("archive failure triggered daily reads")
	}
}

func TestYearlyAnalysisCancellationAndInvalidSource(t *testing.T) {
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		r := &comparisonReader{afterRead: cancel}
		if before {
			cancel()
		}
		_, out, err := analyzeYearlyActivity(ctx, r, DateInput{Date: "2024-02-29"})
		cancel()
		want := 1
		if before {
			want = 0
		}
		if err == nil || len(r.calls) != want || len(out.Days) != 0 {
			t.Fatal("cancellation ignored")
		}
	}
	for _, item := range []*garmin.DailySummary{{CalendarDate: "2024-01-02"}, {CalendarDate: "2024-01-01", TotalSteps: testPointer(int64(-1))}} {
		r := &comparisonReader{data: map[string]*garmin.DailySummary{"2024-01-01": item}}
		if _, out, err := analyzeYearlyActivity(context.Background(), r, DateInput{Date: "2024-02-29"}); err == nil || len(r.calls) != 1 || len(out.Days) != 0 {
			t.Fatal("invalid source accepted")
		}
	}
	r := &comparisonReader{data: map[string]*garmin.DailySummary{"2024-01-01": {CalendarDate: "2024-01-01", TotalSteps: testPointer(int64(math.MaxInt64))}, "2024-01-02": {CalendarDate: "2024-01-02", TotalSteps: testPointer(int64(1))}}}
	if _, out, err := analyzeYearlyActivity(context.Background(), r, DateInput{Date: "2024-02-29"}); err == nil || len(out.Days) != 0 {
		t.Fatal("overflow returned partial aggregate")
	}
}

func TestYearlyAnalysisPersistedArchiveOffline(t *testing.T) {
	fixtureClient(t) // Reuse existing synthetic Garmin transport.
	cfg := garmin.Config{APIKey: "synthetic-key", CacheDir: t.TempDir(), MinInterval: time.Nanosecond, CachePolicy: garmin.CachePolicy{RecentTTL: time.Nanosecond, HistoryTTL: time.Nanosecond, MissingTTL: time.Nanosecond}}
	importer, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer importer.Close()
	query := garmin.SummaryImportQuery{StartDate: "2024-01-01", EndDate: "2024-12-31", MaxBatches: 20}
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
	result, err := comparisonSession(t, restarted).CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_yearly_activity", Arguments: map[string]any{"date": "2024-02-29"}})
	if err != nil || result.IsError {
		t.Fatal("offline analysis failed", result, err)
	}
	body, _ := json.Marshal(result.StructuredContent)
	var out analysis.YearlyActivity
	if json.Unmarshal(body, &out) != nil || out.SourceDays != 366 || out.Steps.MeasuredDays != 366 || *out.Steps.Total != 1581486 || *out.Steps.DailyAverage != 4321 || blocked.calls.Load() != 0 {
		t.Fatal("persisted archive not used", string(body))
	}
}
