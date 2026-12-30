package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type fixtureTransport struct {
	base   http.RoundTripper
	target *url.URL
}

func (rt fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "personal.connectapi.garmin.com" {
		return nil, errors.New("unexpected network destination")
	}
	copy := req.Clone(req.Context())
	copy.URL.Scheme, copy.URL.Host = rt.target.Scheme, rt.target.Host
	return rt.base.RoundTrip(copy)
}

// Use the real Garmin client and cache, redirecting only the transport in tests.
// No production endpoint override or test credential is added to the executable.
func fixtureClient(t *testing.T) (*garmin.Client, *atomic.Int64) {
	t.Helper()
	var reads atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if r.Header.Get("Authorization") != "ApiKey synthetic-key" {
				t.Error("unexpected synthetic authentication")
			}
			payload := fmt.Sprintf(`{"exp":%d}`, time.Now().Add(time.Hour).Unix())
			fmt.Fprint(w, "e30."+base64.RawURLEncoding.EncodeToString([]byte(payload))+".fixture")
			return
		}
		reads.Add(1)
		if r.URL.Path == "/activity-service/activity/activityTypes/simple" {
			if r.URL.RawQuery != "" {
				t.Error("unexpected catalogue query")
			}
			fmt.Fprint(w, `[{"key":"cycling","parent":null,"displayName":"private-name","gps":{"latitude":45}},{"key":"gravel_cycling","parent":"cycling","userProfileId":123},{"key":"running"}]`)
			return
		}
		if serveWorkoutFixture(t, w, r) {
			return
		}
		if serveDetailFixture(t, w, r) {
			return
		}
		date := r.URL.Query().Get("calendarDate")
		if date == "" {
			date = r.URL.Query().Get("date")
		}
		if date == "" {
			date = r.URL.Query().Get("startDate")
		}
		if strings.HasPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/") {
			date = strings.TrimPrefix(r.URL.Path, "/wellness-service/wellness/daily/spo2acclimation/")
			if r.URL.RawQuery != "" {
				t.Error("unexpected SpO2 query")
			}
		}
		if strings.HasPrefix(r.URL.Path, "/hrv-service/hrv/") {
			date = strings.TrimPrefix(r.URL.Path, "/hrv-service/hrv/")
			if r.URL.RawQuery != "" {
				t.Error("unexpected HRV query")
			}
		}
		if strings.HasPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/") {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/metrics-service/metrics/maxmet/daily/"), "/")
			if len(parts) != 2 || r.URL.RawQuery != "" {
				t.Error("incorrect VO2 max request")
				w.WriteHeader(400)
				return
			}
			date = parts[0]
			if date == "2026-12-28" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if date == "2026-11-01" {
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprintf(w, `[{"generic":{"calendarDate":%q,"vo2MaxValue":0,"vo2MaxPreciseValue":42.75,"userProfileId":123},"cycling":{"calendarDate":%q,"vo2MaxValue":50},"gps":{"latitude":45},"displayName":"private","timestampGMT":123}`, date, date)
			if date != parts[1] {
				fmt.Fprintf(w, `,{"rowing":{"calendarDate":%q,"vo2MaxValue":38.5}}]`, parts[1])
			} else {
				fmt.Fprint(w, "]")
			}
			return
		}
		if strings.HasPrefix(r.URL.Path, "/usersummary-service/stats/stress/daily/") {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/usersummary-service/stats/stress/daily/"), "/")
			if len(parts) != 2 || r.URL.RawQuery != "" {
				t.Error("incorrect stress request")
				w.WriteHeader(400)
				return
			}
			date = parts[0]
			if date == "2026-12-28" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if date == "2026-11-01" {
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprintf(w, `[{"calendarDate":%q,"values":{"overallStressLevel":0,"highStressDuration":123.5,"latitude":45,"private":"fixture"},"gps":{"longitude":-73},"userProfileId":123}`, date)
			if date != parts[1] {
				fmt.Fprintf(w, `,{"calendarDate":%q,"values":{"restStressDuration":456}}]`, parts[1])
			} else {
				fmt.Fprint(w, "]")
			}
			return
		}
		if strings.HasPrefix(r.URL.Path, "/weight-service/weight/all/") {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/weight-service/weight/all/"), "/")
			if len(parts) != 2 || r.URL.RawQuery != "" {
				t.Error("incorrect weight request")
				w.WriteHeader(400)
				return
			}
			date = parts[0]
			if date == "2026-12-28" {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if date == "2026-11-01" {
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprintf(w, `[{"calendarDate":%q,"weight":0,"timestampGMT":123,"date":123,"gps":{"latitude":45},"userProfileId":123,"displayName":"private"}`, date)
			if date != parts[1] {
				fmt.Fprintf(w, `,{"calendarDate":%q}]`, parts[1])
			} else {
				fmt.Fprint(w, "]")
			}
			return
		}
		switch date {
		case "2026-12-28":
			w.WriteHeader(http.StatusNoContent)
			return
		case "2026-12-27":
			w.Header().Set("Retry-After", "999")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, "private upstream body")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/activitylist-service/activities/search/activities":
			query := r.URL.Query()
			start, _ := strconv.Atoi(query.Get("start"))
			limit, _ := strconv.Atoi(query.Get("limit"))
			if len(query) != 7 || query.Get("endDate") == "" || query.Get("sortBy") != "startLocal" || query.Get("sortOrder") != "desc" || query.Get("excludeChildren") != "true" {
				t.Error("incorrect activity search query")
			}
			count := min(limit, 3-start)
			if start == garmin.MaxActivityOffset {
				count = 1
			}
			if date == "2026-11-01" {
				count = 0
			}
			fmt.Fprint(w, "[")
			for i := 0; i < count; i++ {
				if i > 0 {
					fmt.Fprint(w, ",")
				}
				fmt.Fprintf(w, `{"activityId":%d,"startTimeLocal":%q,"activityType":{"typeId":1,"typeKey":"running","parentTypeId":17,"label":"private"},"distance":5000.5,"duration":1800.25,"calories":0,"averageHR":140.5,"maxPower":null,"steps":6000,"startLatitude":45,"endLongitude":-73,"ownerId":123,"activityName":"private","description":"private","locationName":"private","comments":[{"text":"private"}],"gps":{"latitude":45},"startTimeGMT":"private-time","polyline":"private"}`, 100+start+i, date+" 23:59:59")
			}
			fmt.Fprint(w, "]")
		case "/usersummary-service/usersummary/daily":
			if strings.HasPrefix(date, "2027-06-") || strings.HasPrefix(date, "2028-02-") && date > "2028-02-03" {
				if date == "2027-06-02" || date == "2028-02-04" {
					fmt.Fprint(w, "null")
				} else {
					w.WriteHeader(http.StatusNoContent)
				}
				return
			}
			if date == "2028-02-01" {
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":1000,"dailyStepGoal":8000,"totalKilocalories":2000.5,"activeKilocalories":500.125,"bmrKilocalories":1500.375,"gps":{"latitude":45},"displayName":"private fixture"}`, date)
				return
			}
			if date == "2028-02-03" {
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":null,"activeKilocalories":250.125}`, date)
				return
			}
			if strings.HasPrefix(date, "2027-02-") || date == "2028-02-02" {
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0,"dailyStepGoal":0,"totalKilocalories":0,"activeKilocalories":0,"bmrKilocalories":0,"gps":{"latitude":45},"displayName":"private fixture"}`, date)
				return
			}
			if date >= "2026-10-12" && date <= "2026-10-18" {
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":0,"dailyStepGoal":0,"totalKilocalories":0,"activeKilocalories":0,"bmrKilocalories":0,"gps":{"latitude":45},"displayName":"private fixture"}`, date)
				return
			}
			if date >= "2026-10-05" && date <= "2026-10-11" {
				if date == "2026-10-06" {
					fmt.Fprint(w, "null")
				} else {
					w.WriteHeader(http.StatusNoContent)
				}
				return
			}
			if date == "2026-12-30" {
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":8642,"dailyStepGoal":8000,"totalKilocalories":2500.625,"activeKilocalories":250.0625,"bmrKilocalories":2250.5625,"gps":{"latitude":45},"userProfileId":123,"displayName":"private fixture"}`, date)
				return
			}
			if date == "2026-11-01" {
				fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":null}`, date)
				return
			}
			fmt.Fprintf(w, `{"calendarDate":%q,"totalSteps":4321,"dailyStepGoal":10000,"totalKilocalories":2000.5,"activeKilocalories":500.125,"bmrKilocalories":1500.375,"latitude":45,"displayName":"private fixture"}`, date)
		case "/wellness-service/wellness/bodyBattery/reports/daily":
			end := r.URL.Query().Get("endDate")
			if end == "" || r.URL.Query().Has("chunks") {
				t.Error("incorrect Body Battery query")
			}
			if date == "2026-11-01" {
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprintf(w, `[{"date":%q,"charged":0,"drained":25,"gps":{"latitude":45},"bodyBatteryActivityEvent":[{"shortFeedback":"private"}]}`, date)
			if date != end {
				fmt.Fprintf(w, `,{"date":%q}]`, end)
			} else {
				fmt.Fprint(w, "]")
			}
		case "/wellness-service/wellness/daily/spo2acclimation/" + date:
			fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":97.25,"lowestSpO2":0,"lastSevenDaysAvgSpO2":96.75,"latestSpO2":98,"avgSleepSpO2":95.5,"avgTomorrowSleepSpO2":null,"spO2SingleValues":[[123,98]],"spO2SingleValuesDescriptorList":[{"key":"private"}],"spO2HourlyAverages":[[123,98]],"spO2HourlyAveragesDescriptorList":[{"key":"private"}],"monitoringEnvironmentValues":[[123,1]],"monitoringEnvironmentValuesDescriptorList":[{"key":"private"}],"gps":{"latitude":45},"userProfilePK":123,"latestSpO2TimestampGMT":"private-time"}`, date)
		case "/wellness-service/wellness/dailyHeartRate":
			if r.URL.Query().Get("date") != date || len(r.URL.Query()) != 1 {
				t.Error("incorrect heart rate query")
			}
			fmt.Fprintf(w, `{"calendarDate":{"localDate":%q,"date":"private-time"},"maxHeartRate":180,"minHeartRate":0,"restingHeartRate":55,"lastSevenDaysAvgRestingHeartRate":56,"abnormalHrThresholdValue":120,"lowAbnormalHrThresholdValue":null,"heartRateValues":[[123,55]],"abnormalHRValuesArray":[[123,180]],"heartRateValueDescriptors":[{"key":"private"}],"gps":{"latitude":45},"userProfilePK":123,"startTimestampGMT":{"date":"private-time"}}`, date)
		case "/sleep-service/sleep/dailySleep":
			fmt.Fprintf(w, `{"calendarDate":%q,"sleepTimeSeconds":28800,"gps":{"longitude":-73}}`, date)
		case "/sleep-service/sleep/dailySleepSummariesByDate":
			end := r.URL.Query().Get("endDate")
			if end == "" || r.URL.Query().Get("startDate") == "" {
				t.Error("missing inclusive range query parameters")
			}
			if date == "2026-11-01" {
				fmt.Fprint(w, "[]")
				return
			}
			fmt.Fprintf(w, `[{"calendarDate":%q,"sleepTimeSeconds":0,"gps":{"latitude":45},"displayName":"private fixture"}`, date)
			if date != end {
				fmt.Fprintf(w, `,{"calendarDate":%q,"deepSleepSeconds":3600}]`, end)
			} else {
				fmt.Fprint(w, "]")
			}
		default:
			if strings.HasPrefix(r.URL.Path, "/hrv-service/hrv/") {
				fmt.Fprintf(w, `{"hrvSummary":{"calendarDate":%q,"lastNightAvg":0,"weeklyAvg":42,"baseline":{"balancedLow":30,"balancedUpper":60},"feedbackPhrase":"private fixture"},"userProfilePk":123,"hrvReadings":[{"hrvValue":42}],"gps":{"latitude":45}}`, date)
				return
			}
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(upstream.Close)
	target, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	original := http.DefaultTransport
	http.DefaultTransport = fixtureTransport{base: original, target: target}
	t.Cleanup(func() { http.DefaultTransport = original })
	client, err := garmin.NewClient(garmin.Config{
		APIKey: "synthetic-key", CacheDir: t.TempDir(),
		MinInterval: time.Nanosecond, OperationTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client, &reads
}

func exerciseSession(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	init := session.InitializeResult()
	if init == nil || init.ServerInfo.Name != "garmin-mcp" || init.ProtocolVersion == "" || init.Capabilities.Tools == nil {
		t.Fatalf("missing initialized server identity or capabilities: %+v", init)
	}
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 28 {
		t.Fatalf("got %d tools", len(list.Tools))
	}
	found := map[string]bool{}
	for _, tool := range list.Tools {
		found[tool.Name] = true
		if tool.InputSchema == nil || tool.OutputSchema == nil || tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Fatalf("missing schemas/annotations for %s", tool.Name)
		}
	}
	if !found["compare_daily_activity"] {
		t.Fatal("daily comparison tool missing")
	}
	if !found["analyze_weekly_activity"] {
		t.Fatal("weekly analysis tool missing")
	}
	if !found["compare_weekly_activity"] {
		t.Fatal("weekly comparison tool missing")
	}
	if !found["analyze_sleep_period"] || !found["compare_sleep_periods"] {
		t.Fatal("sleep analysis tools missing")
	}
	for _, name := range []string{"analyze_health_period", "compare_health_periods", "analyze_sport_period", "compare_sport_periods"} {
		if !found[name] {
			t.Fatalf("period tool %s missing", name)
		}
	}
	if !found["analyze_yearly_activity"] {
		t.Fatal("yearly analysis tool missing")
	}
	if !found["compare_yearly_activity"] {
		t.Fatal("yearly comparison tool missing")
	}
	if !found["compare_monthly_activity"] {
		t.Fatal("monthly comparison tool not found")
	}
	if !found["analyze_monthly_activity"] {
		t.Fatal("monthly analysis tool missing")
	}
	if !found["get_daily_summary"] || !found["get_daily_sleep"] || !found["get_sleep_summaries"] || !found["get_daily_hrv"] || !found["get_body_battery_reports"] || !found["get_weight_entries"] || !found["get_vo2_max_summaries"] || !found["get_stress_summaries"] || !found["get_daily_heart_rate"] || !found["get_daily_spo2"] || !found["search_activities"] || !found["get_activity_details"] || !found["get_activity_types"] || !found["get_activity_workouts"] || !found["analyze_daily_activity"] {
		t.Fatalf("unexpected tools: %v", found)
	}
	for _, tc := range []struct {
		tool, field string
		value       int
	}{
		{"get_daily_summary", "totalSteps", 4321},
		{"get_daily_sleep", "sleepTimeSeconds", 28800},
	} {
		for range 2 { // Second invocation must reuse the persistent cache.
			result, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name: tc.tool, Arguments: map[string]any{"date": "2026-12-29"},
			})
			if err != nil || result.IsError {
				t.Fatalf("call %s: result=%+v err=%v", tc.tool, result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var output struct {
				Date string         `json:"date"`
				Data map[string]any `json:"data"`
			}
			if json.Unmarshal(body, &output) != nil || output.Date != "2026-12-29" || output.Data[tc.field] != float64(tc.value) {
				t.Fatalf("unexpected structured output: %s", body)
			}
			if strings.Contains(string(body), "latitude") || strings.Contains(string(body), "gps") || strings.Contains(string(body), "private") {
				t.Fatalf("unfiltered output: %s", body)
			}
		}
	}
	exerciseDailyActivityAnalysis(t, ctx, session)
	exerciseDailyActivityComparison(t, ctx, session)
	exerciseWeeklyActivityAnalysis(t, ctx, session)
	exerciseWeeklyActivityComparison(t, ctx, session)
	exerciseMonthlyActivityAnalysis(t, ctx, session)
	exerciseMonthlyActivityComparison(t, ctx, session)
	exerciseYearlyActivityComparison(t, ctx, session)
	exerciseYearlyActivityAnalysis(t, ctx, session)
	exerciseDailyHRV(t, ctx, session)
	exerciseDailyHeartRate(t, ctx, session)
	exerciseDailySpO2(t, ctx, session)
	exerciseSearchActivities(t, ctx, session)
	exerciseActivityDetails(t, ctx, session)
	exerciseActivityTypes(t, ctx, session)
	exerciseActivityWorkouts(t, ctx, session)
	exerciseSleepSummaries(t, ctx, session)
	exerciseSleepAnalysis(t, ctx, session)
	exerciseBodyBatteryReports(t, ctx, session)
	exerciseWeightEntries(t, ctx, session)
	exerciseVO2MaxSummaries(t, ctx, session)
	exerciseStressSummaries(t, ctx, session)
	for _, args := range []map[string]any{
		{}, {"date": "2026-02-30"}, {"date": "2026-12-29T00:00:00Z"}, {"date": 42},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_daily_summary", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid arguments accepted: %v", args)
		}
	}
	for _, date := range []string{"2026-12-28", "2026-12-27"} {
		for _, tool := range []string{"get_daily_summary", "get_daily_hrv", "get_daily_heart_rate", "get_daily_spo2"} {
			result, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name: tool, Arguments: map[string]any{"date": date},
			})
			if err != nil || !result.IsError {
				t.Fatalf("expected tool error for %s, got %+v %v", date, result, err)
			}
			body, _ := json.Marshal(result)
			if strings.Contains(string(body), "private") || strings.Contains(string(body), "synthetic-key") {
				t.Fatalf("sensitive error: %s", body)
			}
		}
	}
	limited, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_activities", Arguments: map[string]any{"start_date": "2026-12-27", "end_date": "2026-12-27"}})
	if err != nil || !limited.IsError {
		t.Fatal("expected activity rate limit tool error")
	}
	limitedBody, _ := json.Marshal(limited)
	if strings.Contains(string(limitedBody), "private") || strings.Contains(string(limitedBody), "synthetic-key") {
		t.Fatal("activity rate limit leaked private data")
	}
	detailLimited, detailErr := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_details", Arguments: map[string]any{"activity_id": 429}})
	if detailErr != nil || !detailLimited.IsError {
		t.Fatal("expected detail rate limit error")
	}
	detailBody, _ := json.Marshal(detailLimited)
	if strings.Contains(string(detailBody), "private") || strings.Contains(string(detailBody), "synthetic-key") {
		t.Fatal("private detail error leaked")
	}
	workoutLimited, workoutErr := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_workouts", Arguments: map[string]any{"activity_id": 429}})
	if workoutErr != nil || !workoutLimited.IsError {
		t.Fatal("expected workout rate limit error")
	}
	workoutBody, _ := json.Marshal(workoutLimited)
	if strings.Contains(string(workoutBody), "private-workout") || strings.Contains(string(workoutBody), "synthetic-key") {
		t.Fatal("workout error leaked private data")
	}
	if result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "unknown"}); err == nil && !result.IsError {
		t.Fatal("unknown tool accepted")
	}
}

