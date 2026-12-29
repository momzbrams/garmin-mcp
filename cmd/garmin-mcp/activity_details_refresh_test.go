package main

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

type syntheticActivityDetailsRefresher struct {
	state garmin.ActivityDetailsRefresh
	err   error
	query garmin.ActivityDetailsRefreshQuery
}

func (s *syntheticActivityDetailsRefresher) RefreshActivityDetailsHistory(_ context.Context, q garmin.ActivityDetailsRefreshQuery) (garmin.ActivityDetailsRefresh, error) {
	s.query = q
	return s.state, s.err
}
func TestActivityDetailsRefreshCommandOutput(t *testing.T) {
	fake := &syntheticActivityDetailsRefresher{state: garmin.ActivityDetailsRefresh{Revision: 1, RefreshIDs: []int64{123, 124, 125, 126}, ProcessedActivities: 3, Updated: 1, Missing: 1, Data: []garmin.ActivityDetailRecord{{ActivityID: 123, Data: &garmin.ActivityDetails{}}, {ActivityID: 124}}}}
	q := garmin.ActivityDetailsRefreshQuery{StartDate: "2024-01-01", EndDate: "2025-01-01", PageSize: 2, RefreshIDs: []int64{123, 124, 125, 126}, Revision: 1, MaxActivities: 3}
	var out bytes.Buffer
	if err := runActivityDetailsRefresh(context.Background(), fake, q, &out); err != nil || !reflect.DeepEqual(fake.query, q) || out.String() != "{\"revision\":1,\"detail_count\":1,\"added\":0,\"updated\":1,\"unchanged\":1,\"missing_count\":1,\"processed_activities\":3,\"total_activities\":4,\"complete\":false}\n" {
		t.Fatalf("progress: %v %s", err, out.String())
	}
	for _, failure := range []error{errors.New("synthetic-private"), garmin.ErrRefreshRevision, garmin.ErrActivityDetailsRefreshSource, garmin.ErrInvalidConfig, garmin.ErrImportState, garmin.ErrImportLimit} {
		fake.err = failure
		out.Reset()
		if err := runActivityDetailsRefresh(context.Background(), fake, q, &out); err == nil || strings.Contains(err.Error(), "synthetic-private") || out.Len() != 0 {
			t.Fatal("failure exposed details or success")
		}
	}
	fake.err = nil
	if err := runActivityDetailsRefresh(context.Background(), fake, q, brokenWriter{}); err == nil {
		t.Fatal("output error ignored")
	}
}
func TestActivityDetailsRefreshCommandValidation(t *testing.T) {
	clearOAuth(t)
	t.Setenv("GARMIN_API_KEY", "synthetic-key")
	t.Setenv("GARMIN_REGION", "global")
	t.Setenv("GARMIN_CACHE_DIR", "")
	base := []string{"-refresh-activity-details", "-start-date=2024-01-01", "-end-date=2025-01-01", "-activity-ids=123,124", "-refresh-revision=1"}
	for _, extra := range [][]string{{"-activity-ids="}, {"-activity-ids=0"}, {"-activity-ids=123,123"}, {"-activity-ids=private"}, {"-activity-ids=9223372036854775808"}, {"-activity-ids=1,"}, {"-activity-ids=01"}, {"-activity-ids=+1"}, {"-refresh-revision=0"}, {"-max-items=0"}, {"-max-items=21"}, {"-page-size=0"}, {"-page-size=100"}, {"-transport=http"}, {"-max-pages=5"}, {"-max-batches=5"}, {"-refresh-start-date=2024-01-01"}, {"-refresh-end-date=2024-01-02"}, {"-refresh-activities"}, {"-refresh-sleep"}, {"-refresh-daily-summary"}, {"-refresh-hrv"}, {"-refresh-body-battery"}, {"-refresh-stress"}, {"-refresh-heart-rate"}, {"-refresh-spo2"}, {"-refresh-weight"}, {"-refresh-vo2-max"}, {"-import-activities"}, {"-import-activity-range"}, {"-import-activity-details"}, {"-import-activity-workouts"}, {"-import-sleep"}, {"-import-daily-summary"}, {"-import-hrv"}, {"-import-body-battery"}, {"-import-stress"}, {"-import-heart-rate"}, {"-import-spo2"}, {"-import-weight"}, {"-import-vo2-max"}} {
		args := append(append([]string{}, base...), extra...)
		if err := run(context.Background(), args); err == nil || err.Error() != "invalid activity details refresh arguments" {
			t.Fatalf("invalid arguments reached config: %v", err)
		}
	}
	for _, args := range [][]string{{"-refresh-activity-details"}, {"-activity-ids=123"}} {
		if err := run(context.Background(), args); err == nil {
			t.Fatal("incomplete/misplaced flags accepted")
		}
	}
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "requires GARMIN_CACHE_DIR") {
		t.Fatalf("persistence not required: %v", err)
	}
	t.Setenv("GARMIN_CACHE_DIR", t.TempDir())
	if err := run(context.Background(), base); err == nil || !strings.Contains(err.Error(), "completed matching -import-activity-details") {
		t.Fatalf("source not required: %v", err)
	}
	if ids, err := parseActivityRefreshIDs("9223372036854775807,1"); err != nil || !reflect.DeepEqual(ids, []int64{9223372036854775807, 1}) {
		t.Fatal("valid IDs changed")
	}
	if _, err := parseActivityRefreshIDs(strings.Repeat("1,", 10000) + "2"); err == nil {
		t.Fatal("excessive ID list accepted")
	}
}
