package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticActivityRangeImporter struct {
	state garmin.ActivityRangeImport
	err   error
	query garmin.ActivityRangeImportQuery
}

func (s *syntheticActivityRangeImporter) ImportActivityRangeHistory(_ context.Context, q garmin.ActivityRangeImportQuery) (garmin.ActivityRangeImport, error) {
	s.query = q
	return s.state, s.err
}

func TestActivityRangeImportCommandOutput(t *testing.T) {
	id := int64(123)
	fake := &syntheticActivityRangeImporter{state: garmin.ActivityRangeImport{ProcessedDays: 366, RawRows: 3, NextStart: 1, Activities: []garmin.Activity{{ActivityID: &id}}}}
	q := garmin.ActivityRangeImportQuery{StartDate: "2024-01-01", EndDate: "2026-01-02", PageSize: 2, MaxPages: 5}
	var out bytes.Buffer
	if err := runActivityRangeImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"activity_count\":1,\"processed_days\":366,\"next_start\":1,\"raw_rows\":3,\"complete\":false}\n" {
		t.Fatalf("progress output: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private"), garmin.ErrInvalidConfig, garmin.ErrImportState, garmin.ErrImportLimit} {
		fake.err = failure
		out.Reset()
		if err := runActivityRangeImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failure exposed details or success")
		}
	}
	fake.err = nil
	if err := runActivityRangeImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output error ignored")
	}
}

func TestActivityRangeImportCommandValidation(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, extra := range [][]string{{"-max-pages=0"}, {"-max-pages=21"}, {"-page-size=0"}, {"-page-size=100"}, {"-transport=http"}, {"-max-batches=5"}, {"-import-activities"}, {"-import-sleep"}, {"-import-daily-summary"}, {"-import-hrv"}, {"-import-body-battery"}, {"-import-stress"}, {"-import-heart-rate"}, {"-import-spo2"}, {"-import-weight"}, {"-import-vo2-max"}} {
		args := append([]string{"-import-activity-range", "-start-date=2024-01-01", "-end-date=2026-01-02"}, extra...)
		if err := run(context.Background(), args); err == nil || err.Error() != "invalid activity range import arguments" {
			t.Fatalf("invalid flags reached configuration: %v", err)
		}
	}
	if err := run(context.Background(), []string{"-import-activity-range"}); err == nil {
		t.Fatal("missing dates accepted")
	}
	if err := run(context.Background(), []string{"-import-activity-range", "-start-date=2024-01-01", "-end-date=2026-01-02"}); err == nil || !strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
		t.Fatalf("persistence not required: %v", err)
	}
}
