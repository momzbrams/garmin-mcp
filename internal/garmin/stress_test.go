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

func TestStressSummariesContract(t *testing.T) {
	t.Parallel()
	for _, dates := range [][2]string{{"2026-12-01", "2026-12-01"}, {"2026-12-01", "2026-12-28"}, {"2024-02-02", "2024-02-29"}, {"2026-12-15", "2027-01-11"}} {
		t.Run(dates[0]+"/"+dates[1], func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/usersummary-service/stats/stress/daily/"+dates[0]+"/"+dates[1] || r.URL.RawQuery != "" {
					t.Error("incorrect stress request")
				}
				fmt.Fprintf(w, `[{"calendarDate":%q,"values":{"overallStressLevel":0,"highStressDuration":123.5,"mediumStressDuration":234,"lowStressDuration":345,"restStressDuration":456,"latitude":45,"longitude":-73,"private":"secret","unknown":123},"userProfileId":123,"gps":{"latitude":45},"displayName":"private"},{"values":{"overallStressLevel":null}},{"values":null},{"values":{}}]`, dates[0])
			})
			reports, err := client.StressSummaries(context.Background(), dates[0], dates[1])
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 4 || reports[0].CalendarDate != dates[0] || reports[0].Values == nil {
				t.Fatalf("unexpected summaries: %+v", reports)
			}
			v := reports[0].Values
			for _, tc := range []struct {
				got  *float64
				want float64
			}{
				{v.OverallStressLevel, 0}, {v.HighStressDuration, 123.5}, {v.MediumStressDuration, 234}, {v.LowStressDuration, 345}, {v.RestStressDuration, 456},
			} {
				if tc.got == nil || *tc.got != tc.want {
					t.Fatal("stress measurements changed")
				}
			}
			if reports[1].Values == nil || reports[1].Values.OverallStressLevel != nil || reports[1].Values.HighStressDuration != nil || reports[2].Values != nil || reports[3].Values == nil || reports[3].Values.RestStressDuration != nil {
				t.Fatal("absent/null measurements changed")
			}

			b, _ := json.Marshal(reports)
			for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "longitude", "displayName", "secret", "unknown"} {
				if strings.Contains(string(b), excluded) {
					t.Fatalf("retained excluded field %s", excluded)
				}
			}
		})
	}
}

func TestStressSummariesErrors(t *testing.T) {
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
		{"wrong measurement", `[{"values":{"overallStressLevel":"secret"}}]`, 200, ErrInvalidResponse},
		{"invalid date", `[{"calendarDate":"private-secret"}]`, 200, ErrInvalidResponse},
		{"out of range", `[{"calendarDate":"2026-12-02"}]`, 200, ErrInvalidResponse},
		{"wrong duration type", `[{"values":{"highStressDuration":"secret"}}]`, 200, ErrInvalidResponse},
		{"wrong values shape", `[{"values":[]}]`, 200, ErrInvalidResponse},
		{"forbidden", `private-secret`, 403, &HTTPError{StatusCode: 403}},
		{"rate limited", `private-secret`, 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			got, err := client.StressSummaries(context.Background(), "2026-12-01", "2026-12-01")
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

func TestStressSummariesInvalidInput(t *testing.T) {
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
		{"2026-12-01", "2026-12-29", ErrInvalidRange},
		{"2024-02-01", "2024-02-29", ErrInvalidRange},
		{"0001-01-01", "9999-12-31", ErrInvalidRange},
	} {
		if _, err := client.StressSummaries(context.Background(), tc.start, tc.end); !errors.Is(err, tc.want) {
			t.Fatalf("invalid range accepted: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.StressSummaries(ctx, "2026-12-01", "2026-12-01"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid or canceled read authenticated")
	}
}
