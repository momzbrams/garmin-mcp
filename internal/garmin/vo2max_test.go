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

func TestVO2MaxSummariesContract(t *testing.T) {
	t.Parallel()
	for _, dates := range [][2]string{{"2026-12-01", "2026-12-01"}, {"2026-12-01", "2026-12-31"}, {"2024-02-01", "2024-03-02"}, {"2026-12-15", "2027-01-14"}} {
		t.Run(dates[0]+"/"+dates[1], func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/metrics-service/metrics/maxmet/daily/"+dates[0]+"/"+dates[1] || r.URL.RawQuery != "" {
					t.Error("incorrect VO2 max request")
				}
				fmt.Fprintf(w, `[{"generic":{"calendarDate":%q,"vo2MaxValue":0,"vo2MaxPreciseValue":42.75,"userProfileId":123,"latitude":45},"cycling":{"calendarDate":%q,"vo2MaxValue":50,"vo2MaxPreciseValue":50.25,"timestamp":"private"},"rowing":{"calendarDate":%q,"vo2MaxValue":38,"vo2MaxPreciseValue":38.5},"gps":{"latitude":45},"displayName":"private","unknown":{"coordinates":[1,2]}},{"generic":null,"cycling":{},"rowing":{"vo2MaxValue":null}}]`, dates[0], dates[1], dates[0])
			})
			reports, err := client.VO2MaxSummaries(context.Background(), dates[0], dates[1])
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 2 {
				t.Fatalf("unexpected summaries: %+v", reports)
			}
			first := reports[0]
			for _, tc := range []struct {
				got            *VO2MaxMeasurement
				date           string
				value, precise float64
			}{
				{first.Generic, dates[0], 0, 42.75}, {first.Cycling, dates[1], 50, 50.25}, {first.Rowing, dates[0], 38, 38.5},
			} {
				if tc.got == nil || tc.got.CalendarDate != tc.date || tc.got.VO2MaxValue == nil || *tc.got.VO2MaxValue != tc.value || tc.got.VO2MaxPreciseValue == nil || *tc.got.VO2MaxPreciseValue != tc.precise {
					t.Fatalf("incorrect sport measurements: %+v", tc.got)
				}
			}
			if reports[1].Generic != nil || reports[1].Cycling == nil || reports[1].Cycling.VO2MaxValue != nil || reports[1].Cycling.VO2MaxPreciseValue != nil || reports[1].Rowing == nil || reports[1].Rowing.VO2MaxValue != nil {
				t.Fatal("absent/null measurements changed")
			}

			b, _ := json.Marshal(reports)
			for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "timestamp", "displayName", "unknown", "coordinates"} {
				if strings.Contains(string(b), excluded) {
					t.Fatalf("retained excluded field %s", excluded)
				}
			}
		})
	}
}

func TestVO2MaxSummariesErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		status     int
		want       error
	}{
		{"empty", "[]", 200, nil},
		{"no content", "", 204, ErrNoData},
		{"null", "null", 200, ErrNoData},
		{"malformed", `[{"private":"secret"`, 200, ErrInvalidResponse},
		{"wrong shape", `{}`, 200, ErrInvalidResponse},
		{"wrong measurement", `[{"generic":{"vo2MaxValue":"secret"}}]`, 200, ErrInvalidResponse},
		{"invalid date", `[{"generic":{"calendarDate":"private-secret"}}]`, 200, ErrInvalidResponse},
		{"out of range", `[{"generic":{"calendarDate":"2026-12-02"}}]`, 200, ErrInvalidResponse},
		{"cycling outside range", `[{"generic":{"calendarDate":"2026-12-01"},"cycling":{"calendarDate":"2026-12-02"}}]`, 200, ErrInvalidResponse},
		{"rowing invalid date", `[{"rowing":{"calendarDate":"private-secret"}}]`, 200, ErrInvalidResponse},
		{"wrong sport shape", `[{"rowing":[]}]`, 200, ErrInvalidResponse},
		{"forbidden", `private-secret`, 403, &HTTPError{StatusCode: 403}},
		{"rate limited", `private-secret`, 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			got, err := client.VO2MaxSummaries(context.Background(), "2026-12-01", "2026-12-01")
			var wantHTTP *HTTPError
			if errors.As(tc.want, &wantHTTP) {
				var gotHTTP *HTTPError
				if !errors.As(err, &gotHTTP) || gotHTTP.StatusCode != wantHTTP.StatusCode {
					t.Fatalf("unexpected error: %v", err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("want %v got %v", tc.want, err)
			}
			if err != nil && (got != nil || strings.Contains(err.Error(), "secret")) {
				t.Fatal("partial data or private error returned")
			}
			if err == nil && (got == nil || len(got) != 0) {
				t.Fatal("empty dataset not preserved")
			}
		})
	}
}

func TestVO2MaxSummariesInvalidInput(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected upstream read") })
	for _, tc := range []struct {
		start, end string
		want       error
	}{
		{"", "2026-12-01", ErrInvalidDate},
		{"2026-12-01", "../profile", ErrInvalidDate},
		{"2026-02-29", "2026-03-01", ErrInvalidDate},
		{"2026-12-02", "2026-12-01", ErrInvalidRange},
		{"2026-12-01", "2027-01-01", ErrInvalidRange},
		{"2024-02-01", "2024-03-03", ErrInvalidRange},
		{"0001-01-01", "9999-12-31", ErrInvalidRange},
	} {
		if _, err := client.VO2MaxSummaries(context.Background(), tc.start, tc.end); !errors.Is(err, tc.want) {
			t.Fatalf("invalid range accepted: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.VO2MaxSummaries(ctx, "2026-12-01", "2026-12-01"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid or canceled read authenticated")
	}
}
