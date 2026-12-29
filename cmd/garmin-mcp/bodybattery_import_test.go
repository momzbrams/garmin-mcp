package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticBodyBatteryImporter struct {
	state garmin.BodyBatteryImport
	err   error
	query garmin.BodyBatteryImportQuery
}

func (s *syntheticBodyBatteryImporter) ImportBodyBatteryHistory(_ context.Context, q garmin.BodyBatteryImportQuery) (garmin.BodyBatteryImport, error) {
	s.query = q
	return s.state, s.err
}

func TestBodyBatteryImportCommandOutput(t *testing.T) {
	fake := &syntheticBodyBatteryImporter{state: garmin.BodyBatteryImport{ProcessedDays: 31, Data: []garmin.BodyBatteryReport{{Date: "2024-01-01"}}}}
	q := garmin.BodyBatteryImportQuery{StartDate: "2024-01-01", EndDate: "2024-03-03", MaxBatches: 1}
	var out bytes.Buffer
	if err := runBodyBatteryImport(context.Background(), fake, q, &out); err != nil || fake.query != q || out.String() != "{\"body_battery_count\":1,\"processed_days\":31,\"complete\":false}\n" {
		t.Fatalf("unexpected progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private-error"), garmin.ErrInvalidConfig, garmin.ErrImportLimit, garmin.ErrImportState} {
		out.Reset()
		fake.err = failure
		if err := runBodyBatteryImport(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failed import exposed details or emitted success")
		}
	}
	fake.err = nil
	if err := runBodyBatteryImport(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output failure ignored")
	}
}

func TestBodyBatteryImportInvalidCommandArguments(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	for _, args := range [][]string{
		{"-import-body-battery"},
		{"-max-batches=5"},
		{"-import-body-battery", "-import-activities"},
		{"-import-body-battery", "-import-sleep"},
		{"-import-body-battery", "-import-daily-summary"},
		{"-import-body-battery", "-import-hrv"},
		{"-import-body-battery", "-start-date=2024-01-01", "-end-date=2024-03-03", "-transport=http"},
		{"-import-body-battery", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=21"},
		{"-import-body-battery", "-start-date=2024-01-01", "-end-date=2024-03-03", "-page-size=99"},
		{"-import-body-battery", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-pages=5"},
		{"-import-body-battery", "-start-date=2024-01-01", "-end-date=2024-03-03"}, // Persistence is required before fetching.
		{"-import-activities", "-start-date=2024-01-01", "-end-date=2024-03-03", "-max-batches=5"},
	} {
		if err := run(context.Background(), args); err == nil {
			t.Fatalf("invalid Body Battery import accepted: %v", args)
		}
	}
}
