package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/analysis"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
)

func callPeriodTool[T any](t *testing.T, session *mcp.ClientSession, name string, args map[string]any) T {
	t.Helper()
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || result.IsError {
		t.Fatalf("%s failed: %v %v", name, result, err)
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private", "latitude", "synthetic-key", "userProfile", "activityId", "gps", "startTimeLocal"} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("%s returned excluded fields", name)
		}
	}
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func exerciseHealthAndSportReports(t *testing.T, session *mcp.ClientSession) {
	t.Helper()
	const start, end = "2026-12-29", "2026-12-30"
	for _, group := range []string{"recovery", "cardiovascular", "body_composition", "aerobic_fitness"} {
		period := callPeriodTool[analysis.HealthPeriod](t, session, "analyze_health_period", map[string]any{
			"start_date": start, "end_date": end, "group": group,
		})
		comparison := callPeriodTool[analysis.HealthComparison](t, session, "compare_health_periods", map[string]any{
			"start_date": start, "end_date": end, "baseline_start_date": start, "baseline_end_date": end, "group": group,
		})
		if period.Group != group || period.StartDate != start || period.EndDate != end || period.CalendarDays != 2 ||
			!reflect.DeepEqual(period, comparison.Baseline) || !reflect.DeepEqual(period, comparison.Current) {
			t.Fatalf("%s date range or identity comparison differed: %+v", group, comparison)
		}
		assertAverage := func(dataset, key string, sourceDays, measuredDays int, average float64) {
			t.Helper()
			stats := period.Datasets[dataset].Measurements[key]
			change := comparison.Changes[dataset].Measurements[key]
			if !reflect.DeepEqual(stats, analysis.AverageStatistics{MeasuredDays: measuredDays, DailyAverage: &average}) ||
				period.Datasets[dataset].SourceDays != sourceDays || !change.MeasuredDaysEqual ||
				change.DailyAverage.Absolute == nil || *change.DailyAverage.Absolute != 0 ||
				(average == 0) != (change.DailyAverage.Percent == nil) {
				t.Fatalf("%s/%s missing source, measurement or zero semantics: %+v %+v", dataset, key, stats, change)
			}
		}
		switch group {
		case "recovery":
			assertAverage("hrv", "last_night_average", 2, 2, 0)
			assertAverage("body_battery", "charged", 2, 1, 0)
			assertAverage("body_battery", "drained", 2, 1, 25)
			assertAverage("stress", "overall_level", 2, 1, 0)
			stress := period.Datasets["stress"].Durations["high"]
			if stress.Total == nil || *stress.Total != 123.5 || stress.MeasuredDays != 1 {
				t.Fatalf("stress duration: %+v", stress)
			}
		case "cardiovascular":
			assertAverage("heart_rate", "resting_bpm", 2, 2, 55)
			assertAverage("heart_rate", "lowest_bpm", 2, 2, 0)
			assertAverage("spo2", "average_percent", 2, 2, 97.25)
			assertAverage("spo2", "lowest_percent", 2, 2, 0)
		case "body_composition":
			assertAverage("weight", "weight_kg", 2, 1, 0)
			if period.Datasets["weight"].Measurements["bmi"].DailyAverage != nil {
				t.Fatal("weight populated absent BMI")
			}
		case "aerobic_fitness":
			assertAverage("generic", "reported_value", 1, 1, 0)
			assertAverage("generic", "precise_value", 1, 1, 42.75)
			assertAverage("cycling", "reported_value", 1, 1, 50)
			assertAverage("rowing", "reported_value", 1, 1, 38.5)
		}
	}
	sport := callPeriodTool[analysis.SportPeriod](t, session, "analyze_sport_period", map[string]any{"start_date": start, "end_date": end})
	changes := callPeriodTool[analysis.SportComparison](t, session, "compare_sport_periods", map[string]any{
		"baseline_start_date": start, "baseline_end_date": end, "start_date": start, "end_date": end,
	})
	if sport.CalendarDays != 2 || sport.ActiveDays != 1 || sport.Total.ActivityCount != 3 ||
		!reflect.DeepEqual(sport.ByType["running"].DurationSeconds, analysis.SportVolume{
			MeasuredActivities: 3, Total: new(5400.75), AveragePerActivity: new(1800.25),
		}) || sport.Total.Calories.Total == nil || *sport.Total.Calories.Total != 0 ||
		!reflect.DeepEqual(sport, changes.Current) {
		t.Fatalf("sport data invalid: %+v %+v", sport, changes)
	}
}

