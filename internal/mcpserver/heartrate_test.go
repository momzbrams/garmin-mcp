package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The shared integration session exercises both HTTP and subprocess STDIO.
func exerciseDailyHeartRate(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for range 2 {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_daily_heart_rate", Arguments: map[string]any{"date": "2026-12-29"}})
		if err != nil || result.IsError {
			t.Fatalf("heart rate call failed: %+v %v", result, err)
		}
		body, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var output HeartRateOutput
		if json.Unmarshal(body, &output) != nil || output.Date != "2026-12-29" || output.Data == nil || output.Data.CalendarDate == nil || output.Data.CalendarDate.LocalDate != output.Date {
			t.Fatalf("incorrect heart rate date: %s", body)
		}
		data := output.Data
		for _, tc := range []struct {
			got  *int64
			want int64
		}{
			{data.MaxHeartRate, 180}, {data.MinHeartRate, 0}, {data.RestingHeartRate, 55}, {data.LastSevenDaysAvgRestingHeartRate, 56}, {data.AbnormalHrThresholdValue, 120},
		} {
			if tc.got == nil || *tc.got != tc.want {
				t.Fatalf("heart rate measurement changed: %s", body)
			}
		}
		if data.LowAbnormalHrThresholdValue != nil {
			t.Fatal("missing threshold fabricated zero")
		}
		complete, _ := json.Marshal(result)
		for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "heartRateValues", "abnormalHRValuesArray", "heartRateValueDescriptors", "Timestamp"} {
			if strings.Contains(string(complete), excluded) {
				t.Fatalf("unfiltered heart rate result: %s", complete)
			}
		}
	}
	for _, args := range []map[string]any{{}, {"date": "2026-02-29"}, {"date": "../profile"}, {"date": "2026-12-29T00:00:00Z"}, {"date": 42}, {"date": nil}} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_daily_heart_rate", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid heart rate input accepted: %v", args)
		}
	}
}