// The final rate-limited cases consume several fixture operation deadlines.
// Allow time for those cases plus real cache and protocol work on slower hosts.
const transportTestTimeout = 30 * time.Second

func TestHTTPIntegration(t *testing.T) {
	reader, reads := fixtureClient(t)
	mux := http.NewServeMux()
	mux.Handle("/mcp", LocalHTTPHandler(New(reader)))
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), transportTestTimeout)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "1"}, nil)
	// Do not redirect MCP HTTP requests via the Garmin-only fixture transport.
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: http.DefaultTransport.(fixtureTransport).base},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	exerciseSession(t, ctx, session)
	if reads.Load() != 480 { // Previous 204 reads plus 276 uncovered 2027 dates; repeated yearly anchors reuse daily cache keys.
		t.Fatalf("upstream reads=%d; cache or validation failed", reads.Load())
	}
}

func exerciseDailyHRV(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for range 2 {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_daily_hrv", Arguments: map[string]any{"date": "2026-12-29"}})
		if err != nil || result.IsError {
			t.Fatalf("HRV call failed: %+v %v", result, err)
		}
		body, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var output HRVOutput
		if json.Unmarshal(body, &output) != nil || output.Date != "2026-12-29" || output.Data == nil || output.Data.Summary == nil {
			t.Fatalf("unexpected HRV output: %s", body)
		}
		summary := output.Data.Summary
		if summary.CalendarDate != output.Date || summary.LastNightAverage == nil || *summary.LastNightAverage != 0 || summary.WeeklyAverage == nil || *summary.WeeklyAverage != 42 || summary.LastNight5MinHigh != nil || summary.Baseline == nil || summary.Baseline.BalancedLow == nil || *summary.Baseline.BalancedLow != 30 {
			t.Fatalf("HRV values lost: %s", body)
		}
		for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "hrvReadings", "feedbackPhrase"} {
			if strings.Contains(string(body), excluded) {
				t.Fatalf("unfiltered HRV output: %s", body)
			}
		}
	}
	for _, args := range []map[string]any{{}, {"date": "2026-02-29"}, {"date": "../profile"}, {"date": 42}} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_daily_hrv", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid HRV arguments accepted: %v", args)
		}
	}
}

