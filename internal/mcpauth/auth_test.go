package mcpauth

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
	"github.com/momzbrams/garmin-mcp/internal/mcpserver"
)

func validConfig() Config {
	return Config{
		ResourceURL: "https://mcp.example/mcp", IssuerURL: "https://issuer.example",
		IntrospectionURL: "https://issuer.example/introspect",
		ClientID:         "synthetic-id", ClientSecret: "synthetic-secret", OwnerSubject: "synthetic-owner",
	}
}

func TestConfiguration(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Config)
	}{
		{"http resource", func(c *Config) { c.ResourceURL = "http://mcp.example/mcp" }},
		{"resource path", func(c *Config) { c.ResourceURL = "https://mcp.example/" }},
		{"resource query", func(c *Config) { c.ResourceURL += "?token=secret" }},
		{"userinfo", func(c *Config) { c.ResourceURL = "https://user:secret@mcp.example/mcp" }},
		{"fragment", func(c *Config) { c.IssuerURL += "#fragment" }},
		{"http issuer", func(c *Config) { c.IssuerURL = "http://issuer.example" }},
		{"http introspection", func(c *Config) { c.IntrospectionURL = "http://issuer.example/introspect" }},
		{"different authority", func(c *Config) { c.IntrospectionURL = "https://other.example/introspect" }},
		{"missing subject", func(c *Config) { c.OwnerSubject = "" }},
		{"missing secret", func(c *Config) { c.ClientSecret = "" }},
		{"missing client", func(c *Config) { c.ClientID = "" }},
		{"control", func(c *Config) { c.ClientSecret += "\n" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.change(&cfg)
			if _, err := New(cfg); err != ErrConfig {
				t.Fatal("unsafe configuration accepted")
			}
		})
	}
	cfg := validConfig()
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{cfg, a} {
		for _, format := range []string{"%v", "%+v", "%#v"} {
			output := fmt.Sprintf(format, value)
			if strings.Contains(output, cfg.ClientSecret) || strings.Contains(output, cfg.OwnerSubject) {
				t.Fatal("private config exposed by debug formatting")
			}
		}
	}
}

type testIssuer struct {
	server *httptest.Server
	calls  atomic.Int64
}

func newTestAccess(t *testing.T) (*Access, *testIssuer) {
	t.Helper()
	issuer := &testIssuer{}
	issuer.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issuer.calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/introspect" {
			t.Error("unexpected introspection route")
		}
		id, secret, ok := r.BasicAuth()
		if !ok || id != "synthetic-id" || secret != "synthetic-secret" {
			t.Error("unexpected introspection credentials")
		}
		if r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.ParseForm() != nil || r.Form.Get("token_type_hint") != "access_token" {
			t.Error("unexpected introspection form")
		}
		result := map[string]any{
			"active": true, "sub": "synthetic-owner", "iss": issuer.server.URL,
			"aud": "https://mcp.example/mcp", "scope": Scope, "token_type": "Bearer",
			"exp": time.Now().Add(time.Hour).Unix(),
		}
		switch r.Form.Get("token") {
		case "good":
		case "audience-array":
			result["aud"] = []string{"other", "https://mcp.example/mcp"}
		case "revoked":
			result["active"] = false
		case "wrong-owner":
			result["sub"] = "other-owner"
		case "wrong-issuer":
			result["iss"] = "https://other.example"
		case "wrong-audience":
			result["aud"] = "https://other.example/mcp"
		case "invalid-audience":
			result["aud"] = 42
		case "missing-scope":
			result["scope"] = "other"
		case "expired":
			result["exp"] = time.Now().Add(-time.Minute).Unix()
		case "missing-expiry":
			delete(result, "exp")
		case "future":
			result["nbf"] = time.Now().Add(time.Hour).Unix()
		case "wrong-type":
			result["token_type"] = "refresh_token"
		case "unavailable":
			w.WriteHeader(503)
			fmt.Fprint(w, "private issuer body")
			return
		case "malformed":
			fmt.Fprint(w, "private malformed response")
			return
		case "oversized":
			fmt.Fprint(w, strings.Repeat("x", (64<<10)+1))
			return
		case "redirect":
			http.Redirect(w, r, "/leak", http.StatusFound)
			return
		case "slow":
			<-r.Context().Done()
			return
		default:
			result["active"] = false
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	}))
	t.Cleanup(issuer.server.Close)
	cfg := validConfig()
	cfg.IssuerURL = issuer.server.URL
	cfg.IntrospectionURL = issuer.server.URL + "/introspect"
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.client.Transport = issuer.server.Client().Transport
	t.Cleanup(a.Close)
	return a, issuer
}

