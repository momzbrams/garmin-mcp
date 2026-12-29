package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticSleepImporter struct {
	state garmin.SleepImport
	err   error
	query garmin.SleepImportQuery
}

func (s *syntheticSleepImporter) ImportSleepHistory(_ context.Context, q garmin.SleepImportQuery) (garmin.SleepImport, error) {
	s.query = q
	return s.state, s.err
}

func TestSleepImportCommandOutput(t *testing.T) {
	fake := &syntheticSleepImporter{state: garmin.SleepImport{ProcessedDays: 31, Data: []garmin.Sleep{{CalendarDate: "2024-01-01"}}}}
	q := garmin.SleepImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 1}
	var out bytes.Buffer
	if err := runSleepImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"sleep_count\":1,\"processed_days\":31,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runSleepImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runSleepImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestSleepImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-sleep"},
		{"-max-batches=5"},
		{"-import-sleep", "-import-activities"},
		{"-import-sleep", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-sleep", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-sleep", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-sleep", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-sleep", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence is required before fetching.
		{"-import-activities", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=5"},
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid sleep import accepted: %v", args)
		}
	}
}