func exerciseSleepSummaries(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, dates := range [][2]string{
		{"2026-12-29", "2026-12-29"},
		{"2026-12-01", "2026-12-31"},
		{"2024-02-01", "2024-03-02"},
		{"2026-12-15", "2027-01-14"},
		{"2026-11-01", "2026-11-01"},
	} {
		for range 2 { // Verify exact-range caching, including empty datasets.
			result, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name: "get_sleep_summaries", Arguments: map[string]any{"start_date": dates[0], "end_date": dates[1]},
			})
			if err != nil || result.IsError {
				t.Fatalf("range %v: result=%+v err=%v", dates, result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var output SleepSummariesOutput
			if json.Unmarshal(body, &output) != nil || output.StartDate != dates[0] || output.EndDate != dates[1] || output.Data == nil {
				t.Fatalf("unexpected range output: %s", body)
			}
			if dates[0] == "2026-11-01" {
				if len(output.Data) != 0 {
					t.Fatal("empty range fabricated measurements")
				}
			} else {
				if len(output.Data) == 0 || output.Data[0].CalendarDate != dates[0] || output.Data[0].SleepTimeSeconds == nil || *output.Data[0].SleepTimeSeconds != 0 {
					t.Fatalf("missing first date or measured zero: %s", body)
				}
				if dates[0] != dates[1] && (len(output.Data) != 2 || output.Data[1].CalendarDate != dates[1] || output.Data[1].SleepTimeSeconds != nil) {
					t.Fatalf("sparse range or absent measurement changed: %s", body)
				}
			}
			if strings.Contains(string(body), "gps") || strings.Contains(string(body), "latitude") || strings.Contains(string(body), "private") || strings.Contains(string(body), "displayName") {
				t.Fatalf("unfiltered range output: %s", body)
			}
		}
	}
	for _, args := range []map[string]any{
		{}, {"start_date": "2026-12-01"}, {"end_date": "2026-12-01"},
		{"start_date": 42, "end_date": "2026-12-01"},
		{"start_date": "2026-12-01", "end_date": nil},
		{"start_date": "2026-02-29", "end_date": "2026-03-01"},
		{"start_date": "2026-12-01T00:00:00Z", "end_date": "2026-12-02"},
		{"start_date": "2026-12-02", "end_date": "2026-12-01"},
		{"start_date": "2026-12-01", "end_date": "2027-01-01"},
		{"start_date": "2024-02-01", "end_date": "2024-03-03"},
		{"start_date": "0001-01-01", "end_date": "9999-12-31"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_sleep_summaries", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid range accepted: %v", args)
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_sleep_summaries", Arguments: map[string]any{"start_date": "2026-12-28", "end_date": "2026-12-28"},
	})
	if err != nil || !result.IsError {
		t.Fatalf("missing range data should be a tool error: %+v %v", result, err)
	}
}