func TestHealthSportAnalysisMCPExactCache(t *testing.T) {
	fixture, reads := fixtureClient(t)
	session := comparisonSession(t, fixture)
	exerciseHealthAndSportReports(t, session)
	first := reads.Load()
	if first != 12 {
		t.Fatalf("first evaluation should use ten daily/range reads and two activity pages, got %d", first)
	}
	exerciseHealthAndSportReports(t, session)
	if reads.Load() != first {
		t.Fatalf("exact cache missed after repeated evaluation: %d -> %d", first, reads.Load())
	}
}

func TestHealthSportAnalysisOfflineArchives(t *testing.T) {
	fixtureClient(t)
	cfg := garmin.Config{APIKey: "synthetic-key", CacheDir: t.TempDir(), MinInterval: time.Nanosecond,
		CachePolicy: garmin.CachePolicy{RecentTTL: time.Nanosecond, HistoryTTL: time.Nanosecond, MissingTTL: time.Nanosecond}}
	importer, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer importer.Close()
	ctx := context.Background()
	const start, end = "2026-12-29", "2026-12-30"
	check := func(label string, complete bool, err error) {
		t.Helper()
		if err != nil || !complete {
			t.Fatalf("%s fixture failed: complete=%v err=%v", label, complete, err)
		}
	}
	hrv, err := importer.ImportHRVHistory(ctx, garmin.HRVImportQuery{StartDate: start, EndDate: end, MaxBatches: 2})
	check("HRV import", hrv.Complete, err)
	bodybattery, err := importer.ImportBodyBatteryHistory(ctx, garmin.BodyBatteryImportQuery{StartDate: start, EndDate: end, MaxBatches: 1})
	check("BodyBattery import", bodybattery.Complete, err)
	stress, err := importer.ImportStressHistory(ctx, garmin.StressImportQuery{StartDate: start, EndDate: end, MaxBatches: 1})
	check("Stress import", stress.Complete, err)
	heartrate, err := importer.ImportHeartRateHistory(ctx, garmin.HeartRateImportQuery{StartDate: start, EndDate: end, MaxBatches: 2})
	check("HeartRate import", heartrate.Complete, err)
	spo2, err := importer.ImportSpO2History(ctx, garmin.SpO2ImportQuery{StartDate: start, EndDate: end, MaxBatches: 2})
	check("SpO2 import", spo2.Complete, err)
	weight, err := importer.ImportWeightHistory(ctx, garmin.WeightImportQuery{StartDate: start, EndDate: end, MaxBatches: 1})
	check("Weight import", weight.Complete, err)
	vo2max, err := importer.ImportVO2MaxHistory(ctx, garmin.VO2MaxImportQuery{StartDate: start, EndDate: end, MaxBatches: 1})
	check("VO2Max import", vo2max.Complete, err)
	activities, err := importer.ImportActivityRangeHistory(ctx, garmin.ActivityRangeImportQuery{StartDate: start, EndDate: end, PageSize: 2, MaxPages: 4})
	check("activity import", activities.Complete, err)
	// Refresh a subset with the same fixture values, exercising real catalog keys and decoding.
	hrvRefresh, err := importer.RefreshHRVHistory(ctx, garmin.HRVRefreshQuery{StartDate: start, EndDate: end, RefreshStartDate: start, RefreshEndDate: start, Revision: 1, MaxBatches: 1})
	check("HRV refresh", hrvRefresh.Complete, err)
	bodyBatteryRefresh, err := importer.RefreshBodyBatteryHistory(ctx, garmin.BodyBatteryRefreshQuery{StartDate: start, EndDate: end, RefreshStartDate: start, RefreshEndDate: start, Revision: 1, MaxBatches: 1})
	check("BodyBattery refresh", bodyBatteryRefresh.Complete, err)
	stressRefresh, err := importer.RefreshStressHistory(ctx, garmin.StressRefreshQuery{StartDate: start, EndDate: end, RefreshStartDate: start, RefreshEndDate: start, Revision: 1, MaxBatches: 1})
	check("Stress refresh", stressRefresh.Complete, err)
	heartRateRefresh, err := importer.RefreshHeartRateHistory(ctx, garmin.HeartRateRefreshQuery{StartDate: start, EndDate: end, RefreshStartDate: start, RefreshEndDate: start, Revision: 1, MaxBatches: 1})
	check("HeartRate refresh", heartRateRefresh.Complete, err)
	spO2Refresh, err := importer.RefreshSpO2History(ctx, garmin.SpO2RefreshQuery{StartDate: start, EndDate: end, RefreshStartDate: start, RefreshEndDate: start, Revision: 1, MaxBatches: 1})
	check("SpO2 refresh", spO2Refresh.Complete, err)
	vO2MaxRefresh, err := importer.RefreshVO2MaxHistory(ctx, garmin.VO2MaxRefreshQuery{StartDate: start, EndDate: end, RefreshStartDate: start, RefreshEndDate: start, Revision: 1, MaxBatches: 1})
	check("VO2Max refresh", vO2MaxRefresh.Complete, err)
	weightRefresh, err := importer.RefreshWeightHistory(ctx, garmin.WeightRefreshQuery{StartDate: start, EndDate: end, RefreshStartDate: start, RefreshEndDate: start, Revision: 1, MaxBatches: 1})
	check("weight refresh", weightRefresh.Complete, err)
	sportRefresh, err := importer.RefreshActivityHistory(ctx, garmin.ActivityRefreshQuery{StartDate: start, EndDate: end, RefreshStartDate: start, RefreshEndDate: start, Revision: 1, PageSize: 2, MaxPages: 4})
	check("activity refresh", sportRefresh.Complete, err)

	if err := importer.Close(); err != nil {
		t.Fatal(err)
	}
	previous := http.DefaultTransport
	blocked := &archiveBlockedTransport{}
	http.DefaultTransport = blocked
	defer func() { http.DefaultTransport = previous }()
	restarted, err := garmin.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	exerciseHealthAndSportReports(t, comparisonSession(t, restarted))
	if blocked.calls.Load() != 0 {
		t.Fatal("archive analysis attempted network")
	}
}

