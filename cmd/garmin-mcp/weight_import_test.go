package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticWeightImporter struct {
	state garmin.WeightImport
	err   error
	query garmin.WeightImportQuery
}

func (s *syntheticWeightImporter) ImportWeightHistory(_ context.Context, q garmin.WeightImportQuery) (garmin.WeightImport, error) {
	s.query = q
	return s.state, s.err
}

func TestWeightImportCommandOutput(t *testing.T) {
	fake := &syntheticWeightImporter{state: garmin.WeightImport{ProcessedDays: 364, Data: []garmin.WeightEntry{{CalendarDate: "2024-01-01"}}}}
	q := garmin.WeightImportQuery{StartDate: "2024-01-01", EndDate: "2025-12-29", MaxBatches: 1}
	var out bytes.Buffer
	if err := runWeightImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"weight_count\":1,\"processed_days\":364,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runWeightImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runWeightImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestWeightImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-weight"},
		{"-max-batches=5"},
		{"-import-weight", "-import-activities"},
		{"-import-weight", "-import-sleep"},
		{"-import-weight", "-import-daily-summary"},
		{"-import-weight", "-import-hrv"},
		{"-import-weight", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-weight", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-weight", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-weight", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-weight", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence is required before fetching.
		{"-import-activities", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=5"},
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid weight import accepted: %v", args)
		}
	}
}

func TestWeightImportModesAreExclusive(t *testing.T) {
	for _, mode := range []string{"-import-activities", "-import-sleep", "-import-daily-summary", "-import-hrv", "-import-body-battery", "-import-stress", "-import-heart-rate", "-import-spo2"} {
		args := []string{"-import-weight", mode, "-start-date=2024-01-01", "-end-date=2024-03-03"}
		if err := run(context.Background(), args); err == nil || err.Error() != "invalid weight import arguments" {
			t.Fatalf("conflicting mode reached configuration: %v", err)
		}
	}
}
