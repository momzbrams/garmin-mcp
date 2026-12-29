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

func TestBodyBatteryReportsContract(t *testing.T) {
	t.Parallel()
	for _, dates := range [][2]string{{"2026-12-01", "2026-12-01"}, {"2026-12-01", "2026-12-31"}, {"2024-02-01", "2024-03-02"}, {"2026-12-15", "2027-01-14"}} {
		t.Run(dates[0]+"/"+dates[1], func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.URL.Path != "/wellness-service/wellness/bodyBattery/reports/daily" || q.Get("startDate") != dates[0] || q.Get("endDate") != dates[1] || len(q) != 2 {
					t.Error("incorrect Body Battery request")
				}
				fmt.Fprintf(w, `[{"date":%q,"charged":0,"drained":25,"userProfileId":123,"startTimestampGMT":"private-time","bodyBatteryValuesArray":[[123,50]],"bodyBatteryValueDescriptorDTOList":[{"bodyBatteryValueDescriptorKey":"private"}],"bodyBatteryDynamicFeedbackEvent":{"feedbackShortType":"private"},"bodyBatteryActivityEvent":[{"shortFeedback":"private"}],"gps":{"latitude":45}},{"drained":null}]`, dates[0])
			})
			reports, err := client.BodyBatteryReports(context.Background(), dates[0], dates[1])
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 2 || reports[0].Date != dates[0] || reports[0].Charged == nil || *reports[0].Charged != 0 || reports[0].Drained == nil || *reports[0].Drained != 25 || reports[1].Charged != nil || reports[1].Drained != nil {
				t.Fatalf("incorrect measurements: %+v", reports)
			}
			b, _ := json.Marshal(reports)
			for _, excluded := range []string{"private", "gps", "latitude", "userProfile", "Timestamp", "bodyBatteryValues", "Descriptor", "Feedback", "Event"} {
				if strings.Contains(string(b), excluded) {
					t.Fatalf("retained excluded field %s", excluded)
				}
			}
		})
	}
}

func TestBodyBatteryReportsErrors(t *testing.T) {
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
		{"wrong measurement", `[{"charged":"secret"}]`, 200, ErrInvalidResponse},
		{"invalid date", `[{"date":"private-secret"}]`, 200, ErrInvalidResponse},
		{"out of range", `[{"date":"2026-12-02"}]`, 200, ErrInvalidResponse},
		{"forbidden", `private-secret`, 403, &HTTPError{StatusCode: 403}},
		{"rate limited", `private-secret`, 429, &HTTPError{StatusCode: 429}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "999")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})
			got, err := client.BodyBatteryReports(context.Background(), "2026-12-01", "2026-12-01")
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

func TestBodyBatteryReportsInvalidInput(t *testing.T) {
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
		if _, err := client.BodyBatteryReports(context.Background(), tc.start, tc.end); !errors.Is(err, tc.want) {
			t.Fatalf("invalid range accepted: %v", err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.BodyBatteryReports(ctx, "2026-12-01", "2026-12-01"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored")
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid or canceled read authenticated")
	}
}
