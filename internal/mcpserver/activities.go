package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type ActivitySearchInput struct {
	StartDate string `json:"start_date" jsonschema:"Inclusive earliest local activity start date in YYYY-MM-DD format; maximum 366 dates per request"`
	EndDate   string `json:"end_date" jsonschema:"Inclusive latest local activity start date in YYYY-MM-DD format"`
	Start     *int   `json:"start,omitempty" jsonschema:"Zero-based activity offset; defaults to 0; maximum 2147483548"`
	Limit     *int   `json:"limit,omitempty" jsonschema:"Page size from 1 to 99; defaults to 20; local limit, not a documented Garmin maximum"`
}

type ActivitySearchOutput struct {
	StartDate              string            `json:"start_date"`
	EndDate                string            `json:"end_date"`
	Start                  int               `json:"start"`
	Limit                  int               `json:"limit"`
	Data                   []garmin.Activity `json:"data"`
	NextStart              *int              `json:"next_start,omitempty"`
	PaginationLimitReached bool              `json:"pagination_limit_reached,omitempty"`
}

func addActivitySearchTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_activities",
		Description: "Read one cached page of Garmin activity summaries over 1 to 366 inclusive local calendar dates. Defaults: start=0, limit=20; local page limit 99. Sorted by local start descending; child activities excluded. Distances/elevation are meters, durations seconds, speeds m/s, energy kcal, heart rate bpm and power watts. Missing measurements are unavailable, not zero. Retains activity IDs, local start times, type keys and selected numeric measurements; excludes GPS, owner profiles, names, comments and other free text. Follow next_start until an empty page; a short nonempty page does not prove completion. Offset pagination is not a snapshot: changes can cause duplicates or omissions. No automatic import or medical interpretation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input ActivitySearchInput) (*mcp.CallToolResult, ActivitySearchOutput, error) {
		q := garmin.ActivitySearch{StartDate: input.StartDate, EndDate: input.EndDate, Limit: 20}
		if input.Start != nil {
			q.Start = *input.Start
		}
		if input.Limit != nil {
			q.Limit = *input.Limit
		}
		if err := q.Validate(); err != nil {
			return nil, ActivitySearchOutput{}, err
		}
		data, err := reader.SearchActivities(ctx, q)
		if err != nil {
			return nil, ActivitySearchOutput{}, publicError(err)
		}
		if data == nil {
			data = []garmin.Activity{}
		}
		output := ActivitySearchOutput{StartDate: q.StartDate, EndDate: q.EndDate, Start: q.Start, Limit: q.Limit, Data: data}
		if len(data) > 0 {
			next := q.Start + len(data)
			if next <= garmin.MaxActivityOffset {
				output.NextStart = &next
			} else {
				output.PaginationLimitReached = true
			}
		}
		return nil, output, nil
	})
}
