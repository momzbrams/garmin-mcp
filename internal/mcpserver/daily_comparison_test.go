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

// The shared session covers real client/cache reads over STDIO and HTTP.
func exerciseDailyActivityComparison(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, tc := range []struct {
		baseline, date       string
		steps                *int64
		total, active, basal *float64
	}{
		{"2026-12-29", "2026-12-30", testPointer(int64(4321)), testPointer(25.0), testPointer(-50.0), testPointer(50.0)},
		{"2026-12-30", "2026-12-29", testPointer(int64(-4321)), testPointer(-20.0), testPointer(100.0), testPointer(-750.1875 / 2250.5625 * 100)},
		{"2026-12-29", "2026-12-29", testPointer(int64(0)), testPointer(0.0), testPointer(0.0), testPointer(0.0)},
		{"2026-12-28", "2026-12-29", nil, nil, nil, nil},
		{"2026-12-29", "2026-12-28", nil, nil, nil, nil},
		{"2026-12-28", "2026-12-28", nil, nil, nil, nil},
		{"2026-11-01", "2026-12-29", nil, nil, nil, nil},
		{"2024-02-29", "2027-01-01", testPointer(int64(0)), testPointer(0.0), testPointer(0.0), testPointer(0.0)},
	} {
		for range 2 {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_daily_activity", Arguments: map[string]any{"baseline_date": tc.baseline, "date": tc.date}})
			if err != nil || result.IsError {
				t.Fatalf("comparison failed: %+v %v", result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var out analysis.DailyActivityComparison
			if json.Unmarshal(body, &out) != nil || out.Baseline.Date != tc.baseline || out.Current.Date != tc.date {
				t.Fatalf("incorrect comparison dates: %s", body)
			}
			if out.Baseline.SourceAvailable != (tc.baseline != "2026-12-28") || out.Current.SourceAvailable != (tc.date != "2026-12-28") {
				t.Fatalf("incorrect availability: %s", body)
			}
			if !reflect.DeepEqual(out.Changes.Steps.Absolute, tc.steps) || !comparisonPercentClose(out.Changes.TotalKilocalories.Percent, tc.total) || !comparisonPercentClose(out.Changes.ActiveKilocalories.Percent, tc.active) || !comparisonPercentClose(out.Changes.BasalKilocalories.Percent, tc.basal) {
				t.Fatalf("incorrect changes: %s", body)
			}
			if tc.steps == nil {
				var raw struct {
					Changes map[string]map[string]any `json:"changes"`
				}
				if json.Unmarshal(body, &raw) != nil || len(raw.Changes) != 4 {
					t.Fatal("missing comparison fields")
				}
				for _, change := range raw.Changes {
					if v, ok := change["absolute"]; !ok || v != nil {
						t.Fatalf("missing absolute change is not null: %s", body)
					}
					if v, ok := change["percent"]; !ok || v != nil {
						t.Fatalf("missing percent is not null: %s", body)
					}
				}
			}
			complete, _ := json.Marshal(result)
			for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "synthetic-key"} {
				if strings.Contains(string(complete), excluded) {
					t.Fatalf("comparison leaked data: %s", complete)
				}
			}
		}
	}
}

func testPointer[T any](v T) *T { return &v }

func comparisonPercentClose(got, want *float64) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return math.Abs(*got-*want) <= 1e-10*math.Max(1, math.Abs(*want))
}

type comparisonReader struct {
	HealthReader
	data      map[string]*garmin.DailySummary
	errors    map[string]error
	calls     []string
	afterRead context.CancelFunc
}

func (r *comparisonReader) DailySummary(_ context.Context, date string) (*garmin.DailySummary, error) {
	r.calls = append(r.calls, date)
	if r.afterRead != nil {
		r.afterRead()
	}
	return r.data[date], r.errors[date]
}

