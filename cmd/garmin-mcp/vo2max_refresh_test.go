package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticVO2MaxRefresher struct {
	state garmin.VO2MaxRefresh
	err   error
	query garmin.VO2MaxRefreshQuery
}

func (s *syntheticVO2MaxRefresher) RefreshVO2MaxHistory(_ context.Context, q garmin.VO2MaxRefreshQuery) (garmin.VO2MaxRefresh, error) {
	s.query = q
	return s.state, s.err
}
func TestVO2MaxRefreshCommandOutput(t *testing.T) {
	fake := &syntheticVO2MaxRefresher{state: garmin.VO2MaxRefresh{Revision: 1, ProcessedDays: 31, SeenMeasurements: []string{"2024-01-01:0", "2024-01-31:1"}, Added: 1, Data: []garmin.VO2MaxSummary{{Generic: &garmin.VO2MaxMeasurement{CalendarDate: "2024-01-01"}}, {Cycling: &garmin.VO2MaxMeasurement{CalendarDate: "2024-01-31"}}}}}
	q := garmin.VO2MaxRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-01-31", RefreshStartDate: "2024-01-01", RefreshEndDate: "2024-03-03", Revision: 1, MaxBatches: 1}
	var out bytes.Buffer
	if err := runVO2MaxRefresh(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"revision\":1,\"vo2_max_count\":2,\"added\":1,\"updated\":0,\"unchanged\":1,\"processed_days\":31,\"complete\":false}\n" {
		t.Fatalf("progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private"), garmin.ErrRefreshRevision, garmin.ErrVO2MaxRefreshSource, garmin.ErrInvalidConfig, garmin.ErrImportState, garmin.ErrImportLimit} {
		out.Reset()
		fake.err = failure
		if err := runVO2MaxRefresh(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failure exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runVO2MaxRefresh(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}
func TestVO2MaxRefreshCommandValidation(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	base := []string{"-refresh-vo2-max", "-start-date=2024-01-01", "-end-date=2024-01-31", "-refresh-start-date=2024-01-01", "-refresh-end-date=2024-03-03", "-refresh-revision=1"}
	for _, extra := range [][]string{{"-refresh-revision=0"}, {"-refresh-start-date=2023-12-31"}, {"-refresh-end-date=9999-12-31"}, {"-max-batches=0"}, {"-max-batches=21"}, {"-max-pages=5"}, {"-page-size=99"}, {"-max-items=5"}, {"-transport=http"}, {"-refresh-activities"}, {"-refresh-stress"}, {"-refresh-body-battery"}, {"-refresh-hrv"}, {"-refresh-daily-summary"}, {"-import-daily-summary"}, {"-refresh-sleep"}, {"-import-sleep"}, {"-import-activities"}, {"-import-activity-range"}, {"-import-activity-details"}, {"-import-activity-workouts"}, {"-import-hrv"}, {"-import-body-battery"}, {"-import-stress"}, {"-import-heart-rate"}, {"-import-vo2-max"}, {"-refresh-heart-rate"}, {"-import-spo2"}, {"-refresh-spo2"}, {"-import-weight"}, {"-refresh-weight"}} {
		args := append(append([]string{}, base...), extra...)
		if err := run(context.Background(), args); err == nil || strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
			t.Fatalf("invalid refresh arguments reached configuration: %v", err)
		}
	}
	for _, args := range [][]string{{"-refresh-vo2-max"}, {"-refresh-start-date=2024-01-01"}, {"-refresh-end-date=2024-03-03"}, {"-refresh-revision=1"}} {
		if err := run(context.Background(), args); err == nil {
			t.Fatal("incomplete/misplaced refresh flags accepted")
		}
	}
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
		t.Fatalf("persistence not required: %v", err)
	}
	t.Setenv("GARMIN_CACHE_DIR", t.TempDir())
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "completed matching -import-vo2-max") {
		t.Fatalf("source requirement missing: %v", err)
	}
}