func callHTTP(handler http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "https://mcp.example"+path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func TestDiscoveryAndAuthorization(t *testing.T) {
	a, issuer := newTestAccess(t)
	var reached atomic.Int64
	handler := a.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		w := callHTTP(handler, "GET", path, "")
		var metadata map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &metadata) != nil || metadata["resource"] != a.config.ResourceURL {
			t.Fatalf("invalid discovery: %d %s", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "synthetic-secret") || strings.Contains(w.Body.String(), "synthetic-owner") {
			t.Fatal("private configuration in discovery")
		}
	}
	for _, method := range []string{"GET", "POST", "DELETE"} {
		w := callHTTP(handler, method, "/mcp", "")
		if w.Code != 401 || !strings.Contains(w.Header().Get("WWW-Authenticate"), "resource_metadata=") ||
			!strings.Contains(w.Header().Get("WWW-Authenticate"), Scope) {
			t.Fatalf("missing OAuth challenge: %d %v", w.Code, w.Header())
		}
	}
	if issuer.calls.Load() != 0 || reached.Load() != 0 {
		t.Fatal("unauthorized request reached protected services")
	}
	for _, tc := range []struct {
		token string
		code  int
	}{
		{"good", 204}, {"audience-array", 204}, {"revoked", 401}, {"wrong-owner", 401},
		{"wrong-issuer", 401}, {"wrong-audience", 401}, {"invalid-audience", 401},
		{"missing-scope", 403}, {"expired", 401}, {"missing-expiry", 401}, {"future", 401},
		{"wrong-type", 401}, {"unavailable", 500}, {"malformed", 500}, {"oversized", 500}, {"redirect", 500},
	} {
		t.Run(tc.token, func(t *testing.T) {
			before := issuer.calls.Load()
			w := callHTTP(handler, "POST", "/mcp", tc.token)
			if w.Code != tc.code {
				t.Fatalf("got %d, want %d: %s", w.Code, tc.code, w.Body.String())
			}
			if issuer.calls.Load() != before+1 {
				t.Fatal("unexpected retry or followed redirect")
			}
			if strings.Contains(w.Body.String(), "private") || strings.Contains(w.Body.String(), "synthetic") {
				t.Fatal("sensitive authentication response")
			}
			if tc.code == 403 && !strings.Contains(w.Header().Get("WWW-Authenticate"), "insufficient_scope") {
				t.Fatal("missing scope challenge")
			}
		})
	}
	if reached.Load() != 2 {
		t.Fatal("rejected request reached protected handler")
	}
	// No token cache: revocation is checked on every request.
	before := issuer.calls.Load()
	callHTTP(handler, "POST", "/mcp", "good")
	callHTTP(handler, "POST", "/mcp", "good")
	if issuer.calls.Load() != before+2 {
		t.Fatal("token verification was cached")
	}
}