func comparisonSession(t *testing.T, reader HealthReader) *mcp.ClientSession {
	t.Helper()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := New(reader).Connect(context.Background(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "comparison-test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func TestDailyComparisonInvalidInput(t *testing.T) {
	reader := &comparisonReader{}
	session := comparisonSession(t, reader)
	for _, args := range []map[string]any{
		{}, {"baseline_date": "2026-12-29"}, {"date": "2026-12-29"},
		{"baseline_date": "2026-02-29", "date": "2026-12-29"},
		{"baseline_date": "2026-12-29", "date": "2026-02-29"},
		{"baseline_date": 42, "date": "2026-12-29"},
		{"baseline_date": "2026-12-29", "date": nil},
		{"baseline_date": "../private", "date": "2026-12-29"},
		{"baseline_date": "2026-12-29", "date": "2026-12-29T00:00:00Z"},
		{"baseline_date": "2026-12-29", "date": "2026-12-29", "unknown": true},
	} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_daily_activity", Arguments: args})
		if err == nil && !result.IsError || len(reader.calls) != 0 {
			t.Fatalf("invalid input reached source: %v", args)
		}
	}
}

func TestDailyComparisonErrorsAndAbsence(t *testing.T) {
	const baseline, date = "2026-12-28", "2026-12-29"
	for _, sourceDate := range []string{baseline, date} {
		for _, tc := range []struct {
			name    string
			err     error
			message string
		}{
			{"missing", garmin.ErrNoData, ""},
			{"rate limited", &garmin.HTTPError{StatusCode: http.StatusTooManyRequests}, "rate limit"},
			{"forbidden", &garmin.HTTPError{StatusCode: http.StatusForbidden}, "authorization failed"},
			{"malformed", garmin.ErrInvalidResponse, "data unavailable"},
			{"cache", garmin.ErrCacheUnsafe, "cache unavailable"},
			{"canceled", context.Canceled, "canceled"},
			{"timeout", context.DeadlineExceeded, "timed out"},
			{"dependency", errors.New("sensitive-fixture-value synthetic-key https://secret.example"), "data unavailable"},
		} {
			t.Run(sourceDate+"/"+tc.name, func(t *testing.T) {
				reader := &comparisonReader{data: map[string]*garmin.DailySummary{baseline: {CalendarDate: baseline}, date: {CalendarDate: date}}, errors: map[string]error{sourceDate: tc.err}}
				session := comparisonSession(t, reader)
				result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_daily_activity", Arguments: map[string]any{"baseline_date": baseline, "date": date}})
				if err != nil || result.IsError != (tc.message != "") {
					t.Fatalf("incorrect result: %+v %v", result, err)
				}
				wantCalls := 2
				if sourceDate == baseline && tc.message != "" {
					wantCalls = 1
				}
				if len(reader.calls) != wantCalls {
					t.Fatalf("unnecessary reads: %v", reader.calls)
				}
				body, _ := json.Marshal(result)
				if tc.message != "" && (!strings.Contains(string(body), tc.message) || result.StructuredContent != nil) {
					t.Fatalf("incorrect error or partial success: %s", body)
				}
				for _, secret := range []string{"sensitive-fixture-value", "synthetic-key", "secret.example"} {
					if strings.Contains(string(body), secret) {
						t.Fatalf("private error leaked: %s", body)
					}
				}
				if tc.message == "" {
					var out analysis.DailyActivityComparison
					payload, _ := json.Marshal(result.StructuredContent)
					if json.Unmarshal(payload, &out) != nil || out.Baseline.SourceAvailable != (sourceDate != baseline) || out.Current.SourceAvailable != (sourceDate != date) {
						t.Fatal("missing source mishandled")
					}
				}
			})
		}
	}
}

func TestDailyComparisonSameDateAndCancellation(t *testing.T) {
	const date = "2026-12-29"
	for _, data := range []*garmin.DailySummary{nil, {CalendarDate: date, TotalSteps: testPointer(int64(0))}} {
		reader := &comparisonReader{data: map[string]*garmin.DailySummary{date: data}}
		_, out, err := compareDailyActivity(context.Background(), reader, DailyComparisonInput{BaselineDate: date, Date: date})
		if err != nil || len(reader.calls) != 1 || out.Baseline.SourceAvailable != (data != nil) || out.Current.SourceAvailable != (data != nil) {
			t.Fatal("same date was read twice or absence changed")
		}
	}
	for _, cancelBefore := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		reader := &comparisonReader{data: map[string]*garmin.DailySummary{date: {CalendarDate: date}}, afterRead: cancel}
		if cancelBefore {
			cancel()
		}
		_, _, err := compareDailyActivity(ctx, reader, DailyComparisonInput{BaselineDate: date, Date: "2026-12-30"})
		cancel()
		wantCalls := 1
		if cancelBefore {
			wantCalls = 0
		}
		if err == nil || !strings.Contains(err.Error(), "canceled") || len(reader.calls) != wantCalls {
			t.Fatalf("cancellation ignored: %v, calls=%v", err, reader.calls)
		}
	}
	reader := &comparisonReader{data: map[string]*garmin.DailySummary{date: {CalendarDate: "2026-12-28"}}}
	if _, _, err := compareDailyActivity(context.Background(), reader, DailyComparisonInput{BaselineDate: date, Date: "2026-12-30"}); err == nil || len(reader.calls) != 1 {
		t.Fatal("invalid baseline triggered another read")
	}
}
