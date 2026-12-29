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

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// Shared SDK session: real Garmin client and persistent cache over HTTP/STDIO.
func exerciseMonthlyActivityAnalysis(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, tc := range []struct {
		anchor                  string
		days, sources, measured int
		steps                   int64
		total, active, basal    float64
	}{
		{"2027-01-15", 31, 31, 31, 133951, 62015.5, 15503.875, 46511.625},
		{"2028-02-15", 29, 3, 2, 1000, 2000.5, 750.25, 1500.375},
		{"2027-02-14", 28, 28, 28, 0, 0, 0, 0},
		{"2027-06-15", 30, 0, 0, 0, 0, 0, 0},
	} {
		dates, _ := analysis.MonthDates(tc.anchor)
		for _, anchor := range []string{tc.anchor, dates[len(dates)-1]} {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_monthly_activity", Arguments: map[string]any{"date": anchor}})
			if err != nil || result.IsError {
				t.Fatalf("monthly analysis failed: %+v %v", result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var out analysis.MonthlyActivity
			if json.Unmarshal(body, &out) != nil || out.StartDate != dates[0] || out.EndDate != dates[len(dates)-1] || out.CalendarDays != tc.days || out.SourceDays != tc.sources || len(out.Days) != tc.days || out.Steps.MeasuredDays != tc.measured {
				t.Fatalf("wrong month or coverage: %s", body)
			}
			if tc.measured == 0 {
				if out.Steps.Total != nil || out.Steps.DailyAverage != nil {
					t.Fatal("missing monthly steps became zero")
				}
				var raw struct {
					Steps map[string]any `json:"steps"`
				}
				if json.Unmarshal(body, &raw) != nil {
					t.Fatal("invalid monthly JSON")
				}
				for _, key := range []string{"total", "daily_average"} {
					if value, ok := raw.Steps[key]; !ok || value != nil {
						t.Fatal("missing statistic was not explicit null")
					}
				}
			} else if out.Steps.Total == nil || *out.Steps.Total != tc.steps || !comparisonPercentClose(out.Steps.DailyAverage, testPointer(float64(tc.steps)/float64(tc.measured))) {
				t.Fatalf("wrong step statistics: %s", body)
			}
			for i, stat := range []analysis.CalorieStatistics{out.TotalKilocalories, out.ActiveKilocalories, out.BasalKilocalories} {
				measured := tc.measured
				if tc.anchor == "2028-02-15" && i == 1 {
					measured = 3
				}
				if stat.MeasuredDays != measured {
					t.Fatal("per-metric coverage lost")
				}
				if measured == 0 {
					if stat.Total != nil || stat.DailyAverage != nil {
						t.Fatal("missing calories became zero")
					}
				} else {
					total := []float64{tc.total, tc.active, tc.basal}[i]
					if !comparisonPercentClose(stat.Total, &total) || !comparisonPercentClose(stat.DailyAverage, testPointer(total/float64(measured))) {
						t.Fatalf("wrong calorie statistics: %s", body)
					}
				}
			}
			for i, day := range out.Days {
				if day.Date != dates[i] {
					t.Fatal("daily dates changed order")
				}
			}
			if tc.anchor == "2028-02-15" && (out.Days[28].SourceAvailable || out.Days[1].StepGoalPercent != nil || out.Days[1].ActiveKilocaloriesPercent != nil) {
				t.Fatal("future/absent days or zero references were invented")
			}
			complete, _ := json.Marshal(result)
			for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "synthetic-key"} {
				if strings.Contains(string(complete), excluded) {
					t.Fatalf("monthly result leaked data: %s", complete)
				}
			}
		}
	}
}

func TestMonthlyActivityInvalidInput(t *testing.T) {
	reader := &comparisonReader{}
	session := comparisonSession(t, reader)
	for _, args := range []map[string]any{{}, {"date": "2027-02-29"}, {"date": "2027-04-31"}, {"date": "../private"}, {"date": "2027-01-01T00:00:00Z"}, {"date": nil}, {"date": 42}, {"date": "2027-01-15", "unknown": true}} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_monthly_activity", Arguments: args})
		if err == nil && !result.IsError || len(reader.calls) != 0 {
			t.Fatalf("invalid month input reached source: %v", args)
		}
	}
}

