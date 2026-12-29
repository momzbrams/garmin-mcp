package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Called by the existing HTTP and subprocess STDIO integration sessions.
func exerciseVO2MaxSummaries(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, dates := range [][2]string{
		{"2026-12-29", "2026-12-29"}, {"2026-12-01", "2026-12-31"},
		{"2024-02-01", "2024-03-02"}, {"2026-12-15", "2027-01-14"},
		{"2026-11-01", "2026-11-01"},
	} {
		for range 2 {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_vo2_max_summaries", Arguments: map[string]any{"start_date": dates[0], "end_date": dates[1]}})
			if err != nil || result.IsError {
				t.Fatalf("VO2 max range call: %+v %v", result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var output VO2MaxSummariesOutput
			if json.Unmarshal(body, &output) != nil || output.StartDate != dates[0] || output.EndDate != dates[1] || output.Data == nil {
				t.Fatalf("unexpected VO2 max output: %s", body)
			}
			if dates[0] == "2026-11-01" {
				if len(output.Data) != 0 {
					t.Fatal("empty range fabricated measurements")
				}
			} else {
				if len(output.Data) == 0 {
					t.Fatal("missing VO2 max data")
				}
				first := output.Data[0]
				if first.Generic == nil || first.Generic.CalendarDate != dates[0] || first.Generic.VO2MaxValue == nil || *first.Generic.VO2MaxValue != 0 || first.Generic.VO2MaxPreciseValue == nil || *first.Generic.VO2MaxPreciseValue != 42.75 || first.Cycling == nil || first.Cycling.VO2MaxValue == nil || *first.Cycling.VO2MaxValue != 50 || first.Rowing != nil {
					t.Fatalf("measurements or absent sports changed: %s", body)
				}
				if dates[0] != dates[1] && (len(output.Data) != 2 || output.Data[1].Generic != nil || output.Data[1].Rowing == nil || output.Data[1].Rowing.CalendarDate != dates[1] || output.Data[1].Rowing.VO2MaxValue == nil || *output.Data[1].Rowing.VO2MaxValue != 38.5) {
					t.Fatalf("sparse range changed: %s", body)
				}
			}
			// Both MCP text and structured content must contain filtered data only.
			complete, _ := json.Marshal(result)
			for _, excluded := range []string{"gps", "latitude", "private", "displayName", "userProfile", "timestampGMT"} {
				if strings.Contains(string(complete), excluded) {
					t.Fatalf("unfiltered MCP result: %s", complete)
				}
			}
		}
	}
	for _, args := range []map[string]any{
		{}, {"start_date": "2026-12-01"}, {"end_date": "2026-12-01"},
		{"start_date": 42, "end_date": "2026-12-01"}, {"start_date": "2026-12-01", "end_date": nil},
		{"start_date": "2026-02-29", "end_date": "2026-03-01"},
		{"start_date": "../profile", "end_date": "2026-12-01"},
		{"start_date": "2026-12-02", "end_date": "2026-12-01"},
		{"start_date": "2026-12-01", "end_date": "2027-01-01"},
		{"start_date": "2024-02-01", "end_date": "2024-03-03"},
		{"start_date": "0001-01-01", "end_date": "9999-12-31"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_vo2_max_summaries", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid range accepted: %v", args)
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_vo2_max_summaries", Arguments: map[string]any{"start_date": "2026-12-28", "end_date": "2026-12-28"}})
	if err != nil || !result.IsError {
		t.Fatalf("missing data should be a tool error: %+v %v", result, err)
	}
}
