package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticSummaryImporter struct {
	state garmin.SummaryImport
	err   error
	query garmin.SummaryImportQuery
}

func (s *syntheticSummaryImporter) ImportDailySummaryHistory(_ context.Context, q garmin.SummaryImportQuery) (garmin.SummaryImport, error) {
	s.query = q
	return s.state, s.err
}

func TestSummaryImportCommandOutput(t *testing.T) {
	fake := &syntheticSummaryImporter{state: garmin.SummaryImport{ProcessedDays: 1, Data: []garmin.DailySummary{{CalendarDate: "2024-01-01"}}}}
	q := garmin.SummaryImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 1}
	var out bytes.Buffer
	if err := runSummaryImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"summary_count\":1,\"processed_days\":1,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runSummaryImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runSummaryImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestSummaryImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-daily-summary"},
		{"-import-daily-summary", "-import-sleep"},
		{"-import-daily-summary", "-import-activities"},
		{"-import-daily-summary", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-daily-summary", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-daily-summary", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=0"},
		{"-import-daily-summary", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-daily-summary", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-daily-summary", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence required, no upstream request.
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid summary import accepted: %v", args)
		}
	}
}
