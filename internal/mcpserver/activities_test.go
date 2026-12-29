package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// The shared SDK session runs through both HTTP and subprocess STDIO.
func exerciseSearchActivities(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, tc := range []struct {
		startDate, endDate  string
		start, limit, count int
		defaults, cap       bool
	}{
		{"2026-12-01", "2026-12-31", 0, 20, 3, true, false},
		{"2026-12-01", "2026-12-31", 0, 2, 2, false, false},
		{"2026-12-01", "2026-12-31", 2, 2, 1, false, false},
		{"2026-12-01", "2026-12-31", 3, 2, 0, false, false},
		{"2024-01-01", "2024-12-31", 0, 99, 3, false, false},
		{"2026-12-31", "2027-01-01", 0, 1, 1, false, false},
		{"2026-11-01", "2026-11-01", 0, 20, 0, false, false},
		{"2026-12-01", "2026-12-31", garmin.MaxActivityOffset, 1, 1, false, true},
	} {
		args := map[string]any{"start_date": tc.startDate, "end_date": tc.endDate}
		if !tc.defaults {
			args["start"] = tc.start
			args["limit"] = tc.limit
		}
		for range 2 {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_activities", Arguments: args})
			if err != nil || result.IsError {
				t.Fatalf("activity search failed: %+v %v", result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var output ActivitySearchOutput
			if json.Unmarshal(body, &output) != nil || output.StartDate != tc.startDate || output.EndDate != tc.endDate || output.Start != tc.start || output.Limit != tc.limit || output.Data == nil || len(output.Data) != tc.count {
				t.Fatalf("incorrect activity page: %s", body)
			}
			if tc.count > 0 {
				item := output.Data[0]
				if item.ActivityID == nil || *item.ActivityID != int64(100+tc.start) || item.StartTimeLocal != tc.startDate+" 23:59:59" || item.ActivityType == nil || item.ActivityType.TypeKey != "running" || item.Distance == nil || *item.Distance != 5000.5 || item.Duration == nil || *item.Duration != 1800.25 || item.Calories == nil || *item.Calories != 0 || item.AverageHR == nil || *item.AverageHR != 140.5 || item.Steps == nil || *item.Steps != 6000 || item.MaxPower != nil {
					t.Fatalf("activity data changed: %s", body)
				}
			}
			if tc.cap {
				if !output.PaginationLimitReached || output.NextStart != nil {
					t.Fatal("offset exhaustion not explicit")
				}
			} else if tc.count == 0 {
				if output.NextStart != nil || output.PaginationLimitReached {
					t.Fatal("empty page invented continuation")
				}
			} else if output.NextStart == nil || *output.NextStart != tc.start+tc.count || output.PaginationLimitReached {
				t.Fatal("incorrect continuation for full or short page")
			}
			complete, _ := json.Marshal(result)
			for _, excluded := range []string{"private", "Latitude", "Longitude", "gps", "owner", "activityName", "description", "comments", "locationName", "polyline", "startTimeGMT"} {
				if strings.Contains(string(complete), excluded) {
					t.Fatalf("unfiltered activity result: %s", complete)
				}
			}
		}
	}
	for _, args := range []map[string]any{
		{}, {"start_date": "2026-12-01"}, {"end_date": "2026-12-01"}, {"start_date": 42, "end_date": "2026-12-01"}, {"start_date": "2026-12-01", "end_date": nil},
		{"start_date": "2026-02-29", "end_date": "2026-03-01"}, {"start_date": "../profile", "end_date": "2026-12-01"}, {"start_date": "2026-12-02", "end_date": "2026-12-01"}, {"start_date": "2024-01-01", "end_date": "2025-01-01"},
		{"start_date": "2026-12-01", "end_date": "2026-12-01", "start": -1}, {"start_date": "2026-12-01", "end_date": "2026-12-01", "start": garmin.MaxActivityOffset + 1}, {"start_date": "2026-12-01", "end_date": "2026-12-01", "start": "0"}, {"start_date": "2026-12-01", "end_date": "2026-12-01", "start": 1.5},
		{"start_date": "2026-12-01", "end_date": "2026-12-01", "limit": 0}, {"start_date": "2026-12-01", "end_date": "2026-12-01", "limit": 100}, {"start_date": "2026-12-01", "end_date": "2026-12-01", "limit": "20"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_activities", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid activity input accepted: %v", args)
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_activities", Arguments: map[string]any{"start_date": "2026-12-28", "end_date": "2026-12-28"}})
	if err != nil || !result.IsError {
		t.Fatal("missing activity data should be a tool error")
	}
}
