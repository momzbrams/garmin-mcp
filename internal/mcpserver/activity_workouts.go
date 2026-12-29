package mcpserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type ActivityWorkoutsOutput struct {
	ActivityID int64                    `json:"activity_id"`
	Data       []garmin.ActivityWorkout `json:"data"`
}

func addActivityWorkoutsTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_activity_workouts",
		Description: "Read structured workouts performed during a Garmin activity by positive activity ID. Retains index, sport, multisportSet and steps: indices, intensity, duration/target types and values, equipment/exercise codes and exercise weight. Values are returned without conversion: TIME seconds, DISTANCE meters, REPS counts; repeat durationValue can reference a step index. Heart-rate/power targets use Garmin encodings and are not plain bpm/watts. Exercise weight is kg regardless of display-unit code. Missing values are unavailable, not zero. No repeat expansion, coaching or medical interpretation. Local bounds: 100 workouts, 1000 total steps, machine codes up to 64 uppercase ASCII letters/digits/underscores starting with a letter. Reuses an ID-specific cache with recent TTL. Excludes GPS, user-supplied names, notes, creation times, profiles, manufacturer, coaching phrases and unknown fields.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input ActivityDetailsInput) (*mcp.CallToolResult, ActivityWorkoutsOutput, error) {
		if err := garmin.ValidateActivityID(input.ActivityID); err != nil {
			return nil, ActivityWorkoutsOutput{}, err
		}
		data, err := reader.ActivityWorkouts(ctx, input.ActivityID)
		var upstream *garmin.HTTPError
		if errors.As(err, &upstream) && upstream.StatusCode == http.StatusNotFound {
			err = garmin.ErrNoData
		}
		if err != nil {
			return nil, ActivityWorkoutsOutput{}, publicError(err)
		}
		if data == nil {
			data = []garmin.ActivityWorkout{}
		}
		return nil, ActivityWorkoutsOutput{ActivityID: input.ActivityID, Data: data}, nil
	})
}