func TestHTTPGuards(t *testing.T) {
	a, issuer := newTestAccess(t)
	handler := a.Handler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("guard bypassed") }))
	for _, tc := range []struct {
		host, origin, path string
		duplicate          bool
	}{
		{"attacker.example", "", "/mcp", false},
		{"mcp.example", "https://attacker.example", "/mcp", false},
		{"mcp.example", "", "/mcp?access_token=secret", false},
		{"mcp.example", "", "/mcp", true},
	} {
		r := httptest.NewRequest("POST", "https://"+tc.host+tc.path, nil)
		r.Header.Set("Authorization", "Bearer good")
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-Forwarded-Host", "mcp.example")
		if tc.duplicate {
			r.Header.Add("Authorization", "Bearer good")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != 400 && w.Code != 403 {
			t.Fatalf("guard status %d", w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("missing cache protection")
		}
	}
	if issuer.calls.Load() != 0 {
		t.Fatal("guard rejection introspected token")
	}
}

func TestBoundedVerification(t *testing.T) {
	a, issuer := newTestAccess(t)
	for range cap(a.gate) {
		a.gate <- struct{}{}
	}
	if _, err := a.verify(context.Background(), "good", nil); err != errUnavailable {
		t.Fatal("missing concurrency bound")
	}
	for range cap(a.gate) {
		<-a.gate
	}
	if issuer.calls.Load() != 0 {
		t.Fatal("saturated verifier contacted issuer")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.verify(ctx, "good", nil); err != errUnavailable {
		t.Fatal("canceled verification accepted")
	}
	a.client.Timeout = 20 * time.Millisecond
	if _, err := a.verify(context.Background(), "slow", nil); err != errUnavailable {
		t.Fatal("timeout accepted")
	}
	if _, err := a.verify(context.Background(), strings.Repeat("x", 8193), nil); err == nil {
		t.Fatal("oversized token accepted")
	}
}

// The complete SDK handshake and calls pass through real HTTPS introspection.
type syntheticReader struct{ calls atomic.Int64 }

func (r *syntheticReader) DailySummary(_ context.Context, date string) (*garmin.DailySummary, error) {
	r.calls.Add(1)
	steps := int64(1234)
	return &garmin.DailySummary{CalendarDate: date, TotalSteps: &steps}, nil
}
func (r *syntheticReader) DailySleep(context.Context, string) (*garmin.Sleep, error) {
	r.calls.Add(1)
	return &garmin.Sleep{CalendarDate: "2026-12-29"}, nil
}
func (r *syntheticReader) DailyHRV(context.Context, string) (*garmin.HRV, error) {
	r.calls.Add(1)
	return &garmin.HRV{Summary: &garmin.HRVSummary{CalendarDate: "2026-12-29"}}, nil
}
func (r *syntheticReader) SleepSummaries(context.Context, string, string) ([]garmin.Sleep, error) {
	r.calls.Add(1)
	return []garmin.Sleep{{CalendarDate: "2026-12-29"}}, nil
}

func (r *syntheticReader) BodyBatteryReports(context.Context, string, string) ([]garmin.BodyBatteryReport, error) {
	r.calls.Add(1)
	return []garmin.BodyBatteryReport{{Date: "2026-12-29"}}, nil
}

func (r *syntheticReader) WeightEntries(context.Context, string, string) ([]garmin.WeightEntry, error) {
	r.calls.Add(1)
	return []garmin.WeightEntry{{CalendarDate: "2026-12-29"}}, nil
}

func (r *syntheticReader) VO2MaxSummaries(context.Context, string, string) ([]garmin.VO2MaxSummary, error) {
	r.calls.Add(1)
	return []garmin.VO2MaxSummary{{Generic: &garmin.VO2MaxMeasurement{CalendarDate: "2026-12-29"}}}, nil
}

func (r *syntheticReader) StressSummaries(context.Context, string, string) ([]garmin.StressSummary, error) {
	r.calls.Add(1)
	return []garmin.StressSummary{{CalendarDate: "2026-12-29"}}, nil
}

func (r *syntheticReader) DailyHeartRate(context.Context, string) (*garmin.HeartRate, error) {
	r.calls.Add(1)
	return &garmin.HeartRate{CalendarDate: &garmin.LocalCalendarDate{LocalDate: "2026-12-29"}}, nil
}

func (r *syntheticReader) DailySpO2(context.Context, string) (*garmin.SpO2, error) {
	r.calls.Add(1)
	return &garmin.SpO2{CalendarDate: "2026-12-29"}, nil
}

func (r *syntheticReader) SearchActivities(_ context.Context, q garmin.ActivitySearch) ([]garmin.Activity, error) {
	r.calls.Add(1)
	if q.Start != 0 {
		return nil, nil
	}
	return []garmin.Activity{{ActivityID: new(int64(1)), StartTimeLocal: "2026-12-29 10:00:00"}}, nil
}

func (r *syntheticReader) ActivityDetails(_ context.Context, id int64) (*garmin.ActivityDetails, error) {
	r.calls.Add(1)
	return &garmin.ActivityDetails{ActivityID: &id}, nil
}

func (r *syntheticReader) ActivityTypes(context.Context) ([]garmin.SimpleActivityType, error) {
	r.calls.Add(1)
	return []garmin.SimpleActivityType{{Key: "running"}}, nil
}

func (r *syntheticReader) ActivityWorkouts(context.Context, int64) ([]garmin.ActivityWorkout, error) {
	r.calls.Add(1)
	return []garmin.ActivityWorkout{{Sport: "RUNNING"}}, nil
}

type bearerTransport struct{ base http.RoundTripper }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	copy := r.Clone(r.Context())
	copy.Header.Set("Authorization", "Bearer good")
	return b.base.RoundTrip(copy)
}

func TestAuthenticatedMCPIntegration(t *testing.T) {
	a, issuer := newTestAccess(t)
	reader := &syntheticReader{}
	server := mcpserver.New(reader)
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true,
			DisableLocalhostProtection: true, MaxRequestBodyBytes: 64 << 10})
	// Keep the canonical public resource while directing transport to local TLS.
	httpServer := httptest.NewTLSServer(a.Handler(streamable))
	defer httpServer.Close()
	endpoint, _ := url.Parse(httpServer.URL)
	base := httpServer.Client().Transport
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		copy := r.Clone(r.Context())
		copy.URL.Scheme, copy.URL.Host = endpoint.Scheme, endpoint.Host
		copy.Host = "mcp.example"
		return bearerTransport{base}.RoundTrip(copy)
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mcpClient := mcp.NewClient(&mcp.Implementation{Name: "authenticated-test", Version: "1"}, nil)
	session, err := mcpClient.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: a.config.ResourceURL, HTTPClient: client}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if session.InitializeResult().ServerInfo.Name != "garmin-mcp" {
		t.Fatal("unexpected identity")
	}
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 28 {
		t.Fatal("tool discovery failed")
	}
	for _, name := range []string{"get_daily_summary", "get_daily_sleep", "get_daily_hrv", "get_daily_heart_rate", "get_daily_spo2", "analyze_daily_activity"} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{"date": "2026-12-29"}})
		if err != nil || result.IsError {
			t.Fatalf("authenticated invocation failed: %v", err)
		}
	}
	rangeResult, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_sleep_summaries", Arguments: map[string]any{"start_date": "2026-12-01", "end_date": "2026-12-31"},
	})
	if err != nil || rangeResult.IsError {
		t.Fatalf("authenticated range invocation failed: %v", err)
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_body_battery_reports", Arguments: map[string]any{"start_date": "2026-12-01", "end_date": "2026-12-31"},
	})
	if err != nil || result.IsError {
		t.Fatalf("authenticated Body Battery invocation failed: %v", err)
	}
	weightResult, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_weight_entries", Arguments: map[string]any{"start_date": "2026-01-01", "end_date": "2026-12-30"},
	})
	if err != nil || weightResult.IsError {
		t.Fatalf("authenticated weight invocation failed: %v", err)
	}
	vo2Result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_vo2_max_summaries", Arguments: map[string]any{"start_date": "2026-12-01", "end_date": "2026-12-31"},
	})
	if err != nil || vo2Result.IsError {
		t.Fatalf("authenticated VO2 max invocation failed: %v", err)
	}
	stressResult, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "get_stress_summaries", Arguments: map[string]any{"start_date": "2026-12-02", "end_date": "2026-12-29"},
	})
	if err != nil || stressResult.IsError {
		t.Fatalf("authenticated stress invocation failed: %v", err)
	}
	activityResult, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_activities", Arguments: map[string]any{"start_date": "2026-12-01", "end_date": "2026-12-31", "start": 0, "limit": 20}})
	if err != nil || activityResult.IsError {
		t.Fatalf("authenticated activity search failed: %v", err)
	}
	detailResult, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_details", Arguments: map[string]any{"activity_id": 123}})
	if err != nil || detailResult.IsError {
		t.Fatalf("authenticated detail call failed: %v", err)
	}
	typesResult, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_types", Arguments: map[string]any{}})
	if err != nil || typesResult.IsError {
		t.Fatalf("authenticated catalogue call failed: %v", err)
	}
	workoutsResult, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_activity_workouts", Arguments: map[string]any{"activity_id": 123}})
	if err != nil || workoutsResult.IsError {
		t.Fatalf("authenticated workouts call failed: %v", err)
	}
	comparison, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_daily_activity", Arguments: map[string]any{"baseline_date": "2026-12-28", "date": "2026-12-29"}})
	if err != nil || comparison.IsError {
		t.Fatalf("authenticated daily comparison failed: %v", err)
	}
	weekly, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_weekly_activity", Arguments: map[string]any{"date": "2026-12-29"}})
	if err != nil || weekly.IsError {
		t.Fatalf("authenticated weekly analysis failed: %v", err)
	}
	weeklyComparison, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_weekly_activity", Arguments: map[string]any{"baseline_date": "2026-12-29", "date": "2027-01-06"}})
	if err != nil || weeklyComparison.IsError {
		t.Fatalf("authenticated weekly comparison failed: %v", err)
	}
	monthly, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_monthly_activity", Arguments: map[string]any{"date": "2027-02-14"}})
	if err != nil || monthly.IsError {
		t.Fatalf("authenticated monthly analysis failed: %v", err)
	}
	monthlyComparison, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_monthly_activity", Arguments: map[string]any{"baseline_date": "2027-02-01", "date": "2027-02-28"}})
	if err != nil || monthlyComparison.IsError {
		t.Fatalf("authenticated monthly comparison failed: %v", err)
	}
	yearlyComparison, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_yearly_activity", Arguments: map[string]any{"baseline_date": "2024-01-01", "date": "2024-12-31"}})
	if err != nil || yearlyComparison.IsError {
		t.Fatalf("authenticated yearly comparison failed: %v", err)
	}
	yearlyAnalysis, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_yearly_activity", Arguments: map[string]any{"date": "2024-02-29"}})
	if err != nil || yearlyAnalysis.IsError {
		t.Fatalf("authenticated yearly analysis failed: %v", err)
	}
	sleepAnalysis, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "analyze_sleep_period", Arguments: map[string]any{"start_date": "2026-12-01", "end_date": "2026-12-31"}})
	if err != nil || sleepAnalysis.IsError {
		t.Fatalf("authenticated sleep analysis failed: %v", err)
	}
	sleepComparison, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "compare_sleep_periods", Arguments: map[string]any{"baseline_start_date": "2026-12-01", "baseline_end_date": "2026-12-31", "start_date": "2026-12-01", "end_date": "2026-12-31"}})
	if err != nil || sleepComparison.IsError {
		t.Fatalf("authenticated sleep comparison failed: %v", err)
	}
	for _, name := range []string{"analyze_health_period", "compare_health_periods", "analyze_sport_period", "compare_sport_periods"} {
		args := map[string]any{"start_date": "2026-12-29", "end_date": "2026-12-29"}
		if strings.Contains(name, "health") {
			args["group"] = "body_composition"
		}
		if strings.HasPrefix(name, "compare") {
			args["baseline_start_date"] = "2026-12-29"
			args["baseline_end_date"] = "2026-12-29"
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError {
			t.Fatalf("authenticated invocation of %s failed: %v %v", name, result, err)
		}
	}
	if reader.calls.Load() != 834 || issuer.calls.Load() < 30 {
		t.Fatal("missing per-request authorization or invocations")
	}
	body := `{"jsonrpc":"2.0","id":99,"method":"initialize","params":{"padding":"` + strings.Repeat("x", 65<<10) + `"}}`
	oversized, err := http.NewRequestWithContext(ctx, http.MethodPost, a.config.ResourceURL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	oversized.Header.Set("Content-Type", "application/json")
	oversized.Header.Set("Accept", "application/json, text/event-stream")
	oversizedResponse, err := client.Do(oversized)
	if err != nil {
		t.Fatal(err)
	}
	oversizedResponse.Body.Close()
	if oversizedResponse.StatusCode != http.StatusRequestEntityTooLarge || reader.calls.Load() != 834 {
		t.Fatal("oversized MCP request was not rejected before tool invocation")
	}
	response, err := httpServer.Client().Get(httpServer.URL + "/mcp")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	io.Copy(io.Discard, response.Body)
	if response.StatusCode != 403 {
		t.Fatal("untrusted Host accepted")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
