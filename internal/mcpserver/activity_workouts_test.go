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

func serveWorkoutFixture(t *testing.T, w http.ResponseWriter, r *http.Request) bool {
	t.Helper()
	if !strings.HasPrefix(r.URL.Path, "/activity-service/activity/") || !strings.HasSuffix(r.URL.Path, "/workouts") {
		return false
	}
	if r.URL.RawQuery != "" {
		t.Error("unexpected workout query")
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/activity-service/activity/"), "/workouts")
	switch id {
	case "123":
		fmt.Fprint(w, `[{"index":0,"sport":"RUNNING","multisportSet":255,"workoutName":"private-workout","timeCreated":"private-workout","manufacturer":"private-workout","workoutPhrase":"private-workout","gps":{"latitude":45},"userProfileId":987,"steps":[{"stepIndex":0,"intensity":"WARMUP","durationType":"TIME","durationValue":300.5,"targetType":"HEART_RATE","targetValue":0,"targetValueLow":250,"targetValueHigh":270,"equipmentType":"NONE","exerciseCategory":"BENCH_PRESS","exerciseName":"BARBELL_BENCH_PRESS","exerciseWeightValue":20.5,"weightDisplayUnit":"POUND","name":"private-workout","notes":"private-workout","gps":{"longitude":-73}},{"stepIndex":1,"durationType":"REPEAT_UNTIL_STEPS_CMPLT","durationValue":0,"targetType":"OPEN","targetValue":3},{}]},{"index":1,"sport":"CYCLING"}]`)
	case "124":
		fmt.Fprint(w, `[]`)
	case "125":
		fmt.Fprint(w, `[{"index":null,"steps":null}]`)
	case "126":
		fmt.Fprint(w, `null`)
	case "127":
		fmt.Fprint(w, `{"private-workout":`)
	case "128":
		fmt.Fprint(w, `[{"steps":[{"targetType":"private-workout"}]}]`)
	case "129":
		w.WriteHeader(http.StatusNoContent)
	case "403":
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, "private-workout")
	case "404":
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, "private-workout")
	default:
		t.Error("unexpected workout fixture ID")
		w.WriteHeader(http.StatusNotFound)
	}
	return true
}

func exerciseActivityWorkouts(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, id := range []int64{123, 124, 125} {
		for range 2 {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_workouts", Arguments: map[string]any{"activity_id": id}})
			if err != nil || result.IsError {
				t.Fatalf("workout call failed: %+v %v", result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var output ActivityWorkoutsOutput
			if json.Unmarshal(body, &output) != nil || output.ActivityID != id || output.Data == nil {
				t.Fatalf("workouts shape changed: %s", body)
			}
			if id == 123 {
				if len(output.Data) != 2 || output.Data[0].Sport != "RUNNING" || output.Data[0].Index == nil || *output.Data[0].Index != 0 || output.Data[0].MultisportSet == nil || *output.Data[0].MultisportSet != 255 || len(output.Data[0].Steps) != 3 || output.Data[1].Sport != "CYCLING" {
					t.Fatal("workouts or steps reordered")
				}
				first := output.Data[0].Steps[0]
				if first.StepIndex == nil || *first.StepIndex != 0 || first.Intensity != "WARMUP" || first.DurationType != "TIME" || first.DurationValue == nil || *first.DurationValue != 300.5 || first.TargetType != "HEART_RATE" || first.TargetValue == nil || *first.TargetValue != 0 || first.TargetValueLow == nil || *first.TargetValueLow != 250 || first.TargetValueHigh == nil || *first.TargetValueHigh != 270 || first.EquipmentType != "NONE" || first.ExerciseCategory != "BENCH_PRESS" || first.ExerciseName != "BARBELL_BENCH_PRESS" || first.ExerciseWeightValue == nil || *first.ExerciseWeightValue != 20.5 || first.WeightDisplayUnit != "POUND" {
					t.Fatalf("encoded target, duration or kg value changed: %s", body)
				}
				repeat := output.Data[0].Steps[1]
				if repeat.DurationType != "REPEAT_UNTIL_STEPS_CMPLT" || repeat.DurationValue == nil || *repeat.DurationValue != 0 || repeat.TargetValue == nil || *repeat.TargetValue != 3 {
					t.Fatal("repeat instruction changed")
				}
				empty, _ := json.Marshal(output.Data[0].Steps[2])
				if string(empty) != "{}" {
					t.Fatal("missing step fields fabricated")
				}
			} else if id == 124 {
				if len(output.Data) != 0 {
					t.Fatal("empty workouts fabricated data")
				}
			} else if len(output.Data) != 1 || output.Data[0].Index != nil || output.Data[0].Steps != nil {
				t.Fatal("null fields fabricated values")
			}
			complete, _ := json.Marshal(result)
			for _, word := range []string{"private-workout", "workoutName", "timeCreated", "manufacturer", "workoutPhrase", "gps", "latitude", "longitude", "userProfile", `\"name\"`, `\"notes\"`} {
				if strings.Contains(string(complete), word) {
					t.Fatalf("unfiltered MCP workout result: %s", complete)
				}
			}
		}
	}
	for _, id := range []int64{126, 127, 128, 129, 403, 404} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_workouts", Arguments: map[string]any{"activity_id": id}})
		if err != nil || !result.IsError {
			t.Fatalf("expected workout error for %d: %+v %v", id, result, err)
		}
		complete, _ := json.Marshal(result)
		if strings.Contains(string(complete), "private-workout") || strings.Contains(string(complete), "synthetic-key") {
			t.Fatal("private workout error exposed")
		}
		if id == 404 && !strings.Contains(string(complete), "no data available") {
			t.Fatal("missing activity not distinguished")
		}
	}
	for _, args := range []map[string]any{{}, {"activity_id": 0}, {"activity_id": -1}, {"activity_id": "123"}, {"activity_id": nil}, {"activity_id": 1.5}, {"activity_id": "../profile"}, {"activity_id": json.Number("9223372036854775808")}} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_workouts", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid workout input accepted: %v", args)
		}
	}
}
