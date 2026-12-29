package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticActivityRefresher struct {
	state garmin.ActivityRefresh
	err   error
	query garmin.ActivityRefreshQuery
}

func (s *syntheticActivityRefresher) RefreshActivityHistory(_ context.Context, q garmin.ActivityRefreshQuery) (garmin.ActivityRefresh, error) {
	s.query = q
	return s.state, s.err
}
func TestActivityRefreshCommandOutput(t *testing.T) {
	id := int64(1)
	fake := &syntheticActivityRefresher{state: garmin.ActivityRefresh{Revision: 1, NextStart: 2, SeenIDs: []int64{1, 2}, Added: 1, Activities: []garmin.Activity{{ActivityID: &id}, {}}}}
	q := garmin.ActivityRefreshQuery{StartDate: "2024-01-01", EndDate: "2024-12-31", RefreshStartDate: "2025-01-01", RefreshEndDate: "2025-01-03", Revision: 1, PageSize: 2, MaxPages: 5}
	var out bytes.Buffer
	if err := runActivityRefresh(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"revision\":1,\"activity_count\":2,\"added\":1,\"updated\":0,\"unchanged\":1,\"next_start\":2,\"complete\":false}\n" {
		t.Fatalf("progress output: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private"), garmin.ErrRefreshRevision, garmin.ErrImportSource, garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runActivityRefresh(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failure exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runActivityRefresh(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output error ignored")
	}
}
func TestActivityRefreshCommandValidation(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	base := []string{"-refresh-activities", "-start-date=2024-01-01", "-end-date=2024-12-31", "-refresh-start-date=2025-01-01", "-refresh-end-date=2025-01-03", "-refresh-revision=1"}
	for _, extra := range [][]string{{"-refresh-revision=0"}, {"-refresh-start-date=2023-01-01"}, {"-refresh-end-date=2026-01-02"}, {"-max-pages=0"}, {"-max-pages=21"}, {"-page-size=0"}, {"-page-size=100"}, {"-max-items=5"}, {"-max-batches=5"}, {"-transport=http"}, {"-import-activities"}, {"-import-activity-range"}, {"-import-activity-details"}, {"-import-activity-workouts"}, {"-import-sleep"}, {"-import-daily-summary"}, {"-import-hrv"}, {"-import-body-battery"}, {"-import-stress"}, {"-import-heart-rate"}, {"-import-spo2"}, {"-import-weight"}, {"-import-vo2-max"}} {
		args := append(append([]string{}, base...), extra...)
		if err := run(context.Background(), args); err == nil || strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
			t.Fatalf("invalid refresh arguments reached configuration: %v", err)
		}
	}
	for _, args := range [][]string{{"-refresh-activities"}, {"-refresh-start-date=2025-01-01"}, {"-refresh-end-date=2025-01-03"}, {"-refresh-revision=1"}} {
		if err := run(context.Background(), args); err == nil {
			t.Fatal("incomplete/misplaced refresh flags accepted")
		}
	}
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
		t.Fatalf("persistence not required: %v", err)
	}
	t.Setenv("GARMIN_CACHE_DIR", t.TempDir())
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "completed matching -import-activity-range") {
		t.Fatalf("source requirement missing: %v", err)
	}
}
