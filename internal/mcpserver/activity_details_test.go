package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func serveDetailFixture(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	if !strings.HasPrefix(r.URL.Path, "/activity-service/activity/") {
		return false
	}
	if r.URL.RawQuery != "" {
		t.Error("unexpected detail query")
	}
	id := strings.TrimPrefix(r.URL.Path, "/activity-service/activity/")
	switch id {
	case "404", "403":
		status := http.StatusNotFound
		if id == "403" {
			status = http.StatusForbidden
		}
		w.WriteHeader(status)
		fmt.Fprint(w, "private-upstream-secret")
	case "126":
		fmt.Fprint(w, "null")
	case "127":
		fmt.Fprint(w, `{"activityId":999}`)
	case "128":
		fmt.Fprint(w, `{"summaryDTO":{"duration":"private-upstream-secret"}}`)
	case "129":
		w.WriteHeader(http.StatusNoContent)
	case "125":
		fmt.Fprint(w, `{}`)
	case "124":
		fmt.Fprint(w, `{"activityId":124,"summaryDTO":null,"splitSummaries":[]}`)
	case "123":
		fmt.Fprint(w, `{"activityId":123,"activityTypeDTO":{"typeId":1,"typeKey":"running","parentTypeId":17,"label":"private"},"summaryDTO":{"startTimeLocal":"2024-02-29T23:59:59.031","distance":5000.5,"duration":1800.25,"averagePower":200.5,"trainingEffect":3.5,"bmrCalories":0,"steps":null,"startLatitude":45,"startLongitude":-73,"startTimeGMT":"private"},"splitSummaries":[{"messageIndex":0,"splitType":"INTERVAL_ACTIVE","noOfSplits":2,"distance":1000.5,"calories":0,"startTimeLocal":"2024-03-01T00:01:00.001","endLatitude":45,"endLongitude":-73,"description":"private"},{}],"activityUUID":"private","userProfileId":456,"metadataDTO":{"deviceId":789},"activityName":"private","description":"private","locationName":"private","polyline":"private","gps":{"latitude":45}}`)
	default:
		t.Error("unexpected activity ID")
		w.WriteHeader(http.StatusNotFound)
	}
	return true
}

func exerciseActivityDetails(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, id := range []int64{123, 124, 125} {
		for range 2 {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_details", Arguments: map[string]any{"activity_id": id}})
			if err != nil || result.IsError {
				t.Fatalf("detail call failed: %+v %v", result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var output ActivityDetailsOutput
			if json.Unmarshal(body, &output) != nil || output.ActivityID != id || output.Data == nil {
				t.Fatalf("detail shape changed: %s", body)
			}
			data := output.Data
			if id == 123 {
				if data.ActivityID == nil || *data.ActivityID != 123 || data.ActivityType == nil || data.ActivityType.TypeKey != "running" || data.Summary == nil || data.Summary.StartTimeLocal != "2024-02-29T23:59:59.031" || data.Summary.Distance == nil || *data.Summary.Distance != 5000.5 || data.Summary.Duration == nil || *data.Summary.Duration != 1800.25 || data.Summary.AveragePower == nil || *data.Summary.AveragePower != 200.5 || data.Summary.TrainingEffect == nil || *data.Summary.TrainingEffect != 3.5 || data.Summary.BMRCalories == nil || *data.Summary.BMRCalories != 0 || data.Summary.Steps != nil || len(data.SplitSummaries) != 2 {
					t.Fatalf("detail values changed: %s", body)
				}
				split := data.SplitSummaries[0]
				if split.MessageIndex == nil || *split.MessageIndex != 0 || split.NoOfSplits == nil || *split.NoOfSplits != 2 || split.SplitType != "INTERVAL_ACTIVE" || split.Distance == nil || *split.Distance != 1000.5 || split.Calories == nil || *split.Calories != 0 || split.StartTimeLocal != "2024-03-01T00:01:00.001" {
					t.Fatal("split values changed")
				}
			} else if data.Summary != nil || len(data.SplitSummaries) != 0 {
				t.Fatal("absent detail values fabricated")
			}
			complete, _ := json.Marshal(result)
			for _, word := range []string{"private", "Latitude", "Longitude", "gps", "polyline", "userProfile", "metadataDTO", "deviceId", "activityUUID", "activityName", "description", "locationName", "startTimeGMT"} {
				if strings.Contains(string(complete), word) {
					t.Fatalf("unfiltered MCP detail: %s", complete)
				}
			}
		}
	}
	for _, id := range []int64{126, 127, 128, 129, 403, 404} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_details", Arguments: map[string]any{"activity_id": id}})
		if err != nil || !result.IsError {
			t.Fatalf("detail error expected for %d: %+v %v", id, result, err)
		}
		body, _ := json.Marshal(result)
		if strings.Contains(string(body), "private-upstream-secret") || strings.Contains(string(body), "synthetic-key") {
			t.Fatal("private detail error exposed")
		}
		if id == 404 && !strings.Contains(string(body), "no data available") {
			t.Fatal("not-found detail not distinguished")
		}
	}
	for _, args := range []map[string]any{{}, {"activity_id": 0}, {"activity_id": -1}, {"activity_id": "123"}, {"activity_id": 1.5}, {"activity_id": nil}, {"activity_id": "../profile"}, {"activity_id": json.Number("9223372036854775808")}} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_details", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid detail input accepted: %v", args)
		}
	}
}
