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

func TestDailySpO2MeasurementsAndFiltering(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/wellness-service/wellness/daily/spo2acclimation/2026-12-01" || r.URL.RawQuery != "" {
			t.Error("incorrect SpO2 date path or unexpected query")
		}
		fmt.Fprint(w, `{"calendarDate":"2026-12-01","averageSpO2":97.25,"lowestSpO2":0,"lastSevenDaysAvgSpO2":96.75,"latestSpO2":98,"avgSleepSpO2":95.5,"avgTomorrowSleepSpO2":96.5,"userProfilePK":123,"spO2SingleValues":[[123,98]],"spO2SingleValuesDescriptorList":[{"spo2ValueDescriptorKey":"private"}],"spO2HourlyAverages":[[123,98]],"spO2HourlyAveragesDescriptorList":[{"spo2ValueDescKey":"private"}],"monitoringEnvironmentValues":[[123,1]],"monitoringEnvironmentValuesDescriptorList":[{"key":"private"}],"latestSpO2TimestampGMT":"private-time","startTimestampLocal":"private-time","gps":{"latitude":45},"displayName":"secret"}`)
	})
	result, err := client.DailySpO2(context.Background(), "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if result.CalendarDate != "2026-12-01" || exchanges.Load() != 1 {
		t.Fatal("incorrect date or token exchange")
	}
	for _, tc := range []struct {
		got  *float64
		want float64
	}{
		{result.AverageSpO2, 97.25}, {result.LastSevenDaysAvgSpO2, 96.75}, {result.AvgSleepSpO2, 95.5}, {result.AvgTomorrowSleepSpO2, 96.5},
	} {
		if tc.got == nil || *tc.got != tc.want {
			t.Fatal("SpO2 average changed")
		}
	}
	if result.LowestSpO2 == nil || *result.LowestSpO2 != 0 || result.LatestSpO2 == nil || *result.LatestSpO2 != 98 {
		t.Fatal("SpO2 integer measurement changed")
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []string{"userProfile", "private", "spO2SingleValues", "spO2HourlyAverages", "monitoringEnvironment", "Timestamp", "gps", "latitude", "secret", "displayName"} {
		if strings.Contains(string(body), excluded) {
			t.Fatalf("SpO2 retained excluded field %q", excluded)
		}
	}
}

func TestDailySpO2MissingFieldsAndErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty object", `{}`, 200, nil},
		{"null date and measurements", `{"calendarDate":null,"averageSpO2":null,"lowestSpO2":null,"lastSevenDaysAvgSpO2":null,"latestSpO2":null,"avgSleepSpO2":null,"avgTomorrowSleepSpO2":null}`, 200, nil},
		{"absent measurements", `{"calendarDate":"2026-12-01"}`, 200, nil},
		{"no data", ``, 204, ErrNoData},
		{"null body", `null`, 200, ErrNoData},
		{"malformed", `{"private":"secret"`, 200, ErrInvalidResponse},
		{"wrong shape", `[]`, 200, ErrInvalidResponse},
		{"wrong measurement type", `{"averageSpO2":"secret"}`, 200, ErrInvalidResponse},
		{"invalid date", `{"calendarDate":"private-secret"}`, 200, ErrInvalidResponse},
		{"other date", `{"calendarDate":"2026-12-02"}`, 200, ErrInvalidResponse},
		{"nested date rejected", `{"calendarDate":{"localDate":"2026-12-01"}}`, 200, ErrInvalidResponse},
		{"wrong date shape", `{"calendarDate":[]}`, 200, ErrInvalidResponse},
		{"fractional measurement", `{"latestSpO2":55.5}`, 200, ErrInvalidResponse},
		{"forbidden", `private-secret`, 403, &HTTPError{StatusCode: 403}},
		{"rate limited", `private-secret`, 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			result, err := client.DailySpO2(context.Background(), "2026-12-01")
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
					t.Fatal("failed SpO2 read returned partial data or private error")
				}
			} else if result == nil || (result.AverageSpO2 != nil || result.LowestSpO2 != nil || result.LastSevenDaysAvgSpO2 != nil || result.LatestSpO2 != nil || result.AvgSleepSpO2 != nil || result.AvgTomorrowSleepSpO2 != nil) {
				t.Fatal("absent measurements fabricated values")
			}
		})
	}
}

func TestDailySpO2RejectsInvalidInputBeforeNetwork(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected SpO2 request") })
	for _, date := range []string{"", "2026-2-01", "2026-02-29", "2026-12-01T00:00:00Z", "../profile", "2026-12-01?key=secret"} {
		if _, err := client.DailySpO2(context.Background(), date); err != ErrInvalidDate {
			t.Fatal("invalid SpO2 date accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.DailySpO2(ctx, "2026-12-01"); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled SpO2 request accepted")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid or canceled SpO2 request authenticated")
	}
}

func TestDailySpO2CalendarDatesAndZeroValues(t *testing.T) {
	t.Parallel()
	for _, date := range []string{"2024-02-29", "2026-12-31", "2027-01-01"} {
		t.Run(date, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/wellness-service/wellness/daily/spo2acclimation/"+date || r.URL.RawQuery != "" {
					t.Error("calendar date changed")
				}
				fmt.Fprintf(w, `{"calendarDate":%q,"averageSpO2":0,"lowestSpO2":0,"lastSevenDaysAvgSpO2":0,"latestSpO2":0,"avgSleepSpO2":0,"avgTomorrowSleepSpO2":0}`, date)
			})
			data, err := client.DailySpO2(context.Background(), date)
			if err != nil {
				t.Fatal(err)
			}
			if data.CalendarDate != date || data.LowestSpO2 == nil || *data.LowestSpO2 != 0 || data.LatestSpO2 == nil || *data.LatestSpO2 != 0 {
				t.Fatal("zero or date lost")
			}
			for _, value := range []*float64{data.AverageSpO2, data.LastSevenDaysAvgSpO2, data.AvgSleepSpO2, data.AvgTomorrowSleepSpO2} {
				if value == nil || *value != 0 {
					t.Fatal("zero average lost")
				}
			}
		})
	}
}
