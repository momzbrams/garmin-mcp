package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticStressImporter struct {
	state garmin.StressImport
	err   error
	query garmin.StressImportQuery
}

func (s *syntheticStressImporter) ImportStressHistory(_ context.Context, q garmin.StressImportQuery) (garmin.StressImport, error) {
	s.query = q
	return s.state, s.err
}

func TestStressImportCommandOutput(t *testing.T) {
	fake := &syntheticStressImporter{state: garmin.StressImport{ProcessedDays: 28, Data: []garmin.StressSummary{{CalendarDate: "2024-01-01"}}}}
	q := garmin.StressImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 1}
	var out bytes.Buffer
	if err := runStressImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"stress_count\":1,\"processed_days\":28,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runStressImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runStressImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestStressImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-stress"},
		{"-max-batches=5"},
		{"-import-stress", "-import-activities"},
		{"-import-stress", "-import-sleep"},
		{"-import-stress", "-import-daily-summary"},
		{"-import-stress", "-import-hrv"},
		{"-import-stress", "-import-body-battery"},
		{"-import-stress", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-stress", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-stress", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-stress", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-stress", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence is required before fetching.
		{"-import-activities", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=5"},
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid stress import accepted: %v", args)
		}
	}
}

func TestStressImportModesAreExclusive(t *testing.T) {
	for _, mode := range []string{"-import-activities", "-import-sleep", "-import-daily-summary", "-import-hrv", "-import-body-battery"} {
		args := []string{"-import-stress", mode, "-start-date=2024-01-01", "-end-date=2024-03-03"}
		if err := run(context.Background(), args); err == nil || err.Error() != "invalid stress import arguments" {
			t.Fatalf("conflicting mode reached configuration: %v", err)
		}
	}
}