func exerciseBodyBatteryReports(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, dates := range [][2]string{
		{"2026-12-29", "2026-12-29"},
		{"2026-12-01", "2026-12-31"},
		{"2024-02-01", "2024-03-02"},
		{"2026-12-15", "2027-01-14"},
		{"2026-11-01", "2026-11-01"},
	} {
		for range 2 { // Verify exact-range caching, including empty datasets.
			result, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name: "get_body_battery_reports", Arguments: map[string]any{"start_date": dates[0], "end_date": dates[1]},
			})
			if err != nil || result.IsError {
				t.Fatalf("range %v: result=%+v err=%v", dates, result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var output BodyBatteryReportsOutput
			if json.Unmarshal(body, &output) != nil || output.StartDate != dates[0] || output.EndDate != dates[1] || output.Data == nil {
				t.Fatalf("unexpected range output: %s", body)
			}
			if dates[0] == "2026-11-01" {
				if len(output.Data) != 0 {
					t.Fatal("empty range fabricated measurements")
				}
			} else {
				if len(output.Data) == 0 || output.Data[0].Date != dates[0] || output.Data[0].Charged == nil || *output.Data[0].Charged != 0 {
					t.Fatalf("missing first date or measured zero: %s", body)
				}
				if dates[0] != dates[1] && (len(output.Data) != 2 || output.Data[1].Date != dates[1] || output.Data[1].Charged != nil) {
					t.Fatalf("sparse range or absent measurement changed: %s", body)
				}
			}
			if strings.Contains(string(body), "gps") || strings.Contains(string(body), "latitude") || strings.Contains(string(body), "private") || strings.Contains(string(body), "displayName") {
				t.Fatalf("unfiltered range output: %s", body)
			}
		}
	}
	for _, args := range []map[string]any{
		{}, {"start_date": "2026-12-01"}, {"end_date": "2026-12-01"},
		{"start_date": 42, "end_date": "2026-12-01"},
		{"start_date": "2026-12-01", "end_date": nil},
		{"start_date": "2026-02-29", "end_date": "2026-03-01"},
		{"start_date": "2026-12-01T00:00:00Z", "end_date": "2026-12-02"},
		{"start_date": "2026-12-02", "end_date": "2026-12-01"},
		{"start_date": "2026-12-01", "end_date": "2027-01-01"},
		{"start_date": "2024-02-01", "end_date": "2024-03-03"},
		{"start_date": "0001-01-01", "end_date": "9999-12-31"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_body_battery_reports", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid range accepted: %v", args)
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_body_battery_reports", Arguments: map[string]any{"start_date": "2026-12-28", "end_date": "2026-12-28"},
	})
	if err != nil || !result.IsError {
		t.Fatalf("missing range data should be a tool error: %+v %v", result, err)
	}
}

