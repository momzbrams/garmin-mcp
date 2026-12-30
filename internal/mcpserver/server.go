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
	DailyHRV(context.Context, string) (*garmin.HRV, error)
	DailyHeartRate(context.Context, string) (*garmin.HeartRate, error)
	DailySpO2(context.Context, string) (*garmin.SpO2, error)
	SleepSummaries(context.Context, string, string) ([]garmin.Sleep, error)
	BodyBatteryReports(context.Context, string, string) ([]garmin.BodyBatteryReport, error)
	WeightEntries(context.Context, string, string) ([]garmin.WeightEntry, error)
	VO2MaxSummaries(context.Context, string, string) ([]garmin.VO2MaxSummary, error)
	StressSummaries(context.Context, string, string) ([]garmin.StressSummary, error)
	ActivityDetails(context.Context, int64) (*garmin.ActivityDetails, error)
	ActivityWorkouts(context.Context, int64) ([]garmin.ActivityWorkout, error)
	ActivityTypes(context.Context) ([]garmin.SimpleActivityType, error)
	SearchActivities(context.Context, garmin.ActivitySearch) ([]garmin.Activity, error)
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

type HRVOutput struct {
	Date string      `json:"date"`
	Data *garmin.HRV `json:"data"`
}

type HeartRateOutput struct {
	Date string            `json:"date"`
	Data *garmin.HeartRate `json:"data"`
}

type SpO2Output struct {
	Date string       `json:"date"`
	Data *garmin.SpO2 `json:"data"`
}

type DateRangeInput struct {
	StartDate string `json:"start_date" jsonschema:"First Garmin calendar date in YYYY-MM-DD format (inclusive); maximum 31 dates per request"`
	EndDate   string `json:"end_date" jsonschema:"Last Garmin calendar date in YYYY-MM-DD format (inclusive); must not precede start_date"`
}

type SleepSummariesOutput struct {
	StartDate string         `json:"start_date"`
	EndDate   string         `json:"end_date"`
	Data      []garmin.Sleep `json:"data"`
}

type BodyBatteryReportsOutput struct {
	StartDate string                     `json:"start_date"`
	EndDate   string                     `json:"end_date"`
	Data      []garmin.BodyBatteryReport `json:"data"`
}

type WeightRangeInput struct {
	StartDate string `json:"start_date" jsonschema:"First Garmin local calendar date in YYYY-MM-DD format (inclusive); maximum 364 dates per request"`
	EndDate   string `json:"end_date" jsonschema:"Last Garmin local calendar date in YYYY-MM-DD format (inclusive); must not precede start_date"`
}

type WeightEntriesOutput struct {
	StartDate string               `json:"start_date"`
	EndDate   string               `json:"end_date"`
	Data      []garmin.WeightEntry `json:"data"`
}

type VO2MaxSummariesOutput struct {
	StartDate string                 `json:"start_date"`
	EndDate   string                 `json:"end_date"`
	Data      []garmin.VO2MaxSummary `json:"data"`
}

type StressRangeInput struct {
	StartDate string `json:"start_date" jsonschema:"First Garmin calendar date in YYYY-MM-DD format (inclusive); maximum 28 dates per request"`
	EndDate   string `json:"end_date" jsonschema:"Last Garmin calendar date in YYYY-MM-DD format (inclusive); must not precede start_date"`
}

