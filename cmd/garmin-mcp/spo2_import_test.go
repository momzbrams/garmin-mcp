package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticSpO2Importer struct {
	state garmin.SpO2Import
	err   error
	query garmin.SpO2ImportQuery
}

func (s *syntheticSpO2Importer) ImportSpO2History(_ context.Context, q garmin.SpO2ImportQuery) (garmin.SpO2Import, error) {
	s.query = q
	return s.state, s.err
}

func TestSpO2ImportCommandOutput(t *testing.T) {
	fake := &syntheticSpO2Importer{state: garmin.SpO2Import{ProcessedDays: 1, Data: []garmin.SpO2{{CalendarDate: "2024-01-01"}}}}
	q := garmin.SpO2ImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 1}
	var out bytes.Buffer
	if err := runSpO2Import(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"spo2_count\":1,\"processed_days\":1,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runSpO2Import(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runSpO2Import(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestSpO2ImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-spo2"},
		{"-import-spo2", "-import-sleep"},
		{"-import-spo2", "-import-daily-summary"},
		{"-import-spo2", "-import-activities"},
		{"-import-spo2", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-spo2", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-spo2", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=0"},
		{"-import-spo2", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-spo2", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-spo2", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence required, no upstream request.
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid SpO2 import accepted: %v", args)
		}
	}
}

func TestSpO2ImportModesAreExclusive(t *testing.T) {
	for _, mode := range []string{"-import-activities", "-import-sleep", "-import-daily-summary", "-import-hrv", "-import-body-battery", "-import-stress", "-import-heart-rate"} {
		args := []string{"-import-spo2", mode, "-start-date=2024-01-01", "-end-date=2024-03-03"}
		if err := run(context.Background(), args); err == nil || err.Error() != "invalid SpO2 import arguments" {
			t.Fatalf("conflicting mode reached configuration: %v", err)
		}
	}
}
