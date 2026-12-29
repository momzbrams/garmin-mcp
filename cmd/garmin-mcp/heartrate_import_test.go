package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticHeartRateImporter struct {
	state garmin.HeartRateImport
	err   error
	query garmin.HeartRateImportQuery
}

func (s *syntheticHeartRateImporter) ImportHeartRateHistory(_ context.Context, q garmin.HeartRateImportQuery) (garmin.HeartRateImport, error) {
	s.query = q
	return s.state, s.err
}

func TestHeartRateImportCommandOutput(t *testing.T) {
	fake := &syntheticHeartRateImporter{state: garmin.HeartRateImport{ProcessedDays: 1, Data: []garmin.HeartRate{{CalendarDate: &garmin.LocalCalendarDate{LocalDate: "2024-01-01"}}}}}
	q := garmin.HeartRateImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 1}
	var out bytes.Buffer
	if err := runHeartRateImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"heart_rate_count\":1,\"processed_days\":1,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runHeartRateImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runHeartRateImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestHeartRateImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-heart-rate"},
		{"-import-heart-rate", "-import-sleep"},
		{"-import-heart-rate", "-import-daily-summary"},
		{"-import-heart-rate", "-import-activities"},
		{"-import-heart-rate", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-heart-rate", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-heart-rate", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=0"},
		{"-import-heart-rate", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-heart-rate", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-heart-rate", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence required, no upstream request.
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid HeartRate import accepted: %v", args)
		}
	}
}

func TestHeartRateImportModesAreExclusive(t *testing.T) {
	for _, mode := range []string{"-import-activities", "-import-sleep", "-import-daily-summary", "-import-hrv", "-import-body-battery", "-import-stress"} {
		args := []string{"-import-heart-rate", mode, "-start-date=2024-01-01", "-end-date=2024-03-03"}
		if err := run(context.Background(), args); err == nil || err.Error() != "invalid heart rate import arguments" {
			t.Fatalf("conflicting mode reached configuration: %v", err)
		}
	}
}
