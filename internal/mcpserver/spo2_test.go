package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Shared integration checks run through HTTP and the subprocess STDIO transport.
func exerciseDailySpO2(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for range 2 {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_daily_spo2", Arguments: map[string]any{"date": "2026-12-29"}})
		if err != nil || result.IsError {
			t.Fatalf("SpO2 call failed: %+v %v", result, err)
		}
		body, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var output SpO2Output
		if json.Unmarshal(body, &output) != nil || output.Date != "2026-12-29" || output.Data == nil || output.Data.CalendarDate != output.Date {
			t.Fatalf("incorrect SpO2 date: %s", body)
		}
		data := output.Data
		for _, tc := range []struct {
			got  *float64
			want float64
		}{
			{data.AverageSpO2, 97.25}, {data.LastSevenDaysAvgSpO2, 96.75}, {data.AvgSleepSpO2, 95.5},
		} {
			if tc.got == nil || *tc.got != tc.want {
				t.Fatalf("SpO2 average changed: %s", body)
			}
		}
		if data.LowestSpO2 == nil || *data.LowestSpO2 != 0 || data.LatestSpO2 == nil || *data.LatestSpO2 != 98 || data.AvgTomorrowSleepSpO2 != nil {
			t.Fatalf("SpO2 integer or absent measurement changed: %s", body)
		}
		complete, _ := json.Marshal(result)
		for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "spO2SingleValues", "spO2HourlyAverages", "monitoringEnvironment", "Timestamp"} {
			if strings.Contains(string(complete), excluded) {
				t.Fatalf("unfiltered SpO2 result: %s", complete)
			}
		}
	}
	for _, args := range []map[string]any{{}, {"date": "2026-02-29"}, {"date": "../profile"}, {"date": "2026-12-29T00:00:00Z"}, {"date": 42}, {"date": nil}} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_daily_spo2", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid SpO2 input accepted: %v", args)
		}
	}
}
