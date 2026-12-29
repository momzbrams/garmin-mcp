package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticVO2MaxImporter struct {
	state garmin.VO2MaxImport
	err   error
	query garmin.VO2MaxImportQuery
}

func (s *syntheticVO2MaxImporter) ImportVO2MaxHistory(_ context.Context, q garmin.VO2MaxImportQuery) (garmin.VO2MaxImport, error) {
	s.query = q
	return s.state, s.err
}

func TestVO2MaxImportCommandOutput(t *testing.T) {
	fake := &syntheticVO2MaxImporter{state: garmin.VO2MaxImport{ProcessedDays: 31, Data: []garmin.VO2MaxSummary{{Generic: &garmin.VO2MaxMeasurement{CalendarDate: "2024-01-01"}}}}}
	q := garmin.VO2MaxImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 1}
	var out bytes.Buffer
	if err := runVO2MaxImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"vo2_max_count\":1,\"processed_days\":31,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runVO2MaxImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runVO2MaxImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestVO2MaxImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-vo2-max"},
		{"-max-batches=5"},
		{"-import-vo2-max", "-import-activities"},
		{"-import-vo2-max", "-import-sleep"},
		{"-import-vo2-max", "-import-daily-summary"},
		{"-import-vo2-max", "-import-hrv"},
		{"-import-vo2-max", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-vo2-max", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-vo2-max", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-vo2-max", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-vo2-max", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence is required before fetching.
		{"-import-activities", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=5"},
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid VO2 max import accepted: %v", args)
		}
	}
}

func TestVO2MaxImportModesAreExclusive(t *testing.T) {
	for _, mode := range []string{"-import-activities", "-import-sleep", "-import-daily-summary", "-import-hrv", "-import-body-battery", "-import-stress", "-import-heart-rate", "-import-spo2", "-import-weight"} {
		args := []string{"-import-vo2-max", mode, "-start-date=2024-01-01", "-end-date=2024-03-03"}
		if err := run(context.Background(), args); err == nil || err.Error() != "invalid VO2 max import arguments" {
			t.Fatalf("conflicting mode reached configuration: %v", err)
		}
	}
}
