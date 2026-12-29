package garmin

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestInvalidDatesAndRangesNeverReachGarmin(t *testing.T) {
	t.Parallel()
	client, exchanges := newTestClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	for _, date := range []string{"", "2026-2-01", "2026-02-29", "2026-13-01", "2026-12-01T00:00:00Z", "2026-12-01&key=x", "../profile", "2026-12-01\n"} {
		if _, err := client.DailySummary(context.Background(), date); err != ErrInvalidDate {
			t.Fatal("invalid summary date accepted")
		}
		if _, err := client.DailySleep(context.Background(), date); err != ErrInvalidDate {
			t.Fatal("invalid sleep date accepted")
		}
	}
	for _, test := range []struct {
		start, end string
		want       error
	}{
		{"2026-12-02", "2026-12-01", ErrInvalidRange},
		{"2026-12-01", "2027-01-01", ErrInvalidRange},
		{"2024-02-01", "2024-03-03", ErrInvalidRange},
		{"0001-01-01", "9999-12-31", ErrInvalidRange},
		{"invalid", "2026-12-01", ErrInvalidDate},
		{"2026-12-01", "invalid", ErrInvalidDate},
	} {
		if _, err := client.SleepSummaries(context.Background(), test.start, test.end); !errors.Is(err, test.want) {
			t.Fatalf("invalid range accepted: %v", err)
		}
	}
	if exchanges.Load() != 0 {
		t.Fatal("invalid inputs triggered authentication")
	}
}

func TestInclusiveRangeBoundaries(t *testing.T) {
	t.Parallel()
	for _, dates := range [][2]string{
		{"2026-12-01", "2026-12-01"},
		{"2026-12-01", "2026-12-31"},
		{"2024-02-01", "2024-03-02"},
		{"2026-12-15", "2027-01-14"},
	} {
		if err := validateRange(dates[0], dates[1], 31); err != nil {
			t.Fatalf("valid inclusive range rejected: %v", err)
		}
	}
}
