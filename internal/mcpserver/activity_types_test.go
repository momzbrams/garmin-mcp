package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// Shared SDK session covers real client/cache on HTTP and subprocess STDIO.
func exerciseActivityTypes(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for range 2 {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_types", Arguments: map[string]any{}})
		if err != nil || result.IsError {
			t.Fatalf("catalogue call failed: %+v %v", result, err)
		}
		body, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var output ActivityTypesOutput
		if json.Unmarshal(body, &output) != nil || len(output.Data) != 3 || output.Data[0].Key != "cycling" || output.Data[0].Parent != nil || output.Data[1].Key != "gravel_cycling" || output.Data[1].Parent == nil || *output.Data[1].Parent != "cycling" || output.Data[2].Key != "running" || output.Data[2].Parent != nil {
			t.Fatalf("catalogue hierarchy/order changed: %s", body)
		}
		complete, _ := json.Marshal(result)
		for _, word := range []string{"private-name", "displayName", "gps", "latitude", "userProfile"} {
			if strings.Contains(string(complete), word) {
				t.Fatalf("unfiltered catalogue: %s", complete)
			}
		}
	}
	for _, args := range []map[string]any{{"date": "2026-12-01"}, {"activity_id": 123}, {"gps": map[string]any{"latitude": 45}}} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_types", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("unexpected catalogue parameter accepted: %v", args)
		}
	}
}

type catalogueTestReader struct {
	HealthReader
	data  []garmin.SimpleActivityType
	err   error
	calls atomic.Int32
}

func (r *catalogueTestReader) ActivityTypes(context.Context) ([]garmin.SimpleActivityType, error) {
	r.calls.Add(1)
	return r.data, r.err
}

func TestActivityTypesMCPEmptyAndSanitizedErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		message string
	}{
		{"empty", nil, ""}, {"missing", garmin.ErrNoData, "no data available"}, {"forbidden", &garmin.HTTPError{StatusCode: 403}, "authorization failed"}, {"rate limited", &garmin.HTTPError{StatusCode: 429}, "rate limit reached"}, {"invalid response", garmin.ErrInvalidResponse, "data unavailable"}, {"private dependency", errors.New("private-upstream-secret"), "data unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := &catalogueTestReader{err: tc.err}
			server := httptest.NewServer(LocalHTTPHandler(New(reader)))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			client := mcp.NewClient(&mcp.Implementation{Name: "catalogue-test", Version: "1"}, nil)
			session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL, HTTPClient: server.Client()}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_types"})
			if err != nil || result.IsError != (tc.err != nil) || reader.calls.Load() != 1 {
				t.Fatalf("unexpected catalogue result: %+v %v", result, err)
			}
			complete, _ := json.Marshal(result)
			if strings.Contains(string(complete), "private-upstream-secret") {
				t.Fatal("private dependency error leaked")
			}
			if tc.err != nil {
				if !strings.Contains(string(complete), tc.message) {
					t.Fatalf("wrong public error: %s", complete)
				}
			} else {
				body, _ := json.Marshal(result.StructuredContent)
				if string(body) != `{"data":[]}` {
					t.Fatalf("empty catalogue not preserved: %s", body)
				}
			}
		})
	}
}