func exerciseWeightEntries(t *testing.T, ctx context.Context, session *mcp.ClientSession) {
	t.Helper()
	for _, dates := range [][2]string{
		{"2026-12-29", "2026-12-29"},
		{"2026-01-01", "2026-12-30"},
		{"2024-01-01", "2024-12-29"},
		{"2026-12-15", "2027-12-13"},
		{"2026-11-01", "2026-11-01"},
	} {
		for range 2 { // Verify exact-range caching, including empty datasets.
			result, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name: "get_weight_entries", Arguments: map[string]any{"start_date": dates[0], "end_date": dates[1]},
			})
			if err != nil || result.IsError {
				t.Fatalf("range %v: result=%+v err=%v", dates, result, err)
			}
			body, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			var output WeightEntriesOutput
			if json.Unmarshal(body, &output) != nil || output.StartDate != dates[0] || output.EndDate != dates[1] || output.Data == nil {
				t.Fatalf("unexpected range output: %s", body)
			}
			if dates[0] == "2026-11-01" {
				if len(output.Data) != 0 {
					t.Fatal("empty range fabricated measurements")
				}
			} else {
				if len(output.Data) == 0 || output.Data[0].CalendarDate != dates[0] || output.Data[0].Weight == nil || *output.Data[0].Weight != 0 {
					t.Fatalf("missing first date or measured zero: %s", body)
				}
				if dates[0] != dates[1] && (len(output.Data) != 2 || output.Data[1].CalendarDate != dates[1] || output.Data[1].Weight != nil) {
					t.Fatalf("sparse range or absent measurement changed: %s", body)
				}
			}
			if strings.Contains(string(body), "gps") || strings.Contains(string(body), "latitude") || strings.Contains(string(body), "private") || strings.Contains(string(body), "displayName") || strings.Contains(string(body), "timestampGMT") || strings.Contains(string(body), `"date"`) {
				t.Fatalf("unfiltered range output: %s", body)
			}
		}
	}
	for _, args := range []map[string]any{
		{}, {"start_date": "2026-12-01"}, {"end_date": "2026-12-01"},
		{"start_date": 42, "end_date": "2026-12-01"},
		{"start_date": "2026-12-01", "end_date": nil},
		{"start_date": "2026-02-29", "end_date": "2026-03-01"},
		{"start_date": "2026-12-01T00:00:00Z", "end_date": "2026-12-02"},
		{"start_date": "2026-12-02", "end_date": "2026-12-01"},
		{"start_date": "2026-01-01", "end_date": "2026-12-31"},
		{"start_date": "2024-01-01", "end_date": "2024-12-30"},
		{"start_date": "0001-01-01", "end_date": "9999-12-31"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_weight_entries", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("invalid range accepted: %v", args)
		}
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_weight_entries", Arguments: map[string]any{"start_date": "2026-12-28", "end_date": "2026-12-28"},
	})
	if err != nil || !result.IsError {
		t.Fatalf("missing range data should be a tool error: %+v %v", result, err)
	}
}

func TestSTDIOIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), transportTestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSTDIOHelper$")
	cmd.Env = append(os.Environ(), "GARMIN_MCP_STDIO_HELPER=1")
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	exerciseSession(t, ctx, session)
}

func TestSTDIOHelper(t *testing.T) {
	if os.Getenv("GARMIN_MCP_STDIO_HELPER") != "1" {
		return
	}
	reader, _ := fixtureClient(t)
	if err := New(reader).Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		t.Fatal("STDIO server failed")
	}
}

func TestLocalHTTPGuards(t *testing.T) {
	handler := LocalHTTPHandler(New(nil)) // Rejected requests cannot reach tools.
	for _, tc := range []struct{ host, origin string }{
		{"attacker.example", ""},
		{"127.0.0.1:8080", "https://attacker.example"},
		{"localhost:8080", "null"},
	} {
		req := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/mcp", strings.NewReader("{}"))
		req.Header.Set("Origin", tc.origin)
		result := httptest.NewRecorder()
		handler.ServeHTTP(result, req)
		if result.Code != http.StatusForbidden {
			t.Fatalf("%+v: got %d", tc, result.Code)
		}
	}
}

func TestPublicError(t *testing.T) {
	for _, err := range []error{
		garmin.ErrNoData, garmin.ErrCacheIO, garmin.ErrCacheUnsafe,
		context.Canceled, context.DeadlineExceeded,
		&garmin.HTTPError{StatusCode: 401}, &garmin.HTTPError{StatusCode: 403},
		&garmin.HTTPError{StatusCode: 500}, errors.New("private secret URL"),
	} {
		result := publicError(err)
		if result == nil || strings.Contains(result.Error(), "private secret") {
			t.Fatalf("unsafe error for %T", err)
		}
	}
}
