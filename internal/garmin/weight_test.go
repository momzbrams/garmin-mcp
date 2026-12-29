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

func TestWeightEntriesContract(t *testing.T) {
	t.Parallel()
	for _, dates := range [][2]string{{"2026-12-01", "2026-12-01"}, {"2026-01-01", "2026-12-30"}, {"2024-01-01", "2024-12-29"}, {"2026-12-15", "2027-12-13"}} {
		t.Run(dates[0]+"/"+dates[1], func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/weight-service/weight/all/"+dates[0]+"/"+dates[1] || r.URL.RawQuery != "" {
					t.Error("incorrect weight request")
				}
				fmt.Fprintf(w, `[{"calendarDate":%q,"weight":0,"bmi":22.5,"bodyFat":18.2,"bodyWater":55.1,"boneMass":3,"muscleMass":40,"physiqueRating":5,"visceralFat":4,"metabolicAge":31.5,"weightDelta":-0.25,"date":123456789,"timestampGMT":123456789,"userProfileId":123,"displayName":"private","gps":{"latitude":45}},{"weight":null},{"calendarDate":%q,"weight":72.5}]`, dates[0], dates[0])
			})
			reports, err := client.WeightEntries(context.Background(), dates[0], dates[1])
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 3 || reports[0].CalendarDate != dates[0] || reports[0].Weight == nil || *reports[0].Weight != 0 || reports[1].Weight != nil || reports[2].CalendarDate != dates[0] || reports[2].Weight == nil || *reports[2].Weight != 72.5 {
				t.Fatalf("incorrect measurements: %+v", reports)
			}
			b, _ := json.Marshal(reports)
			var values []map[string]any
			if err := json.Unmarshal(b, &values); err != nil {
				t.Fatal(err)
			}
			for field, want := range map[string]float64{"bmi": 22.5, "bodyFat": 18.2, "bodyWater": 55.1, "boneMass": 3, "muscleMass": 40, "physiqueRating": 5, "visceralFat": 4, "metabolicAge": 31.5, "weightDelta": -0.25} {
				if values[0][field] != want {
					t.Errorf("measurement %s: got %v want %v", field, values[0][field], want)
				}
			}
			for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "timestampGMT", `"date"`, "displayName"} {
				if strings.Contains(string(b), excluded) {
					t.Fatalf("retained excluded field %s", excluded)
				}
			}
		})
	}
}

func TestWeightEntriesErrors(t *testing.T) {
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
		{"fractional integer", `[{"muscleMass":1.5}]`, 200, ErrInvalidResponse},
		{"wrong measurement", `[{"weight":"secret"}]`, 200, ErrInvalidResponse},
		{"invalid date", `[{"calendarDate":"private-secret"}]`, 200, ErrInvalidResponse},
		{"out of range", `[{"calendarDate":"2026-12-02"}]`, 200, ErrInvalidResponse},
		{"forbidden", `private-secret`, 403, &HTTPError{StatusCode: 403}},
		{"rate limited", `private-secret`, 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			got, err := client.WeightEntries(context.Background(), "2026-12-01", "2026-12-01")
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

func TestWeightEntriesInvalidInput(t *testing.T) {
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
		{"2026-01-01", "2026-12-31", ErrInvalidRange},
		{"2024-01-01", "2024-12-30", ErrInvalidRange},
		{"0001-01-01", "9999-12-31", ErrInvalidRange},
	} {
		if _, err := client.WeightEntries(context.Background(), tc.start, tc.end); !errors.Is(err, tc.want) {
			t.Fatalf("invalid range accepted: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.WeightEntries(ctx, "2026-12-01", "2026-12-01"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid or canceled read authenticated")
	}
}
