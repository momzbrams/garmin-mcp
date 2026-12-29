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

func TestDailyHeartRateMeasurementsAndFiltering(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wellness-service/wellness/dailyHeartRate" || r.URL.Query().Get("date") != "2026-12-01" || len(r.URL.Query()) != 1 {
			t.Error("incorrect heart rate date path or unexpected query")
		}
		fmt.Fprint(w, `{"calendarDate":{"localDate":"2026-12-01","date":"private-utc-time","unknown":"secret"},"maxHeartRate":180,"minHeartRate":0,"restingHeartRate":55,"lastSevenDaysAvgRestingHeartRate":56,"abnormalHrThresholdValue":120,"lowAbnormalHrThresholdValue":40,"userProfilePK":123,"heartRateValues":[[123,55]],"abnormalHRValuesArray":[[123,180]],"heartRateValueDescriptors":[{"key":"private"}],"startTimestampGMT":{"date":"private-time"},"gps":{"latitude":45},"displayName":"secret"}`)
	})
	result, err := client.DailyHeartRate(context.Background(), "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if result.CalendarDate == nil || result.CalendarDate.LocalDate != "2026-12-01" || exchanges.Load() != 1 {
		t.Fatal("incorrect date or token exchange")
	}
	for _, tc := range []struct {
		got  *int64
		want int64
	}{
		{result.MaxHeartRate, 180}, {result.MinHeartRate, 0}, {result.RestingHeartRate, 55}, {result.LastSevenDaysAvgRestingHeartRate, 56}, {result.AbnormalHrThresholdValue, 120}, {result.LowAbnormalHrThresholdValue, 40},
	} {
		if tc.got == nil || *tc.got != tc.want {
			t.Fatal("heart rate measurement changed")
		}
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []string{"userProfile", "private", "heartRateValues", "abnormalHRValuesArray", "heartRateValueDescriptors", "Timestamp", "gps", "latitude", "secret", `"date"`} {
		if strings.Contains(string(body), excluded) {
			t.Fatalf("heart rate retained excluded field %q", excluded)
		}
	}
}

func TestDailyHeartRateMissingFieldsAndErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty object", `{}`, 200, nil},
		{"null date and measurements", `{"calendarDate":null,"maxHeartRate":null}`, 200, nil},
		{"absent measurements", `{"calendarDate":{"localDate":"2026-12-01"}}`, 200, nil},
		{"no data", ``, 204, ErrNoData},
		{"null body", `null`, 200, ErrNoData},
		{"malformed", `{"private":"secret"`, 200, ErrInvalidResponse},
		{"wrong shape", `[]`, 200, ErrInvalidResponse},
		{"wrong measurement type", `{"maxHeartRate":"secret"}`, 200, ErrInvalidResponse},
		{"invalid nested date", `{"calendarDate":{"localDate":"private-secret"}}`, 200, ErrInvalidResponse},
		{"other date", `{"calendarDate":{"localDate":"2026-12-02"}}`, 200, ErrInvalidResponse},
		{"flat date rejected", `{"calendarDate":"2026-12-01"}`, 200, ErrInvalidResponse},
		{"wrong date shape", `{"calendarDate":[]}`, 200, ErrInvalidResponse},
		{"fractional measurement", `{"restingHeartRate":55.5}`, 200, ErrInvalidResponse},
		{"forbidden", `private-secret`, 403, &HTTPError{StatusCode: 403}},
		{"rate limited", `private-secret`, 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			result, err := client.DailyHeartRate(context.Background(), "2026-12-01")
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
					t.Fatal("failed heart rate read returned partial data or private error")
				}
			} else if result == nil || (result.MaxHeartRate != nil || result.MinHeartRate != nil || result.RestingHeartRate != nil || result.LastSevenDaysAvgRestingHeartRate != nil || result.AbnormalHrThresholdValue != nil || result.LowAbnormalHrThresholdValue != nil) {
				t.Fatal("absent measurements fabricated values")
			}
		})
	}
}

func TestDailyHeartRateRejectsInvalidInputBeforeNetwork(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected heart rate request") })
	for _, date := range []string{"", "2026-2-01", "2026-02-29", "2026-12-01T00:00:00Z", "../profile", "2026-12-01?key=secret"} {
		if _, err := client.DailyHeartRate(context.Background(), date); err != ErrInvalidDate {
			t.Fatal("invalid heart rate date accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.DailyHeartRate(ctx, "2026-12-01"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled heart rate request accepted")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid or canceled heart rate request authenticated")
	}
}