type sportPeriodReader struct {
	HealthReader
	archived map[string][]garmin.Activity
	calls    []garmin.ActivitySearch
	search   func(garmin.ActivitySearch) ([]garmin.Activity, error)
}

func (r *sportPeriodReader) SearchActivities(_ context.Context, q garmin.ActivitySearch) ([]garmin.Activity, error) {
	r.calls = append(r.calls, q)
	return r.search(q)
}

func (r *sportPeriodReader) ArchivedActivities(context.Context, string, string) (map[string][]garmin.Activity, error) {
	return r.archived, nil
}

func TestSportAnalysisArchiveOverlapAndPaging(t *testing.T) {
	const a, b, c, d = "2024-02-27", "2024-02-28", "2024-02-29", "2024-03-01"
	activity := func(id int64, date string) garmin.Activity {
		return garmin.Activity{ActivityID: &id, StartTimeLocal: date + " 08:00:00", Duration: new(0.0)}
	}
	r := &sportPeriodReader{
		archived: map[string][]garmin.Activity{a: {activity(1, a), activity(2, a)}, b: nil},
		search: func(q garmin.ActivitySearch) ([]garmin.Activity, error) {
			if q.Start == 0 && q.StartDate == c {
				return []garmin.Activity{activity(3, c)}, nil
			}
			if q.Start == 1 && q.StartDate == c {
				return []garmin.Activity{activity(3, c), activity(4, c)}, nil
			}
			return nil, garmin.ErrNoData
		},
	}
	out := callPeriodTool[analysis.SportComparison](t, comparisonSession(t, r), "compare_sport_periods", map[string]any{
		"baseline_start_date": a, "baseline_end_date": c, "start_date": b, "end_date": d,
	})
	if out.Baseline.Total.ActivityCount != 4 || out.Current.Total.ActivityCount != 2 ||
		out.Current.ActiveDays != 1 || out.Total.ActivityCount.Absolute == nil || *out.Total.ActivityCount.Absolute != -2 ||
		out.Total.DurationSeconds.Total.Percent != nil {
		t.Fatalf("mixed sport coverage incorrect: %+v", out)
	}
	if !reflect.DeepEqual(r.calls, []garmin.ActivitySearch{
		{StartDate: c, EndDate: c, Start: 0, Limit: 99}, {StartDate: c, EndDate: c, Start: 1, Limit: 99},
		{StartDate: c, EndDate: c, Start: 3, Limit: 99}, {StartDate: d, EndDate: d, Start: 0, Limit: 99},
	}) {
		t.Fatalf("incorrect paging or overlapping requests: %+v", r.calls)
	}

	r = &sportPeriodReader{search: func(q garmin.ActivitySearch) ([]garmin.Activity, error) {
		return []garmin.Activity{activity(1, q.StartDate)}, nil
	}}
	if _, err := readSportPeriod(context.Background(), sportSources(r), []string{a}); !errors.Is(err, errSportBudget) || len(r.calls) != 400 {
		t.Fatalf("unending paging exceeded the bound: %d %v", len(r.calls), err)
	}
}