type StressSummariesOutput struct {
	StartDate string                 `json:"start_date"`
	EndDate   string                 `json:"end_date"`
	Data      []garmin.StressSummary `json:"data"`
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
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_sleep_summaries",
		Description: "Read Garmin sleep summaries for up to 31 inclusive calendar dates, without timezone conversion. Returned dates may be sparse; absent days are unavailable, not zero. Durations are seconds, heart rate bpm, respiration breaths/minute and oxygen saturation percent. Reuses the exact-range cache when fresh; excludes GPS. Does not aggregate or diagnose sleep.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateRangeInput) (*mcp.CallToolResult, SleepSummariesOutput, error) {
		if !validDate(input.StartDate) || !validDate(input.EndDate) {
			return nil, SleepSummariesOutput{}, garmin.ErrInvalidDate
		}
		start, _ := time.Parse(time.DateOnly, input.StartDate)
		end, _ := time.Parse(time.DateOnly, input.EndDate)
		if end.Before(start) || end.After(start.AddDate(0, 0, 30)) {
			return nil, SleepSummariesOutput{}, errors.New("sleep range must contain 1 to 31 inclusive calendar dates")
		}
		data, err := reader.SleepSummaries(ctx, input.StartDate, input.EndDate)
		if data == nil && err == nil {
			data = []garmin.Sleep{}
		}
		return nil, SleepSummariesOutput{StartDate: input.StartDate, EndDate: input.EndDate, Data: data}, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_daily_hrv",
		Description: "Read selected Garmin overnight heart rate variability (HRV) summary measurements for one calendar date: weekly average, last-night average, highest five-minute average and numerical baseline. Values are returned as supplied by Garmin without conversion or medical interpretation. Missing measurements are unavailable, not zero. Uses the local cache when fresh; excludes profile identifiers, detailed readings, timestamps and feedback.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, HRVOutput, error) {
		if !validDate(input.Date) {
			return nil, HRVOutput{}, garmin.ErrInvalidDate
		}
		data, err := reader.DailyHRV(ctx, input.Date)
		return nil, HRVOutput{Date: input.Date, Data: data}, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_body_battery_reports",
		Description: "Read Garmin daily Body Battery charged and drained amounts on the 0–100 Body Battery scale for 1 to 31 inclusive calendar dates. Missing measurements and absent days are unavailable, not zero. Reuses the exact-range cache when fresh; excludes raw readings, timestamps, feedback, activity events and GPS. No timezone conversion or medical interpretation.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateRangeInput) (*mcp.CallToolResult, BodyBatteryReportsOutput, error) {
		if !validDate(input.StartDate) || !validDate(input.EndDate) {
			return nil, BodyBatteryReportsOutput{}, garmin.ErrInvalidDate
		}
		start, _ := time.Parse(time.DateOnly, input.StartDate)
		end, _ := time.Parse(time.DateOnly, input.EndDate)
		if end.Before(start) || end.After(start.AddDate(0, 0, 30)) {
			return nil, BodyBatteryReportsOutput{}, errors.New("Body Battery range must contain 1 to 31 inclusive calendar dates")
		}
		data, err := reader.BodyBatteryReports(ctx, input.StartDate, input.EndDate)
		if data == nil && err == nil {
			data = []garmin.BodyBatteryReport{}
		}
		return nil, BodyBatteryReportsOutput{StartDate: input.StartDate, EndDate: input.EndDate, Data: data}, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_weight_entries",
		Description: "Read all Garmin weight and selected body composition measurements for 1 to 364 inclusive local calendar dates. Weight is kilograms; other values are passed through without conversion or medical interpretation. Multiple entries per date are preserved. Missing measurements and absent days are unavailable, not zero. Reuses the exact-range cache; excludes epoch dates, timestamps, identifiers and GPS.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input WeightRangeInput) (*mcp.CallToolResult, WeightEntriesOutput, error) {
		if !validDate(input.StartDate) || !validDate(input.EndDate) {
			return nil, WeightEntriesOutput{}, garmin.ErrInvalidDate
		}
		start, _ := time.Parse(time.DateOnly, input.StartDate)
		end, _ := time.Parse(time.DateOnly, input.EndDate)
		if end.Before(start) || end.After(start.AddDate(0, 0, 363)) {
			return nil, WeightEntriesOutput{}, errors.New("weight range must contain 1 to 364 inclusive calendar dates")
		}
		data, err := reader.WeightEntries(ctx, input.StartDate, input.EndDate)
		if data == nil && err == nil {
			data = []garmin.WeightEntry{}
		}
		return nil, WeightEntriesOutput{StartDate: input.StartDate, EndDate: input.EndDate, Data: data}, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_vo2_max_summaries",
		Description: "Read Garmin daily VO2 max measurements grouped as generic, cycling and rowing for 1 to 31 inclusive calendar dates (local request limit). Values are returned without conversion or medical interpretation; units are unspecified in the pinned schema. Missing sports, measurements and dates are unavailable, not zero. Reuses the exact-range cache; excludes identifiers, timestamps and GPS. No timezone conversion.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateRangeInput) (*mcp.CallToolResult, VO2MaxSummariesOutput, error) {
		if !validDate(input.StartDate) || !validDate(input.EndDate) {
			return nil, VO2MaxSummariesOutput{}, garmin.ErrInvalidDate
		}
		start, _ := time.Parse(time.DateOnly, input.StartDate)
		end, _ := time.Parse(time.DateOnly, input.EndDate)
		if end.Before(start) || end.After(start.AddDate(0, 0, 30)) {
			return nil, VO2MaxSummariesOutput{}, errors.New("VO2 max range must contain 1 to 31 inclusive calendar dates")
		}
		data, err := reader.VO2MaxSummaries(ctx, input.StartDate, input.EndDate)
		if data == nil && err == nil {
			data = []garmin.VO2MaxSummary{}
		}
		return nil, VO2MaxSummariesOutput{StartDate: input.StartDate, EndDate: input.EndDate, Data: data}, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_stress_summaries",
		Description: "Read Garmin daily stress summaries for 1 to 28 inclusive calendar dates: overallStressLevel and high, medium, low and rest stress durations in seconds. Missing values and dates are unavailable, not zero. Values are returned without medical interpretation or timezone conversion. Reuses the exact-range cache; excludes arbitrary metric keys, identifiers and GPS.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input StressRangeInput) (*mcp.CallToolResult, StressSummariesOutput, error) {
		if !validDate(input.StartDate) || !validDate(input.EndDate) {
			return nil, StressSummariesOutput{}, garmin.ErrInvalidDate
		}
		start, _ := time.Parse(time.DateOnly, input.StartDate)
		end, _ := time.Parse(time.DateOnly, input.EndDate)
		if end.Before(start) || end.After(start.AddDate(0, 0, 27)) {
			return nil, StressSummariesOutput{}, errors.New("stress range must contain 1 to 28 inclusive calendar dates")
		}
		data, err := reader.StressSummaries(ctx, input.StartDate, input.EndDate)
		if data == nil && err == nil {
			data = []garmin.StressSummary{}
		}
		return nil, StressSummariesOutput{StartDate: input.StartDate, EndDate: input.EndDate, Data: data}, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_daily_heart_rate",
		Description: "Read Garmin daily heart rate minimum, maximum, resting rate, trailing seven-day average resting rate and configured high/low abnormal-rate thresholds, in bpm. Thresholds are settings, not diagnoses. Uses calendarDate.localDate without timezone conversion. Missing measurements are unavailable, not zero. Reuses the local cache; excludes raw readings, timestamps, identifiers and GPS.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, HeartRateOutput, error) {
		if !validDate(input.Date) {
			return nil, HeartRateOutput{}, garmin.ErrInvalidDate
		}
		data, err := reader.DailyHeartRate(ctx, input.Date)
		return nil, HeartRateOutput{Date: input.Date, Data: data}, publicError(err)
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        "get_daily_spo2",
		Description: "Read Garmin daily blood oxygen saturation (SpO2) measurements in percent: average, lowest, latest, trailing seven-day average, sleep average and tomorrow-sleep average as named by Garmin. Calendar dates and measurements are returned without timezone conversion or medical interpretation. Missing measurements are unavailable, not zero. Reuses the local cache; excludes raw readings, descriptors, timestamps, identifiers and GPS.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, input DateInput) (*mcp.CallToolResult, SpO2Output, error) {
		if !validDate(input.Date) {
			return nil, SpO2Output{}, garmin.ErrInvalidDate
		}
		data, err := reader.DailySpO2(ctx, input.Date)
		return nil, SpO2Output{Date: input.Date, Data: data}, publicError(err)
	})
	addActivitySearchTool(server, reader)
	addActivityDetailsTool(server, reader)
	addActivityTypesTool(server, reader)
	addActivityWorkoutsTool(server, reader)
	addDailyActivityAnalysisTool(server, reader)
	addDailyActivityComparisonTool(server, reader)
	addWeeklyActivityAnalysisTool(server, reader)
	addWeeklyActivityComparisonTool(server, reader)
	addMonthlyActivityAnalysisTool(server, reader)
	addMonthlyActivityComparisonTool(server, reader)
	addYearlyActivityComparisonTool(server, reader)
	addYearlyActivityAnalysisTool(server, reader)
	addSleepAnalysisTools(server, reader)
	addHealthAnalysisTools(server, reader)
	addSportAnalysisTools(server, reader)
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