func TestMonthlyActivityReadErrors(t *testing.T) {
	dates, _ := analysis.MonthDates("2027-01-15")
	for _, index := range []int{0, 15, 30} {
		for _, tc := range []struct {
			name    string
			err     error
			message string
		}{
			{"rate limited", &garmin.HTTPError{StatusCode: http.StatusTooManyRequests}, "rate limit"},
			{"forbidden", &garmin.HTTPError{StatusCode: http.StatusForbidden}, "authorization failed"},
			{"cache", garmin.ErrCacheIO, "cache unavailable"},
			{"malformed", garmin.ErrInvalidResponse, "data unavailable"},
			{"timeout", context.DeadlineExceeded, "timed out"},
			{"canceled", context.Canceled, "canceled"},
			{"dependency", errors.New("sensitive-fixture-value synthetic-key https://secret.example"), "data unavailable"},
		} {
			t.Run(dates[index]+"/"+tc.name, func(t *testing.T) {
				reader := &comparisonReader{errors: map[string]error{dates[index]: tc.err}}
				session := comparisonSession(t, reader)
				result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_monthly_activity", Arguments: map[string]any{"date": "2027-01-15"}})
				if err != nil || !result.IsError || result.StructuredContent != nil || !reflect.DeepEqual(reader.calls, dates[:index+1]) {
					t.Fatalf("failed month returned partial data or continued reads: %+v %v", result, err)
				}
				body, _ := json.Marshal(result)
				if !strings.Contains(string(body), tc.message) {
					t.Fatalf("wrong public error: %s", body)
				}
				for _, secret := range []string{"sensitive-fixture-value", "synthetic-key", "secret.example"} {
					if strings.Contains(string(body), secret) {
						t.Fatalf("error leaked data: %s", body)
					}
				}
			})
		}
	}
}

func TestMonthlyActivityTraversalAndCancellation(t *testing.T) {
	for _, anchor := range []string{"2027-02-14", "2024-02-29", "2027-04-30", "2027-01-31", "9999-12-31"} {
		dates, _ := analysis.MonthDates(anchor)
		reader := &comparisonReader{errors: map[string]error{dates[0]: garmin.ErrNoData, dates[len(dates)-1]: garmin.ErrNoData}}
		_, out, err := analyzeMonthlyActivity(context.Background(), reader, DateInput{Date: anchor})
		if err != nil || out.SourceDays != 0 || out.CalendarDays != len(dates) || !reflect.DeepEqual(reader.calls, dates) {
			t.Fatal("absent sources stopped monthly traversal or calendar boundary changed")
		}
	}
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		reader := &comparisonReader{afterRead: cancel}
		if before {
			cancel()
		}
		_, out, err := analyzeMonthlyActivity(ctx, reader, DateInput{Date: "2027-01-15"})
		cancel()
		want := 1
		if before {
			want = 0
		}
		if err == nil || !strings.Contains(err.Error(), "canceled") || len(reader.calls) != want || len(out.Days) != 0 {
			t.Fatal("cancellation ignored or partial month returned")
		}
	}
	reader := &comparisonReader{data: map[string]*garmin.DailySummary{"2027-01-01": {CalendarDate: "2027-01-02"}}}
	if _, _, err := analyzeMonthlyActivity(context.Background(), reader, DateInput{Date: "2027-01-15"}); err == nil || len(reader.calls) != 1 {
		t.Fatal("invalid source triggered more reads")
	}
	reader = &comparisonReader{data: map[string]*garmin.DailySummary{"2027-01-01": {CalendarDate: "2027-01-01", TotalSteps: testPointer(int64(math.MaxInt64))}, "2027-01-31": {CalendarDate: "2027-01-31", TotalSteps: testPointer(int64(1))}}}
	if _, out, err := analyzeMonthlyActivity(context.Background(), reader, DateInput{Date: "2027-01-15"}); err == nil || len(out.Days) != 0 || len(reader.calls) != 31 {
		t.Fatal("overflow returned partial month")
	}
}