func TestHealthSportAnalysisInvalidRequestsAndSources(t *testing.T) {
	for _, request := range []*mcp.CallToolParams{
		{Name: "analyze_health_period", Arguments: map[string]any{"group": "unlisted", "start_date": "2024-02-28", "end_date": "2024-02-29"}},
		{Name: "analyze_health_period", Arguments: map[string]any{"group": "recovery", "start_date": "2024-01-01", "end_date": "2025-01-01"}},
		{Name: "compare_health_periods", Arguments: map[string]any{"group": "cardiovascular", "baseline_start_date": "2024-02-29", "baseline_end_date": "2024-02-29", "start_date": "2024-03-01", "end_date": "2024-02-29"}},
		{Name: "analyze_sport_period", Arguments: map[string]any{"start_date": "2024-02-30", "end_date": "2024-03-01"}},
		{Name: "compare_sport_periods", Arguments: map[string]any{"baseline_start_date": "2024-02-29", "baseline_end_date": "2024-02-29", "start_date": "2024-03-01", "end_date": "2024-02-29"}},
	} {
		// Any attempted read would call an unimplemented method.
		session := comparisonSession(t, &sportPeriodReader{})
		result, err := session.CallTool(context.Background(), request)
		if err == nil && (result == nil || !result.IsError || result.StructuredContent != nil) {
			t.Fatalf("invalid request accepted: %+v", request)
		}
	}

	for _, sourceErr := range []error{errors.New("synthetic-key private upstream"), context.Canceled, &garmin.HTTPError{StatusCode: 429}} {
		reader := &sportPeriodReader{search: func(garmin.ActivitySearch) ([]garmin.Activity, error) { return nil, sourceErr }}
		args := map[string]any{"start_date": "2024-02-29", "end_date": "2024-02-29"}
		result, err := comparisonSession(t, reader).CallTool(context.Background(), &mcp.CallToolParams{Name: "analyze_sport_period", Arguments: args})
		data, _ := json.Marshal(result)
		if err != nil || !result.IsError || result.StructuredContent != nil || strings.Contains(string(data), "synthetic-key") {
			t.Fatalf("source error was not sanitized: %+v %v", result, err)
		}
	}
}

