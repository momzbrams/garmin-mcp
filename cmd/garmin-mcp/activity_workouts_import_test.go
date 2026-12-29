package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticActivityWorkoutsImporter struct {
	state garmin.ActivityWorkoutsImport
	err   error
	query garmin.ActivityWorkoutsImportQuery
}

func (s *syntheticActivityWorkoutsImporter) ImportActivityWorkoutsHistory(_ context.Context, q garmin.ActivityWorkoutsImportQuery) (garmin.ActivityWorkoutsImport, error) {
	s.query = q
	return s.state, s.err
}
func TestActivityWorkoutsImportCommandOutput(t *testing.T) {
	fake := &syntheticActivityWorkoutsImporter{state: garmin.ActivityWorkoutsImport{SourceIDs: []int64{123, 124, 125, 126}, ProcessedActivities: 3, Data: []garmin.ActivityWorkoutRecord{{ActivityID: 123, Data: []garmin.ActivityWorkout{{Sport: "RUNNING"}, {Sport: "CYCLING"}}}, {ActivityID: 124}, {ActivityID: 125, Data: []garmin.ActivityWorkout{}}}}}
	q := garmin.ActivityWorkoutsImportQuery{StartDate: "2024-01-01", EndDate: "2025-01-01", PageSize: 2, MaxActivities: 1}
	var out bytes.Buffer
	if err := runActivityWorkoutsImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"workout_count\":2,\"empty_count\":1,\"missing_count\":1,\"processed_activities\":3,\"total_activities\":4,\"complete\":false}\n" {
		t.Fatalf("progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private"), garmin.ErrImportSource, garmin.ErrInvalidConfig, garmin.ErrImportState, garmin.ErrImportLimit} {
		fake.err = failure
		out.Reset()
		if err := runActivityWorkoutsImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failure exposed details or success")
		}
	}
	fake.err = nil
	if err := runActivityWorkoutsImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output error ignored")
	}
}
func TestActivityWorkoutsImportCommandValidation(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, extra := range [][]string{{"-max-items=0"}, {"-max-items=21"}, {"-page-size=0"}, {"-page-size=100"}, {"-transport=http"}, {"-max-pages=5"}, {"-max-batches=5"}, {"-import-activity-details"}, {"-import-activities"}, {"-import-activity-range"}, {"-import-sleep"}, {"-import-daily-summary"}, {"-import-hrv"}, {"-import-body-battery"}, {"-import-stress"}, {"-import-heart-rate"}, {"-import-spo2"}, {"-import-weight"}, {"-import-vo2-max"}} {
		args := append([]string{"-import-activity-workouts", "-start-date=2024-01-01", "-end-date=2025-01-01"}, extra...)
		if err := run(context.Background(), args); err == nil || err.Error() != "invalid activity workouts import arguments" {
			t.Fatalf("invalid flags reached configuration: %v", err)
		}
	}
	if err := run(context.Background(), []string{"-import-activity-workouts"}); err == nil {
		t.Fatal("missing dates accepted")
	}
	if err := run(context.Background(), []string{"-max-items=5"}); err == nil {
		t.Fatal("unrelated max-items accepted")
	}
	if err := run(context.Background(), []string{"-import-activity-workouts", "-start-date=2024-01-01", "-end-date=2025-01-01"}); err == nil || !strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
		t.Fatalf("persistence not required: %v", err)
	}
	t.Setenv("GARMIN_CACHE_DIR", t.TempDir())
	if err := run(context.Background(), []string{"-import-activity-workouts", "-start-date=2024-01-01", "-end-date=2025-01-01"}); err == nil || !strings.Contains(err.Error(), "completed matching -import-activity-range") {
		t.Fatalf("missing source not explained: %v", err)
	}
}
