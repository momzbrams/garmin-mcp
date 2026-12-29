package garmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestDailyHRVMeasurementsAndFiltering(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/hrv-service/hrv/2026-12-01" || r.URL.RawQuery != "" {
			t.Error("incorrect HRV date path or unexpected query")
		}
		fmt.Fprint(w, `{"userProfilePk":123,"hrvSummary":{"calendarDate":"2026-12-01","weeklyAvg":42,"lastNightAvg":0,"lastNight5MinHigh":null,"baseline":{"lowUpper":20,"balancedLow":30,"balancedUpper":60,"markerValue":42.5,"private":"secret"},"status":"BALANCED","feedbackPhrase":"private-feedback","createTimeStamp":"private-time"},"hrvReadings":[{"hrvValue":43,"readingTimeLocal":"private-time"}],"gps":{"latitude":45}}`)
	})
	result, err := client.DailyHRV(context.Background(), "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	s := result.Summary
	if s == nil || s.CalendarDate != "2026-12-01" || s.WeeklyAverage == nil || *s.WeeklyAverage != 42 ||
		s.LastNightAverage == nil || *s.LastNightAverage != 0 || s.LastNight5MinHigh != nil ||
		s.Baseline == nil || s.Baseline.MarkerValue == nil || *s.Baseline.MarkerValue != 42.5 ||
		s.Baseline.LowUpper == nil || *s.Baseline.LowUpper != 20 || s.Baseline.BalancedLow == nil || *s.Baseline.BalancedLow != 30 ||
		s.Baseline.BalancedUpper == nil || *s.Baseline.BalancedUpper != 60 || exchanges.Load() != 1 {
		t.Fatalf("unexpected HRV summary: %+v", result)
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []string{"userProfile", "status", "feedback", "private", "hrvReadings", "TimeStamp", "gps", "latitude", "secret"} {
		if strings.Contains(string(body), excluded) {
			t.Fatalf("HRV retained excluded field %q", excluded)
		}
	}
}

func TestDailyHRVMissingFieldsAndErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty object", `{}`, 200, nil},
		{"null summary", `{"hrvSummary":null}`, 200, nil},
		{"absent measurements", `{"hrvSummary":{"calendarDate":"2026-12-01"}}`, 200, nil},
		{"no data", ``, 204, ErrNoData},
		{"null body", `null`, 200, ErrNoData},
		{"malformed", `{"private":"secret"`, 200, ErrInvalidResponse},
		{"wrong shape", `[]`, 200, ErrInvalidResponse},
		{"wrong measurement type", `{"hrvSummary":{"lastNightAvg":"secret"}}`, 200, ErrInvalidResponse},
		{"invalid nested date", `{"hrvSummary":{"calendarDate":"private-secret"}}`, 200, ErrInvalidResponse},
		{"other date", `{"hrvSummary":{"calendarDate":"2026-12-02"}}`, 200, ErrInvalidResponse},
		{"forbidden", `private-secret`, 403, &HTTPError{StatusCode: 403}},
		{"rate limited", `private-secret`, 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			result, err := client.DailyHRV(context.Background(), "2026-12-01")
			var wantHTTP *HTTPError
			if errors.As(tc.want, &wantHTTP) {
				var gotHTTP *HTTPError
				if !errors.As(err, &gotHTTP) || gotHTTP.StatusCode != wantHTTP.StatusCode {
					t.Fatalf("expected HTTP %d, got %v", wantHTTP.StatusCode, err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("expected %v, got %v", tc.want, err)
			}
			if err != nil {
				if result != nil || strings.Contains(err.Error(), "secret") {
					t.Fatal("failed HRV read returned partial data or private error")
				}
			} else if result == nil || (result.Summary != nil && (result.Summary.WeeklyAverage != nil || result.Summary.LastNightAverage != nil || result.Summary.LastNight5MinHigh != nil)) {
				t.Fatal("absent measurements fabricated values")
			}
		})
	}
}

func TestDailyHRVRejectsInvalidInputBeforeNetwork(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected HRV request") })
	for _, date := range []string{"", "2026-2-01", "2026-02-29", "2026-12-01T00:00:00Z", "../profile", "2026-12-01?key=secret"} {
		if _, err := client.DailyHRV(context.Background(), date); err != ErrInvalidDate {
			t.Fatal("invalid HRV date accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.DailyHRV(ctx, "2026-12-01"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled HRV request accepted")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid or canceled HRV request authenticated")
	}
}