func TestPeriodSourcesBatchingAndOverlap(t *testing.T) {
	ctx := context.Background()
	dates, _ := analysis.PeriodDates("2024-01-01", "2024-12-31")
	for window, want := range map[int]int{1: 366, 28: 14, 31: 12, 364: 2} {
		var calls [][2]string
		sources := &periodSources[int]{
			window: window,
			live: func(_ context.Context, start, end string) (map[string][]int, error) {
				calls = append(calls, [2]string{start, end})
				return nil, garmin.ErrNoData
			},
		}
		rows, err := sources.read(ctx, dates)
		if err != nil || len(calls) != want || len(rows) != len(dates) {
			t.Fatalf("invalid window size %d: got %d calls, %d dates, %v", window, len(calls), len(rows), err)
		}
		for i, bounds := range calls {
			offset := i * window
			if bounds != [2]string{dates[offset], dates[min(offset+window, len(dates))-1]} {
				t.Fatalf("window %d read the wrong dates: %v", window, bounds)
			}
		}
		overlap, _ := analysis.PeriodDates("2024-12-31", "2025-01-01")
		_, err = sources.read(ctx, overlap)
		if err != nil || len(calls) != want+1 || calls[want] != [2]string{"2025-01-01", "2025-01-01"} {
			t.Fatalf("memo did not preserve measured absence on overlapping date for window %d: %v", window, err)
		}
	}
}

type weightPeriodReader struct {
	HealthReader
	requests [][2]string
	row      garmin.WeightEntry
	err      error
}

func (r *weightPeriodReader) WeightEntries(_ context.Context, start, end string) ([]garmin.WeightEntry, error) {
	r.requests = append(r.requests, [2]string{start, end})
	return []garmin.WeightEntry{r.row}, r.err
}

func TestHealthComparisonInvalidBaselineStopsReads(t *testing.T) {
	const baseline, current = "2024-02-28", "2024-02-29"
	for _, reader := range []*weightPeriodReader{
		{row: garmin.WeightEntry{CalendarDate: baseline, Weight: new(-1.0)}},
		{row: garmin.WeightEntry{CalendarDate: current, Weight: new(10.0)}},
		{err: errors.New("private upstream synthetic-key")},
	} {
		args := map[string]any{"group": "body_composition", "baseline_start_date": baseline, "baseline_end_date": baseline, "start_date": current, "end_date": current}
		result, err := comparisonSession(t, reader).CallTool(context.Background(), &mcp.CallToolParams{Name: "compare_health_periods", Arguments: args})
		body, _ := json.Marshal(result)
		if err != nil || !result.IsError || result.StructuredContent != nil || strings.Contains(string(body), "synthetic-key") ||
			!reflect.DeepEqual(reader.requests, [][2]string{{baseline, baseline}}) {
			t.Fatalf("invalid baseline was not sanitized or caused another read: %v %v", result, err)
		}
	}
}

func TestPeriodRowsFollowImportDeduplication(t *testing.T) {
	const date = "2024-02-29"
	read := func(context.Context, string, string) ([]garmin.WeightEntry, error) {
		return []garmin.WeightEntry{{CalendarDate: date, Weight: new(0.0)}, {CalendarDate: date, Weight: new(10.0)}}, nil
	}
	for _, keepAll := range []bool{false, true} {
		rows, err := readDatedRows(read, func(row garmin.WeightEntry) string { return row.CalendarDate }, keepAll)(context.Background(), date, date)
		want := 1
		if keepAll {
			want = 2
		}
		if err != nil || len(rows[date]) != want || *rows[date][0].Weight != 0 {
			t.Fatalf("duplicate handling did not match the archive: %+v %v", rows, err)
		}
	}
}
