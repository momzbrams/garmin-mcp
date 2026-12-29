package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticHRVImporter struct {
	state garmin.HRVImport
	err   error
	query garmin.HRVImportQuery
}

func (s *syntheticHRVImporter) ImportHRVHistory(_ context.Context, q garmin.HRVImportQuery) (garmin.HRVImport, error) {
	s.query = q
	return s.state, s.err
}

func TestHRVImportCommandOutput(t *testing.T) {
	fake := &syntheticHRVImporter{state: garmin.HRVImport{ProcessedDays: 1, Data: []garmin.HRV{{Summary: &garmin.HRVSummary{CalendarDate: "2024-01-01"}}}}}
	q := garmin.HRVImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 1}
	var out bytes.Buffer
	if err := runHRVImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"hrv_count\":1,\"processed_days\":1,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runHRVImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runHRVImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestHRVImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-hrv"},
		{"-import-hrv", "-import-sleep"},
		{"-import-hrv", "-import-daily-summary"},
		{"-import-hrv", "-import-activities"},
		{"-import-hrv", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-hrv", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-hrv", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=0"},
		{"-import-hrv", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-hrv", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-hrv", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence required, no upstream request.
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid HRV import accepted: %v", args)
		}
	}
}
