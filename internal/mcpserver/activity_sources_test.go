package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type archivedActivityReader struct {
	HealthReader
	archived map[string]*garmin.DailySummary
	live     map[string]*garmin.DailySummary
	reads    []string
	scans    int
	err      error
}

func (r *archivedActivityReader) ArchivedDailySummaries(context.Context, string, string) (map[string]*garmin.DailySummary, error) {
	r.scans++
	return r.archived, r.err
}
func (r *archivedActivityReader) DailySummary(_ context.Context, date string) (*garmin.DailySummary, error) {
	r.reads = append(r.reads, date)
	if v, ok := r.live[date]; ok {
		return v, nil
	}
	return nil, garmin.ErrNoData
}

func TestActivityArchiveAllExistingTools(t *testing.T) {
	ctx := context.Background()
	dates, _ := analysis.MonthDates("2024-02-29")
	archived := make(map[string]*garmin.DailySummary)
	for _, date := range dates {
		archived[date] = nil
	}
	archived["2024-02-28"] = &garmin.DailySummary{CalendarDate: "2024-02-28", TotalSteps: testPointer(int64(0)), TotalKilocalories: testPointer(0.0)}
	archived["2024-02-29"] = &garmin.DailySummary{CalendarDate: "2024-02-29", TotalSteps: testPointer(int64(100)), ActiveKilocalories: testPointer(12.5)}
	reader := &archivedActivityReader{archived: archived}
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server, err := New(reader).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "archive-test", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	call := func(name string, args map[string]any) []byte {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError {
			t.Fatalf("%s: %+v %v", name, result, err)
		}
		body, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	var daily analysis.DailyActivity
	if err := json.Unmarshal(call("analyze_daily_activity", map[string]any{"date": "2024-02-28"}), &daily); err != nil || !daily.SourceAvailable || daily.Steps == nil || *daily.Steps != 0 {
		t.Fatal("archived zero lost", err)
	}
	if err := json.Unmarshal(call("analyze_daily_activity", map[string]any{"date": "2024-02-27"}), &daily); err != nil || daily.SourceAvailable || daily.Steps != nil {
		t.Fatal("archived absence lost", err)
	}
	var comparison analysis.DailyActivityComparison
	if err := json.Unmarshal(call("compare_daily_activity", map[string]any{"baseline_date": "2024-02-28", "date": "2024-02-29"}), &comparison); err != nil || *comparison.Current.Steps != 100 {
		t.Fatal("comparison missed archive", err)
	}
	var month analysis.MonthlyActivity
	if err := json.Unmarshal(call("analyze_monthly_activity", map[string]any{"date": "2024-02-29"}), &month); err != nil || month.SourceDays != 2 || month.Steps.MeasuredDays != 2 || *month.Steps.Total != 100 || *month.Steps.DailyAverage != 50 {
		t.Fatal("monthly coverage lost", err)
	}
	if len(reader.reads) != 0 {
		t.Fatal("covered dates fetched", reader.reads)
	}
	// March dates are outside archive coverage; only those dates may be fetched.
	reader.live = map[string]*garmin.DailySummary{"2024-03-01": {CalendarDate: "2024-03-01", TotalSteps: testPointer(int64(20))}}
	var week analysis.WeeklyActivity
	if err := json.Unmarshal(call("analyze_weekly_activity", map[string]any{"date": "2024-02-29"}), &week); err != nil || week.SourceDays != 3 || *week.Steps.Total != 120 {
		t.Fatal("mixed archive/live week incorrect", err)
	}
	want := []string{"2024-03-01", "2024-03-02", "2024-03-03"}
	if !reflect.DeepEqual(reader.reads, want) {
		t.Fatal("unexpected fallback", reader.reads)
	}
	reader.reads = nil
	call("compare_weekly_activity", map[string]any{"baseline_date": "2024-02-26", "date": "2024-03-03"})
	if !reflect.DeepEqual(reader.reads, want) {
		t.Fatal("same-week comparison duplicated reads", reader.reads)
	}
}

func TestActivityArchiveFailureAndInvalidDataStopBeforeFallback(t *testing.T) {
	for _, tc := range []struct {
		data map[string]*garmin.DailySummary
		err  error
	}{
		{nil, errors.New("private synthetic credential")},
		{map[string]*garmin.DailySummary{"2024-02-01": {CalendarDate: "2024-02-02"}}, nil},
		{map[string]*garmin.DailySummary{"2024-02-01": {CalendarDate: "2024-02-01", TotalSteps: testPointer(int64(-1))}}, nil},
	} {
		reader := &archivedActivityReader{archived: tc.data, err: tc.err}
		_, _, err := analyzeMonthlyActivity(context.Background(), reader, DateInput{Date: "2024-02-01"})
		if err == nil || strings.Contains(err.Error(), "private") || len(reader.reads) != 0 {
			t.Fatal("unsafe fallback/error", err, reader.reads)
		}
	}
	reader := &archivedActivityReader{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readActivitySummaries(ctx, reader, []string{"2024-02-01"}); !errors.Is(err, context.Canceled) || reader.scans != 0 {
		t.Fatal("canceled request reached archive")
	}
}

// Real import -> restart with expired read cache -> MCP analysis, with network
// explicitly disabled. This verifies the optional capability is wired to Client.
func TestActivityArchiveRealClientOffline(t *testing.T) {
	fixtureClient(t) // Installs the existing synthetic Garmin transport.
	dir := t.TempDir()
	cfg := garmin.Config{APIKey: "synthetic-key", CacheDir: dir, MinInterval: time.Nanosecond, CachePolicy: garmin.CachePolicy{RecentTTL: time.Nanosecond, HistoryTTL: time.Nanosecond, MissingTTL: time.Nanosecond}}
	importer, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	state, err := importer.ImportDailySummaryHistory(context.Background(), garmin.SummaryImportQuery{StartDate: "2026-10-05", EndDate: "2026-10-11", MaxBatches: 20})
	if err != nil || !state.Complete || len(state.Data) != 0 {
		t.Fatal("synthetic absence import failed", err)
	}
	if err := importer.Close(); err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultTransport
	blocked := &archiveBlockedTransport{}
	http.DefaultTransport = blocked
	defer func() { http.DefaultTransport = previous }()
	client, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server, err := New(client).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "offline-archive-test", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_weekly_activity", Arguments: map[string]any{"date": "2026-10-07"}})
	if err != nil || result.IsError {
		t.Fatalf("offline analysis failed: %+v %v", result, err)
	}
	body, _ := json.Marshal(result.StructuredContent)
	var week analysis.WeeklyActivity
	if json.Unmarshal(body, &week) != nil || week.SourceDays != 0 || week.Steps.Total != nil || len(week.Days) != 7 {
		t.Fatal("offline missing history became zero", string(body))
	}
	if blocked.calls.Load() != 0 {
		t.Fatal("analysis attempted network despite archived absences")
	}
}

type archiveBlockedTransport struct{ calls atomic.Int32 }

func (t *archiveBlockedTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls.Add(1)
	return nil, errors.New("synthetic network disabled")
}
