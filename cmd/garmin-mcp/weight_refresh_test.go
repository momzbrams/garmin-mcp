package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticWeightRefresher struct {
	state garmin.WeightRefresh
	err   error
	query garmin.WeightRefreshQuery
}

func (s *syntheticWeightRefresher) RefreshWeightHistory(_ context.Context, q garmin.WeightRefreshQuery) (garmin.WeightRefresh, error) {
	s.query = q
	return s.state, s.err
}
func TestWeightRefreshCommandOutput(t *testing.T) {
	fake := &syntheticWeightRefresher{state: garmin.WeightRefresh{Revision: 1, ProcessedDays: 31, SeenDates: []string{"2024-01-01", "2024-01-31"}, Added: 1, Data: []garmin.WeightEntry{{CalendarDate: "2024-01-01"}, {CalendarDate: "2024-01-31"}}}}
	q := garmin.WeightRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-01-31", RefreshStartDate: "2024-01-01", RefreshEndDate: "2024-03-03", Revision: 1, MaxBatches: 1}
	var out bytes.Buffer
	if err := runWeightRefresh(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"revision\":1,\"weight_count\":2,\"added\":1,\"updated\":0,\"unchanged\":1,\"processed_days\":31,\"complete\":false}\n" {
		t.Fatalf("progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private"), garmin.ErrRefreshRevision, garmin.ErrWeightRefreshSource, garmin.ErrInvalidConfig, garmin.ErrImportState, garmin.ErrImportLimit} {
		out.Reset()
		fake.err = failure
		if err := runWeightRefresh(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failure exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runWeightRefresh(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}
func TestWeightRefreshCommandValidation(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	base := []string{"-refresh-weight", "-start-date=2024-01-01", "-end-date=2024-01-31", "-refresh-start-date=2024-01-01", "-refresh-end-date=2024-03-03", "-refresh-revision=1"}
	for _, extra := range [][]string{{"-refresh-revision=0"}, {"-refresh-start-date=2023-12-31"}, {"-refresh-end-date=9999-12-31"}, {"-max-batches=0"}, {"-max-batches=21"}, {"-max-pages=5"}, {"-page-size=99"}, {"-max-items=5"}, {"-transport=http"}, {"-refresh-activities"}, {"-refresh-stress"}, {"-refresh-body-battery"}, {"-refresh-hrv"}, {"-refresh-daily-summary"}, {"-import-daily-summary"}, {"-refresh-sleep"}, {"-import-sleep"}, {"-import-activities"}, {"-import-activity-range"}, {"-import-activity-details"}, {"-import-activity-workouts"}, {"-import-hrv"}, {"-import-body-battery"}, {"-import-stress"}, {"-import-heart-rate"}, {"-import-weight"}, {"-refresh-heart-rate"}, {"-import-spo2"}, {"-refresh-spo2"}, {"-import-vo2-max"}} {
		args := append(append([]string{}, base...), extra...)
		if err := run(context.Background(), args); err == nil || strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
			t.Fatalf("invalid refresh arguments reached configuration: %v", err)
		}
	}
	for _, args := range [][]string{{"-refresh-weight"}, {"-refresh-start-date=2024-01-01"}, {"-refresh-end-date=2024-03-03"}, {"-refresh-revision=1"}} {
		if err := run(context.Background(), args); err == nil {
			t.Fatal("incomplete/misplaced refresh flags accepted")
		}
	}
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
		t.Fatalf("persistence not required: %v", err)
	}
	t.Setenv("GARMIN_CACHE_DIR", t.TempDir())
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "completed matching -import-weight") {
		t.Fatalf("source requirement missing: %v", err)
	}
}
