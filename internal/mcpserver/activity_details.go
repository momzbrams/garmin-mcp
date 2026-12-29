package mcpserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type ActivityDetailsInput struct {
	ActivityID int64 `json:"activity_id" jsonschema:"Positive Garmin activity ID from search_activities"`
}

type ActivityDetailsOutput struct {
	ActivityID int64                   `json:"activity_id"`
	Data       *garmin.ActivityDetails `json:"data"`
}

func addActivityDetailsTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_activity_details",
		Description: "Read selected Garmin activity details by positive activity ID: activityTypeDTO, summaryDTO measurements and up to 1000 splitSummaries (local limit). Distances/elevation are meters, durations seconds, speed m/s, energy kcal, heart rate bpm, power watts; running cadence steps/min, cycling cadence revolutions/min, swimming cadence strokes/min. Other numerical scores retain Garmin values without conversion or interpretation. Missing measurements are unavailable, not zero. Local ISO start times retain fractional seconds (up to nine digits), without timezone conversion. Uses an ID-specific cache with the recent TTL. Excludes GPS, routes, owner/device metadata, names, descriptions, comments and UTC timestamps.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input ActivityDetailsInput) (*mcp.CallToolResult, ActivityDetailsOutput, error) {
		if err := garmin.ValidateActivityID(input.ActivityID); err != nil {
			return nil, ActivityDetailsOutput{}, err
		}
		data, err := reader.ActivityDetails(ctx, input.ActivityID)
		var upstream *garmin.HTTPError
		if errors.As(err, &upstream) && upstream.StatusCode == http.StatusNotFound {
			err = garmin.ErrNoData
		}
		return nil, ActivityDetailsOutput{ActivityID: input.ActivityID, Data: data}, publicError(err)
	})
}
