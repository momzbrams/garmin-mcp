package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// Shared by subprocess STDIO and HTTP, with the real Garmin client/cache.
func exerciseDailyActivityAnalysis(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, date := range []string{"2026-12-29", "2024-02-29", "2027-01-01", "2026-11-01", "2026-12-28"} {
		for range 2 {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_daily_activity", Arguments: map[string]any{"date": date}})
			if err != nil || result.IsError {
				t.Fatalf("analysis failed for %s: %+v %v", date, result, err)
			}
			body, _ := json.Marshal(result.StructuredContent)
			var output analysis.DailyActivity
			if json.Unmarshal(body, &output) != nil || output.Date != date {
				t.Fatalf("unexpected analysis date: %s", body)
			}
			if date == "2026-12-28" || date == "2026-11-01" {
				if output.SourceAvailable != (date == "2026-11-01") {
					t.Fatalf("absent source confused with empty measurements: %s", body)
				}
				var fields map[string]any
				if json.Unmarshal(body, &fields) != nil {
					t.Fatal("invalid output")
				}
				for _, key := range []string{"steps", "step_goal", "step_goal_percent", "steps_remaining", "step_goal_met", "total_kilocalories", "active_kilocalories", "basal_kilocalories", "active_kilocalories_percent"} {
					if v, ok := fields[key]; !ok || v != nil {
						t.Fatalf("missing measurement is not explicit null: %s", body)
					}
				}
			} else if !output.SourceAvailable || output.Steps == nil || *output.Steps != 4321 || output.StepGoalPercent == nil || *output.StepGoalPercent != 43.21 || output.StepsRemaining == nil || *output.StepsRemaining != 5679 || output.StepGoalMet == nil || *output.StepGoalMet || output.ActiveKilocaloriesPercent == nil || *output.ActiveKilocaloriesPercent != 25 || output.BasalKilocalories == nil || *output.BasalKilocalories != 1500.375 {
				t.Fatalf("incorrect calculated analysis: %s", body)
			}
			complete, _ := json.Marshal(result)
			for _, excluded := range []string{"private", "gps", "latitude", "synthetic-key", "userProfile"} {
				if strings.Contains(string(complete), excluded) {
					t.Fatalf("analysis leaked data: %s", complete)
				}
			}
		}
	}
	for _, args := range []map[string]any{{}, {"date": "2026-02-29"}, {"date": "../private"}, {"date": "2026-12-29T00:00:00Z"}, {"date": 42}, {"date": nil}, {"date": "2026-12-29", "unknown": true}} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_daily_activity", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid analysis input accepted: %v", args)
		}
	}
}

type analysisReader struct {
	HealthReader
	data  *garmin.DailySummary
	err   error
	calls int
}

func (r *analysisReader) DailySummary(context.Context, string) (*garmin.DailySummary, error) {
	r.calls++
	return r.data, r.err
}

func TestDailyActivityAnalysisErrors(t *testing.T) {
	for _, tc := range []struct {
		name      string
		data      *garmin.DailySummary
		err       error
		wantError bool
		message   string
	}{
		{"absent", nil, garmin.ErrNoData, false, ""},
		{"nil source", nil, nil, false, ""},
		{"rate limited", nil, &garmin.HTTPError{StatusCode: http.StatusTooManyRequests}, true, "rate limit"},
		{"forbidden", nil, &garmin.HTTPError{StatusCode: http.StatusForbidden}, true, "authorization failed"},
		{"canceled", nil, context.Canceled, true, "canceled"},
		{"timeout", nil, context.DeadlineExceeded, true, "timed out"},
		{"cache unavailable", nil, garmin.ErrCacheIO, true, "cache unavailable"},
		{"private dependency error", nil, errors.New("sensitive-fixture-value synthetic-key https://secret.example"), true, "data unavailable"},
		{"malformed", nil, garmin.ErrInvalidResponse, true, "data unavailable"},
		{"wrong source date", &garmin.DailySummary{CalendarDate: "2026-12-28"}, nil, true, "data unavailable"},
		{"missing source date", &garmin.DailySummary{}, nil, true, "data unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := &analysisReader{data: tc.data, err: tc.err}
			serverTransport, clientTransport := mcp.NewInMemoryTransports()
			ctx := context.Background()
			serverSession, err := New(reader).Connect(ctx, serverTransport, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer serverSession.Close()
			client := mcp.NewClient(&mcp.Implementation{Name: "analysis-test", Version: "1"}, nil)
			session, err := client.Connect(ctx, clientTransport, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			invalid, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_daily_activity", Arguments: map[string]any{"date": "2026-02-29"}})
			if err == nil && !invalid.IsError || reader.calls != 0 {
				t.Fatal("invalid date reached source")
			}
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_daily_activity", Arguments: map[string]any{"date": "2026-12-29"}})
			if err != nil || result.IsError != tc.wantError || reader.calls != 1 {
				t.Fatalf("unexpected result: %+v %v", result, err)
			}
			body, _ := json.Marshal(result)
			if tc.wantError && !strings.Contains(string(body), tc.message) {
				t.Fatalf("incorrect public error: %s", body)
			}
			for _, excluded := range []string{"sensitive-fixture-value", "synthetic-key", "secret.example"} {
				if strings.Contains(string(body), excluded) {
					t.Fatalf("error leaked data: %s", body)
				}
			}
		})
	}
}
