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

func exerciseWeeklyActivityComparison(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, tc := range []struct {
		baseline, date                               string
		baselineDays, currentDays                    int
		total, totalPercent, average, averagePercent *float64
	}{
		{"2026-12-29", "2027-01-06", 6, 7, testPointer(0.0), testPointer(0.0), testPointer(4321.0 - 30247.0/6), testPointer(-100.0 / 7)},
		{"2027-01-06", "2026-12-29", 7, 6, testPointer(0.0), testPointer(0.0), testPointer(30247.0/6 - 4321), testPointer(100.0 / 6)},
		{"2027-01-04", "2027-01-10", 7, 7, testPointer(0.0), testPointer(0.0), testPointer(0.0), testPointer(0.0)},
		{"2026-10-07", "2027-01-06", 0, 7, nil, nil, nil, nil},
		{"2027-01-06", "2026-10-07", 7, 0, nil, nil, nil, nil},
		{"2026-10-05", "2026-10-11", 0, 0, nil, nil, nil, nil},
		{"2026-10-14", "2027-01-06", 7, 7, testPointer(30247.0), nil, testPointer(4321.0), nil},
		{"2027-01-06", "2026-10-14", 7, 7, testPointer(-30247.0), testPointer(-100.0), testPointer(-4321.0), testPointer(-100.0)},
	} {
		for range 2 {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_weekly_activity", Arguments: map[string]any{"baseline_date": tc.baseline, "date": tc.date}})
			if err != nil || result.IsError {
				t.Fatalf("weekly comparison failed: %+v %v", result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var out analysis.WeeklyActivityComparison
			before, _ := analysis.WeekDates(tc.baseline)
			after, _ := analysis.WeekDates(tc.date)
			if json.Unmarshal(body, &out) != nil || out.Baseline.StartDate != before[0] || out.Baseline.EndDate != before[6] || out.Current.StartDate != after[0] || out.Current.EndDate != after[6] || out.Baseline.SourceDays != tc.baselineDays || out.Current.SourceDays != tc.currentDays || len(out.Baseline.Days) != 7 || len(out.Current.Days) != 7 {
				t.Fatalf("wrong week dates or coverage: %s", body)
			}
			var absolute *float64
			if out.Changes.Steps.Total.Absolute != nil {
				absolute = testPointer(float64(*out.Changes.Steps.Total.Absolute))
			}
			if !comparisonPercentClose(absolute, tc.total) || !comparisonPercentClose(out.Changes.Steps.Total.Percent, tc.totalPercent) || !comparisonPercentClose(out.Changes.Steps.DailyAverage.Absolute, tc.average) || !comparisonPercentClose(out.Changes.Steps.DailyAverage.Percent, tc.averagePercent) || out.Changes.Steps.MeasuredDaysEqual != (tc.baselineDays == tc.currentDays) {
				t.Fatalf("wrong weekly step changes: %s", body)
			}
			if tc.baseline == "2026-12-29" && (!comparisonPercentClose(out.Changes.TotalKilocalories.Total.Absolute, testPointer(1500.375)) || !comparisonPercentClose(out.Changes.TotalKilocalories.Total.Percent, testPointer(12.0))) {
				t.Fatalf("wrong calorie change: %s", body)
			}
			if tc.total == nil {
				var raw struct {
					Changes map[string]struct {
						Total   map[string]any `json:"total"`
						Average map[string]any `json:"daily_average"`
					} `json:"changes"`
				}
				if json.Unmarshal(body, &raw) != nil || len(raw.Changes) != 4 {
					t.Fatal("missing comparison fields")
				}
				for _, metric := range raw.Changes {
					for _, change := range []map[string]any{metric.Total, metric.Average} {
						for _, key := range []string{"absolute", "percent"} {
							if v, ok := change[key]; !ok || v != nil {
								t.Fatalf("missing comparison value is not null: %s", body)
							}
						}
					}
				}
			}
			complete, _ := json.Marshal(result)
			for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "synthetic-key"} {
				if strings.Contains(string(complete), excluded) {
					t.Fatalf("weekly comparison leaked data: %s", complete)
				}
			}
		}
	}
}

func TestWeeklyComparisonInvalidInput(t *testing.T) {
	reader := &comparisonReader{}
	session := comparisonSession(t, reader)
	for _, args := range []map[string]any{
		{}, {"baseline_date": "2026-12-29"}, {"date": "2027-01-06"},
		{"baseline_date": "2026-02-29", "date": "2027-01-06"}, {"baseline_date": "2026-12-29", "date": "2026-02-29"},
		{"baseline_date": "9999-12-31", "date": "2027-01-06"}, {"baseline_date": "2026-12-29", "date": "0000-01-01"},
		{"baseline_date": 42, "date": "2027-01-06"}, {"baseline_date": "2026-12-29", "date": nil},
		{"baseline_date": "../private", "date": "2027-01-06"}, {"baseline_date": "2026-12-29", "date": "2027-01-06T00:00:00Z"},
		{"baseline_date": "2026-12-29", "date": "2027-01-06", "unknown": true},
	} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_weekly_activity", Arguments: args})
		if err == nil && !result.IsError || len(reader.calls) != 0 {
			t.Fatalf("invalid weekly comparison reached source: %v", args)
		}
	}
}

