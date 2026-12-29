// Package mcpserver exposes read-only Garmin measurements over MCP.
package mcpserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

// HealthReader is implemented by the Garmin client, including its cache.
type HealthReader interface {
	DailySummary(context.Context, string) (*garmin.DailySummary, error)
	DailySleep(context.Context, string) (*garmin.Sleep, error)
}

type DateInput struct {
	Date string `json:"date" jsonschema:"Garmin calendar date in YYYY-MM-DD format; no timezone conversion is applied"`
}

type DailyOutput struct {
	Date string               `json:"date"`
	Data *garmin.DailySummary `json:"data"`
}

type SleepOutput struct {
	Date string        `json:"date"`
	Data *garmin.Sleep `json:"data"`
}

func New(reader HealthReader) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "garmin-mcp", Version: "0.1.0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_daily_summary",
		Description: "Read selected Garmin health measurements for one calendar date. Missing fields are unavailable, not zero. Calories are kcal, heart rate bpm and oxygen saturation percent. Uses the local cache when fresh; excludes GPS.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, DailyOutput, error) {
		if !validDate(input.Date) {
			return nil, DailyOutput{}, garmin.ErrInvalidDate
		}
		data, err := reader.DailySummary(ctx, input.Date)
		return nil, DailyOutput{Date: input.Date, Data: data}, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_daily_sleep",
		Description: "Read Garmin sleep measurements for one calendar date. Durations are seconds, heart rate bpm, respiration breaths/minute and oxygen saturation percent. Missing fields are unavailable, not zero. Uses the local cache when fresh; excludes GPS.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, SleepOutput, error) {
		if !validDate(input.Date) {
			return nil, SleepOutput{}, garmin.ErrInvalidDate
		}
		data, err := reader.DailySleep(ctx, input.Date)
		return nil, SleepOutput{Date: input.Date, Data: data}, publicError(err)
	})
	return server
}

func validDate(value string) bool {
	date, err := time.Parse(time.DateOnly, value)
	return err == nil && date.Format(time.DateOnly) == value
}

// Do not forward arbitrary dependency errors, URLs or upstream payloads to MCP.
func publicError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, garmin.ErrNoData):
		return garmin.ErrNoData
	case errors.Is(err, context.Canceled):
		return errors.New("Garmin read canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("Garmin read timed out")
	case errors.Is(err, garmin.ErrCacheIO), errors.Is(err, garmin.ErrCacheUnsafe):
		return errors.New("Garmin cache unavailable")
	}
	var upstream *garmin.HTTPError
	if errors.As(err, &upstream) {
		switch upstream.StatusCode {
		case http.StatusTooManyRequests:
			return errors.New("Garmin rate limit reached; retry later")
		case http.StatusUnauthorized, http.StatusForbidden:
			return errors.New("Garmin authorization failed; check private host configuration")
		}
	}
	return errors.New("Garmin data unavailable")
}

// LocalHTTPHandler is deliberately local-only until remote authorization exists.
// Host and Origin checks also prevent browser cross-origin access and rebinding.
func LocalHTTPHandler(server *mcp.Server) http.Handler {
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		ip, ipErr := netip.ParseAddr(host)
		if host != "localhost" && (ipErr != nil || !ip.IsLoopback()) {
			http.Error(w, "local access required", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
			http.Error(w, "origin denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		handler.ServeHTTP(w, r)
	})
}
