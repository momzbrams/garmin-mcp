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

// Runs over the existing real-client STDIO, HTTP and OAuth synthetic sessions.
// These months were already fetched by monthly analysis; no additional reads.
func exerciseMonthlyActivityComparison(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, tc := range []struct {
		baseline, date        string
		daysBefore, daysAfter int
		delta                 *int64
		percent, average      *float64
	}{
		{"2027-02-14", "2027-01-31", 28, 31, testPointer(int64(133951)), nil, testPointer(4321.0)},
		{"2027-01-15", "2027-02-28", 31, 28, testPointer(int64(-133951)), testPointer(-100.0), testPointer(-4321.0)},
		{"2028-02-29", "2027-01-01", 29, 31, testPointer(int64(132951)), testPointer(13295.1), testPointer(3821.0)},
		{"2027-06-15", "2028-02-29", 30, 29, nil, nil, nil},
		{"2028-02-01", "2028-02-29", 29, 29, testPointer(int64(0)), testPointer(0.0), testPointer(0.0)},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_monthly_activity", Arguments: map[string]any{"baseline_date": tc.baseline, "date": tc.date}})
		if err != nil || result.IsError {
			t.Fatalf("monthly comparison failed: %+v %v", result, err)
		}
		body, _ := json.Marshal(result.StructuredContent)
		var out analysis.MonthlyActivityComparison
		if json.Unmarshal(body, &out) != nil || out.Baseline.CalendarDays != tc.daysBefore || out.Current.CalendarDays != tc.daysAfter || !reflect.DeepEqual(out.Changes.Steps.Total.Absolute, tc.delta) || !comparisonPercentClose(out.Changes.Steps.Total.Percent, tc.percent) || !comparisonPercentClose(out.Changes.Steps.DailyAverage.Absolute, tc.average) {
			t.Fatalf("wrong monthly comparison: %s", body)
		}
		complete, _ := json.Marshal(result)
		for _, secret := range []string{"private", "latitude", "gps", "synthetic-key", "userProfile"} {
			if strings.Contains(string(complete), secret) {
				t.Fatal("comparison leaked data", string(complete))
			}
		}
	}
}

func TestMonthlyComparisonArchivesAndDailyFallback(t *testing.T) {
	archived := make(map[string]*garmin.DailySummary)
	dates, _ := analysis.MonthDates("2024-02-29")
	for _, date := range dates {
		archived[date] = nil
	}
	archived["2024-02-28"] = &garmin.DailySummary{CalendarDate: "2024-02-28", TotalSteps: testPointer(int64(0)), TotalKilocalories: testPointer(0.0)}
	archived["2024-02-29"] = &garmin.DailySummary{CalendarDate: "2024-02-29", TotalSteps: testPointer(int64(100)), TotalKilocalories: testPointer(10.5)}
	reader := &archivedActivityReader{archived: archived, live: map[string]*garmin.DailySummary{"2024-03-01": {CalendarDate: "2024-03-01", TotalSteps: testPointer(int64(200)), TotalKilocalories: testPointer(21.0)}}}
	session := comparisonSession(t, reader)
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_monthly_activity", Arguments: map[string]any{"baseline_date": "2024-02-29", "date": "2024-03-31"}})
	if err != nil || result.IsError {
		t.Fatalf("mixed comparison failed: %+v %v", result, err)
	}
	body, _ := json.Marshal(result.StructuredContent)
	var out analysis.MonthlyActivityComparison
	if json.Unmarshal(body, &out) != nil || out.Baseline.SourceDays != 2 || out.Current.SourceDays != 1 || *out.Changes.Steps.Total.Absolute != 100 || *out.Changes.Steps.Total.Percent != 100 || *out.Changes.Steps.DailyAverage.Absolute != 150 || out.Changes.Steps.MeasuredDaysEqual || *out.Changes.TotalKilocalories.Total.Absolute != 10.5 {
		t.Fatal("archive/live coverage lost", string(body))
	}
	march, _ := analysis.MonthDates("2024-03-31")
	if !reflect.DeepEqual(reader.reads, march) || reader.scans != 2 {
		t.Fatal("unexpected source reads", reader.reads, reader.scans)
	}
	reader.reads = nil
	reader.scans = 0
	_, same, err := compareMonthlyActivity(context.Background(), reader, MonthlyComparisonInput{BaselineDate: "2024-02-01", Date: "2024-02-29"})
	if err != nil || reader.scans != 1 || len(reader.reads) != 0 || *same.Changes.Steps.Total.Absolute != 0 {
		t.Fatal("same archived month read twice", err)
	}
}