func TestWeeklyComparisonFailures(t *testing.T) {
	before, _ := analysis.WeekDates("2026-12-29")
	after, _ := analysis.WeekDates("2027-01-06")
	dates := append(append([]string{}, before[:]...), after[:]...)
	for _, index := range []int{0, 6, 7, 13} {
		for _, tc := range []struct {
			name    string
			err     error
			message string
		}{
			{"rate limited", &garmin.HTTPError{StatusCode: http.StatusTooManyRequests}, "rate limit"},
			{"forbidden", &garmin.HTTPError{StatusCode: http.StatusForbidden}, "authorization failed"},
			{"cache", garmin.ErrCacheIO, "cache unavailable"},
			{"timeout", context.DeadlineExceeded, "timed out"},
			{"canceled", context.Canceled, "canceled"},
			{"malformed", garmin.ErrInvalidResponse, "data unavailable"},
			{"dependency", errors.New("sensitive-fixture-value synthetic-key https://secret.example"), "data unavailable"},
		} {
			t.Run(dates[index]+"/"+tc.name, func(t *testing.T) {
				reader := &comparisonReader{errors: map[string]error{dates[index]: tc.err}}
				session := comparisonSession(t, reader)
				result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_weekly_activity", Arguments: map[string]any{"baseline_date": "2026-12-29", "date": "2027-01-06"}})
				if err != nil || !result.IsError || result.StructuredContent != nil || !reflect.DeepEqual(reader.calls, dates[:index+1]) {
					t.Fatalf("failure produced partial output or further reads: %+v %v, %v", result, err, reader.calls)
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

func TestWeeklyComparisonSameWeekAndCancellation(t *testing.T) {
	dates, _ := analysis.WeekDates("2024-02-29")
	for _, present := range []bool{false, true} {
		reader := &comparisonReader{data: map[string]*garmin.DailySummary{}, errors: map[string]error{}}
		for _, date := range dates {
			if present {
				reader.data[date] = &garmin.DailySummary{CalendarDate: date, TotalSteps: testPointer(int64(0))}
			} else {
				reader.errors[date] = garmin.ErrNoData
			}
		}
		_, out, err := compareWeeklyActivity(context.Background(), reader, WeeklyComparisonInput{BaselineDate: "2024-02-26", Date: "2024-03-03"})
		if err != nil || !reflect.DeepEqual(reader.calls, dates[:]) || !out.Changes.Steps.MeasuredDaysEqual {
			t.Fatal("same week read more than once without cache")
		}
		if present && (out.Changes.Steps.Total.Absolute == nil || *out.Changes.Steps.Total.Absolute != 0 || out.Changes.Steps.Total.Percent != nil) {
			t.Fatal("zero week confused with missing week")
		}
	}
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		reader := &comparisonReader{afterRead: cancel}
		if before {
			cancel()
		}
		_, out, err := compareWeeklyActivity(ctx, reader, WeeklyComparisonInput{BaselineDate: "2024-02-29", Date: "2024-03-06"})
		cancel()
		want := 1
		if before {
			want = 0
		}
		if err == nil || !strings.Contains(err.Error(), "canceled") || len(reader.calls) != want || len(out.Baseline.Days) != 0 {
			t.Fatal("cancellation ignored or partial output returned")
		}
	}
	reader := &comparisonReader{data: map[string]*garmin.DailySummary{dates[0]: {CalendarDate: dates[1]}}}
	if _, _, err := compareWeeklyActivity(context.Background(), reader, WeeklyComparisonInput{BaselineDate: "2024-02-29", Date: "2024-03-06"}); err == nil || len(reader.calls) != 1 {
		t.Fatal("invalid source triggered extra reads")
	}
	reader = &comparisonReader{data: map[string]*garmin.DailySummary{dates[0]: {CalendarDate: dates[0], TotalSteps: testPointer(int64(math.MaxInt64))}, dates[1]: {CalendarDate: dates[1], TotalSteps: testPointer(int64(1))}}}
	if _, _, err := compareWeeklyActivity(context.Background(), reader, WeeklyComparisonInput{BaselineDate: "2024-02-29", Date: "2024-03-06"}); err == nil || len(reader.calls) != 7 {
		t.Fatal("overflowing baseline triggered a second week of reads")
	}
}
