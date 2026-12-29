package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type ActivityTypesInput struct{}

type ActivityTypesOutput struct {
	Data []garmin.SimpleActivityType `json:"data"`
}

func addActivityTypesTool(server *mcp.Server, reader HealthReader) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_activity_types",
		Description: "Read Garmin's supported activity type catalogue with no parameters. Returns key and optional parent machine keys in Garmin's order; parent types have no parent. Missing/null fields remain unavailable. Keys are locally limited to 64 lowercase ASCII letters, digits and underscores, starting with a letter; at most 1000 entries, with larger responses rejected rather than truncated. Uses a separate persistent cache with the recent TTL. Excludes GPS, profiles, names, descriptions and unknown fields. Does not infer numeric type IDs or classify individual activities.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ ActivityTypesInput) (*mcp.CallToolResult, ActivityTypesOutput, error) {
		data, err := reader.ActivityTypes(ctx)
		if err != nil {
			return nil, ActivityTypesOutput{}, publicError(err)
		}
		if data == nil {
			data = []garmin.SimpleActivityType{}
		}
		return nil, ActivityTypesOutput{Data: data}, nil
	})
}