func TestMonthlyComparisonInputAndTraversal(t *testing.T) {
	reader := &comparisonReader{}
	session := comparisonSession(t, reader)
	for _, args := range []map[string]any{
		{}, {"baseline_date": "2024-02-29"}, {"baseline_date": "2024-02-29", "date": "2027-02-29"}, {"baseline_date": "bad", "date": "2024-02-29"}, {"baseline_date": "2024-02-29", "date": 42}, {"baseline_date": "2024-02-29", "date": nil}, {"baseline_date": "2024-02-29", "date": "2024-03-01", "extra": true},
	} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_monthly_activity", Arguments: args})
		if err == nil && !result.IsError || len(reader.calls) != 0 {
			t.Fatal("invalid argument reached source", args)
		}
	}
	for _, tc := range [][2]string{{"2027-02-28", "2024-02-29"}, {"2024-04-30", "2024-01-31"}, {"9999-12-31", "0000-02-29"}, {"2024-02-01", "2024-02-29"}} {
		reader := &comparisonReader{}
		_, out, err := compareMonthlyActivity(context.Background(), reader, MonthlyComparisonInput{BaselineDate: tc[0], Date: tc[1]})
		before, _ := analysis.MonthDates(tc[0])
		after, _ := analysis.MonthDates(tc[1])
		want := append(append([]string{}, before...), after...)
		if before[0] == after[0] {
			want = before
		}
		if err != nil || !reflect.DeepEqual(reader.calls, want) || out.Baseline.CalendarDays != len(before) || out.Current.CalendarDays != len(after) || out.Changes.Steps.Total.Absolute != nil {
			t.Fatal("wrong month traversal", tc, err)
		}
	}
}

func TestMonthlyComparisonErrorsAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		err     error
		message string
	}{
		{&garmin.HTTPError{StatusCode: http.StatusTooManyRequests}, "rate limit"},
		{&garmin.HTTPError{StatusCode: http.StatusForbidden}, "authorization failed"},
		{garmin.ErrCacheIO, "cache unavailable"}, {context.DeadlineExceeded, "timed out"}, {context.Canceled, "canceled"},
		{errors.New("private-value synthetic-key https://secret.example"), "data unavailable"},
	} {
		for _, date := range []string{"2024-02-01", "2024-03-31"} {
			reader := &comparisonReader{errors: map[string]error{date: tc.err}}
			result, err := comparisonSession(t, reader).CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_monthly_activity", Arguments: map[string]any{"baseline_date": "2024-02-29", "date": "2024-03-31"}})
			if err != nil || !result.IsError || result.StructuredContent != nil || reader.calls[len(reader.calls)-1] != date {
				t.Fatal("failed comparison returned partial data", result, err)
			}
			body, _ := json.Marshal(result)
			if !strings.Contains(string(body), tc.message) || strings.Contains(string(body), "private-value") || strings.Contains(string(body), "synthetic-key") || strings.Contains(string(body), "secret.example") {
				t.Fatal("unsanitized error", string(body))
			}
		}
	}
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		reader := &comparisonReader{afterRead: cancel}
		if before {
			cancel()
		}
		_, out, err := compareMonthlyActivity(ctx, reader, MonthlyComparisonInput{BaselineDate: "2024-02-29", Date: "2024-03-31"})
		cancel()
		want := 1
		if before {
			want = 0
		}
		if err == nil || len(reader.calls) != want || len(out.Baseline.Days) != 0 {
			t.Fatal("cancellation ignored", err)
		}
	}
	reader := &comparisonReader{data: map[string]*garmin.DailySummary{"2024-02-01": {CalendarDate: "2024-02-01", TotalSteps: testPointer(int64(math.MaxInt64))}, "2024-02-02": {CalendarDate: "2024-02-02", TotalSteps: testPointer(int64(1))}}}
	if _, _, err := compareMonthlyActivity(context.Background(), reader, MonthlyComparisonInput{BaselineDate: "2024-02-29", Date: "2024-03-31"}); err == nil || len(reader.calls) != 29 {
		t.Fatal("overflow triggered second month", err)
	}
}

func TestMonthlyComparisonPersistedArchivesOffline(t *testing.T) {
	fixtureClient(t) // Reuse the synthetic Garmin HTTP fixture, never the real API.
	cfg := garmin.Config{APIKey: "synthetic-key", CacheDir: t.TempDir(), MinInterval: time.Nanosecond, CachePolicy: garmin.CachePolicy{RecentTTL: time.Nanosecond, HistoryTTL: time.Nanosecond, MissingTTL: time.Nanosecond}}
	importer, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer importer.Close()
	query := garmin.SummaryImportQuery{StartDate: "2027-02-01", EndDate: "2027-03-31", MaxBatches: 20}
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
	result, err := comparisonSession(t, restarted).CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_monthly_activity", Arguments: map[string]any{"baseline_date": "2027-02-28", "date": "2027-03-31"}})
	if err != nil || result.IsError {
		t.Fatalf("offline monthly comparison failed: %+v %v", result, err)
	}
	body, _ := json.Marshal(result.StructuredContent)
	var out analysis.MonthlyActivityComparison
	if json.Unmarshal(body, &out) != nil || out.Baseline.SourceDays != 28 || out.Current.SourceDays != 31 || *out.Changes.Steps.Total.Absolute != 133951 || out.Changes.Steps.Total.Percent != nil || *out.Changes.Steps.DailyAverage.Absolute != 4321 {
		t.Fatal("persisted archives not compared correctly", string(body))
	}
	if blocked.calls.Load() != 0 {
		t.Fatal("comparison attempted network despite full archived coverage")
	}
	for _, secret := range []string{"private", "latitude", "synthetic-key", "gps"} {
		if strings.Contains(string(body), secret) {
			t.Fatal("archive comparison leaked excluded fields")
		}
	}
}
