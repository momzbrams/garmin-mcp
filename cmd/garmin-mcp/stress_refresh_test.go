package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticStressRefresher struct {
	state garmin.StressRefresh
	err   error
	query garmin.StressRefreshQuery
}

func (s *syntheticStressRefresher) RefreshStressHistory(_ context.Context, q garmin.StressRefreshQuery) (garmin.StressRefresh, error) {
	s.query = q
	return s.state, s.err
}
func TestStressRefreshCommandOutput(t *testing.T) {
	fake := &syntheticStressRefresher{state: garmin.StressRefresh{Revision: 1, ProcessedDays: 28, SeenDates: []string{"2024-01-01", "2024-01-28"}, Added: 1, Data: []garmin.StressSummary{{CalendarDate: "2024-01-01"}, {CalendarDate: "2024-01-28"}}}}
	q := garmin.StressRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-01-28", RefreshStartDate: "2024-01-01", RefreshEndDate: "2024-02-26", Revision: 1, MaxBatches: 1}
	var out bytes.Buffer
	if err := runStressRefresh(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"revision\":1,\"stress_count\":2,\"added\":1,\"updated\":0,\"unchanged\":1,\"processed_days\":28,\"complete\":false}\n" {
		t.Fatalf("progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private"), garmin.ErrRefreshRevision, garmin.ErrStressRefreshSource, garmin.ErrInvalidConfig, garmin.ErrImportState, garmin.ErrImportLimit} {
		out.Reset()
		fake.err = failure
		if err := runStressRefresh(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failure exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runStressRefresh(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}
func TestStressRefreshCommandValidation(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	base := []string{"-refresh-stress", "-start-date=2024-01-01", "-end-date=2024-01-28", "-refresh-start-date=2024-01-01", "-refresh-end-date=2024-02-26", "-refresh-revision=1"}
	for _, extra := range [][]string{{"-refresh-revision=0"}, {"-refresh-start-date=2023-12-31"}, {"-refresh-end-date=9999-12-31"}, {"-max-batches=0"}, {"-max-batches=21"}, {"-max-pages=5"}, {"-page-size=99"}, {"-max-items=5"}, {"-transport=http"}, {"-refresh-activities"}, {"-refresh-body-battery"}, {"-import-body-battery"}, {"-refresh-sleep"}, {"-refresh-daily-summary"}, {"-refresh-hrv"}, {"-import-sleep"}, {"-import-activities"}, {"-import-activity-range"}, {"-import-activity-details"}, {"-import-activity-workouts"}, {"-import-stress"}, {"-import-daily-summary"}, {"-import-hrv"}, {"-import-heart-rate"}, {"-import-spo2"}, {"-import-weight"}, {"-import-vo2-max"}} {
		args := append(append([]string{}, base...), extra...)
		if err := run(context.Background(), args); err == nil || strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
			t.Fatalf("invalid refresh arguments reached configuration: %v", err)
		}
	}
	for _, args := range [][]string{{"-refresh-stress"}, {"-refresh-start-date=2024-01-01"}, {"-refresh-end-date=2024-02-26"}, {"-refresh-revision=1"}} {
		if err := run(context.Background(), args); err == nil {
			t.Fatal("incomplete/misplaced refresh flags accepted")
		}
	}
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
		t.Fatalf("persistence not required: %v", err)
	}
	t.Setenv("GARMIN_CACHE_DIR", t.TempDir())
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "completed matching -import-stress") {
		t.Fatalf("source requirement missing: %v", err)
	}
}
