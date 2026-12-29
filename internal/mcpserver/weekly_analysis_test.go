package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// Shared by STDIO and HTTP with the real Garmin client and persistent cache.
func exerciseWeeklyActivityAnalysis(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, tc := range []struct {
		anchor, start, end   string
		days                 int
		steps                int64
		total, active, basal float64
	}{
		{"2027-01-01", "2026-12-28", "2027-01-03", 6, 30247, 12503.125, 2750.6875, 9752.4375},
		{"2027-01-06", "2027-01-04", "2027-01-10", 7, 30247, 14003.5, 3500.875, 10502.625},
		{"2026-10-07", "2026-10-05", "2026-10-11", 0, 0, 0, 0, 0},
	} {
		// Changing the anchor within the week must reuse all seven daily keys.
		for _, anchor := range []string{tc.anchor, tc.end} {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_weekly_activity", Arguments: map[string]any{"date": anchor}})
			if err != nil || result.IsError {
				t.Fatalf("weekly analysis failed: %+v %v", result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var out analysis.WeeklyActivity
			if json.Unmarshal(body, &out) != nil || out.StartDate != tc.start || out.EndDate != tc.end || out.CalendarDays != 7 || out.SourceDays != tc.days || len(out.Days) != 7 {
				t.Fatalf("wrong weekly metadata: %s", body)
			}
			if out.Days[0].Date != tc.start || out.Days[6].Date != tc.end || out.Steps.MeasuredDays != tc.days {
				t.Fatalf("wrong daily coverage: %s", body)
			}
			if tc.days == 0 {
				if out.Steps.Total != nil || out.Steps.DailyAverage != nil {
					t.Fatal("absent steps became zero")
				}
				var raw struct {
					Steps map[string]any `json:"steps"`
				}
				if json.Unmarshal(body, &raw) != nil {
					t.Fatal("invalid JSON")
				}
				for _, key := range []string{"total", "daily_average"} {
					if v, ok := raw.Steps[key]; !ok || v != nil {
						t.Fatalf("missing statistic is not null: %s", body)
					}
				}
			} else if out.Steps.Total == nil || *out.Steps.Total != tc.steps || !comparisonPercentClose(out.Steps.DailyAverage, testPointer(float64(tc.steps)/float64(tc.days))) {
				t.Fatalf("wrong step statistics: %s", body)
			}
			for i, stat := range []analysis.CalorieStatistics{out.TotalKilocalories, out.ActiveKilocalories, out.BasalKilocalories} {
				want := []float64{tc.total, tc.active, tc.basal}[i]
				if stat.MeasuredDays != tc.days {
					t.Fatalf("wrong calorie coverage: %s", body)
				}
				if tc.days == 0 {
					if stat.Total != nil || stat.DailyAverage != nil {
						t.Fatal("absent calories became zero")
					}
				} else if !comparisonPercentClose(stat.Total, &want) || !comparisonPercentClose(stat.DailyAverage, testPointer(want/float64(tc.days))) {
					t.Fatalf("wrong calorie statistics: %s", body)
				}
			}
			complete, _ := json.Marshal(result)
			for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "synthetic-key"} {
				if strings.Contains(string(complete), excluded) {
					t.Fatalf("weekly result leaked data: %s", complete)
				}
			}
		}
	}
}

func TestWeeklyActivityInvalidInput(t *testing.T) {
	reader := &comparisonReader{}
	session := comparisonSession(t, reader)
	for _, args := range []map[string]any{{}, {"date": "2026-02-29"}, {"date": "9999-12-31"}, {"date": "0000-01-01"}, {"date": "../private"}, {"date": "2026-12-29T00:00:00Z"}, {"date": nil}, {"date": 42}, {"date": "2026-12-29", "unknown": true}} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_weekly_activity", Arguments: args})
		if err == nil && !result.IsError || len(reader.calls) != 0 {
			t.Fatalf("invalid weekly input reached source: %v", args)
		}
	}
}

func TestWeeklyActivityReadErrors(t *testing.T) {
	dates, _ := analysis.WeekDates("2027-01-01")
	for _, index := range []int{0, 3, 6} {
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
				result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_weekly_activity", Arguments: map[string]any{"date": "2027-01-01"}})
				if err != nil || !result.IsError || result.StructuredContent != nil || !reflect.DeepEqual(reader.calls, dates[:index+1]) {
					t.Fatalf("error returned partial result or continued reads: %+v %v, %v", result, err, reader.calls)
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

func TestWeeklyActivityAbsenceAndCancellation(t *testing.T) {
	dates, _ := analysis.WeekDates("2027-01-01")
	reader := &comparisonReader{errors: map[string]error{dates[0]: garmin.ErrNoData, dates[6]: garmin.ErrNoData}}
	_, out, err := analyzeWeeklyActivity(context.Background(), reader, DateInput{Date: "2027-01-01"})
	if err != nil || out.SourceDays != 0 || !reflect.DeepEqual(reader.calls, dates[:]) || out.Steps.Total != nil {
		t.Fatal("missing days stopped traversal or became zero")
	}
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		reader := &comparisonReader{afterRead: cancel}
		if before {
			cancel()
		}
		_, out, err := analyzeWeeklyActivity(ctx, reader, DateInput{Date: "2027-01-01"})
		cancel()
		want := 1
		if before {
			want = 0
		}
		if err == nil || !strings.Contains(err.Error(), "canceled") || len(reader.calls) != want || len(out.Days) != 0 {
			t.Fatal("cancellation ignored or partial result returned")
		}
	}
	reader = &comparisonReader{data: map[string]*garmin.DailySummary{dates[0]: {CalendarDate: dates[1]}}}
	if _, _, err := analyzeWeeklyActivity(context.Background(), reader, DateInput{Date: "2027-01-01"}); err == nil || len(reader.calls) != 1 {
		t.Fatal("invalid source did not stop further reads")
	}
}
