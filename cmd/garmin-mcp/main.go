package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
	"github.com/momzbrams/garmin-mcp/internal/mcpauth"
	"github.com/momzbrams/garmin-mcp/internal/mcpserver"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		// Only fixed messages are returned by run; never print configuration.
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("garmin-mcp", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // Invalid arguments may contain private values.
	transport := flags.String("transport", "stdio", "stdio or http")
	listen := flags.String("listen", "127.0.0.1:8080", "HTTP bind IP and port; remote requires OAuth configuration")
	importActivities := flags.Bool("import-activities", false, "import one bounded batch of activity history, then exit")
	importActivityRange := flags.Bool("import-activity-range", false, "import activity history across bounded date windows, then exit")
	importDetails := flags.Bool("import-activity-details", false, "import details from a completed activity-range archive, then exit")
	importWorkouts := flags.Bool("import-activity-workouts", false, "import workouts from a completed activity-range archive, then exit")
	maxItems := flags.Int("max-items", 5, "maximum activity detail/workout reads this run (1-20)")
	refreshActivities := flags.Bool("refresh-activities", false, "refresh a targeted activity date range in a separate rolling catalog, then exit")
	refreshWorkouts := flags.Bool("refresh-activity-workouts", false, "refresh explicit activity IDs in a separate workouts catalog, then exit")
	refreshDetails := flags.Bool("refresh-activity-details", false, "refresh explicit activity IDs in a separate details catalog, then exit")
	activityIDs := flags.String("activity-ids", "", "comma-separated positive activity IDs for details/workouts refresh; retain order when resuming")
	refreshVO2Max := flags.Bool("refresh-vo2-max", false, "refresh targeted VO2 max dates in a separate rolling catalog, then exit")
	refreshWeight := flags.Bool("refresh-weight", false, "refresh targeted weight dates in a separate rolling catalog, then exit")
	refreshSpO2 := flags.Bool("refresh-spo2", false, "refresh targeted SpO2 dates in a separate rolling catalog, then exit")
	refreshHeartRate := flags.Bool("refresh-heart-rate", false, "refresh targeted heart rate dates in a separate rolling catalog, then exit")
	refreshStress := flags.Bool("refresh-stress", false, "refresh targeted stress dates in a separate rolling catalog, then exit")
	refreshBodyBattery := flags.Bool("refresh-body-battery", false, "refresh targeted Body Battery dates in a separate rolling catalog, then exit")
	refreshHRV := flags.Bool("refresh-hrv", false, "refresh targeted HRV dates in a separate rolling catalog, then exit")
	refreshSummary := flags.Bool("refresh-daily-summary", false, "refresh targeted daily summaries in a separate rolling catalog, then exit")
	refreshSleep := flags.Bool("refresh-sleep", false, "refresh targeted sleep dates in a separate rolling catalog, then exit")
	refreshStart := flags.String("refresh-start-date", "", "inclusive targeted refresh start date")
	refreshEnd := flags.String("refresh-end-date", "", "inclusive targeted refresh end date")
	refreshRevision := flags.Int64("refresh-revision", 0, "refresh revision: start at 1, resume unchanged, increment after completion")
	importSleep := flags.Bool("import-sleep", false, "import bounded 31-date sleep history windows, then exit")
	importSummary := flags.Bool("import-daily-summary", false, "import bounded daily summaries including steps and calories, then exit")
	importHRV := flags.Bool("import-hrv", false, "import bounded daily HRV summaries and baselines, then exit")
	importBodyBattery := flags.Bool("import-body-battery", false, "import bounded 31-date Body Battery report windows, then exit")
	importStress := flags.Bool("import-stress", false, "import bounded 28-date stress summary windows, then exit")
	importHeartRate := flags.Bool("import-heart-rate", false, "import bounded daily heart rate measurements, then exit")
	importSpO2 := flags.Bool("import-spo2", false, "import bounded daily SpO2 measurements, then exit")
	importWeight := flags.Bool("import-weight", false, "import bounded 364-date weight history windows, then exit")
	importVO2Max := flags.Bool("import-vo2-max", false, "import bounded 31-date VO2 max history windows, then exit")
	maxBatches := flags.Int("max-batches", 5, "maximum health import batches this run (1-20); weight: 364-date windows, stress: 28-date windows, sleep/Body Battery/VO2 max: 31-date windows, daily summary/HRV/heart rate/SpO2: dates")
	startDate := flags.String("start-date", "", "inclusive import start date (YYYY-MM-DD)")
	endDate := flags.String("end-date", "", "inclusive import end date (YYYY-MM-DD)")
	pageSize := flags.Int("page-size", 99, "import page size (1-99); keep unchanged when resuming")
	maxPages := flags.Int("max-pages", 5, "maximum import pages this run (1-20)")
	parseErr := flags.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		flags.SetOutput(os.Stderr)
		flags.PrintDefaults()
		return nil
	}
	if parseErr != nil || flags.NArg() != 0 {
		return errors.New("invalid command arguments")
	}
	if *transport != "stdio" && *transport != "http" {
		return errors.New("transport must be stdio or http")
	}
	setFlags := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	if setFlags["max-items"] && !*importDetails && !*importWorkouts && !*refreshDetails && !*refreshWorkouts {
		return errors.New("max-items requires an activity details or workouts import mode")
	}
	if !*refreshActivities && !*refreshSleep && !*refreshSummary && !*refreshHRV && !*refreshBodyBattery && !*refreshStress && !*refreshHeartRate && !*refreshSpO2 && !*refreshWeight && !*refreshVO2Max && !*refreshDetails && !*refreshWorkouts && (setFlags["refresh-start-date"] || setFlags["refresh-end-date"] || setFlags["refresh-revision"]) {
		return errors.New("refresh arguments require refresh-activities, refresh-sleep, refresh-daily-summary, refresh-hrv, refresh-body-battery, refresh-stress, refresh-heart-rate, refresh-spo2, refresh-weight, refresh-vo2-max, refresh-activity-details or refresh-activity-workouts")
	}
	if setFlags["activity-ids"] && !*refreshDetails && !*refreshWorkouts {
		return errors.New("activity-ids requires refresh-activity-details or refresh-activity-workouts")
	}
	var activityRefreshIDs []int64
	if *refreshWorkouts {
		var err error
		activityRefreshIDs, err = parseActivityRefreshIDs(*activityIDs)
		if err != nil {
			return errors.New("invalid activity workouts refresh arguments")
		}
		if *refreshDetails || *refreshVO2Max || *refreshWeight || *refreshSpO2 || *refreshHeartRate || *refreshStress || *refreshBodyBattery || *refreshHRV || *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["max-pages"] || setFlags["max-batches"] || setFlags["refresh-start-date"] || setFlags["refresh-end-date"] ||
			(garmin.ActivityWorkoutsRefreshQuery{StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, RefreshIDs: activityRefreshIDs, Revision: *refreshRevision, MaxActivities: *maxItems}).Validate() != nil {
			return errors.New("invalid activity workouts refresh arguments")
		}
	} else if *refreshDetails {
		var err error
		activityRefreshIDs, err = parseActivityRefreshIDs(*activityIDs)
		if err != nil {
			return errors.New("invalid activity details refresh arguments")
		}
		if *refreshVO2Max || *refreshWeight || *refreshSpO2 || *refreshHeartRate || *refreshStress || *refreshBodyBattery || *refreshHRV || *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["max-pages"] || setFlags["max-batches"] || setFlags["refresh-start-date"] || setFlags["refresh-end-date"] ||
			(garmin.ActivityDetailsRefreshQuery{StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, RefreshIDs: activityRefreshIDs, Revision: *refreshRevision, MaxActivities: *maxItems}).Validate() != nil {
			return errors.New("invalid activity details refresh arguments")
		}
	} else if *refreshVO2Max {
		if *refreshWeight || *refreshSpO2 || *refreshHeartRate || *refreshStress || *refreshBodyBattery || *refreshHRV || *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.VO2MaxRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid VO2 max refresh arguments")
		}
	} else if *refreshWeight {
		if *refreshSpO2 || *refreshHeartRate || *refreshStress || *refreshBodyBattery || *refreshHRV || *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.WeightRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid weight refresh arguments")
		}
	} else if *refreshSpO2 {
		if *refreshHeartRate || *refreshStress || *refreshBodyBattery || *refreshHRV || *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.SpO2RefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid SpO2 refresh arguments")
		}
	} else if *refreshHeartRate {
		if *refreshStress || *refreshBodyBattery || *refreshHRV || *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.HeartRateRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid heart rate refresh arguments")
		}
	} else if *refreshStress {
		if *refreshBodyBattery || *refreshHRV || *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.StressRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid stress refresh arguments")
		}
	} else if *refreshBodyBattery {
		if *refreshHRV || *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.BodyBatteryRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid Body Battery refresh arguments")
		}
	} else if *refreshHRV {
		if *refreshSummary || *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.HRVRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid HRV refresh arguments")
		}
	} else if *refreshSummary {
		if *refreshSleep || *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.SummaryRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid daily summary refresh arguments")
		}
	} else if *refreshSleep {
		if *refreshActivities || *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] || setFlags["max-items"] ||
			(garmin.SleepRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid sleep refresh arguments")
		}
	} else if *refreshActivities {
		if *importDetails || *importWorkouts || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["max-items"] || setFlags["max-batches"] ||
			(garmin.ActivityRefreshQuery{StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, PageSize: *pageSize, MaxPages: *maxPages}).Validate() != nil {
			return errors.New("invalid activity refresh arguments")
		}
	} else if *importWorkouts {
		if *importDetails || *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["max-pages"] || setFlags["max-batches"] ||
			(garmin.ActivityWorkoutsImportQuery{StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, MaxActivities: *maxItems}).Validate() != nil {
			return errors.New("invalid activity workouts import arguments")
		}
	} else if *importDetails {
		if *importActivities || *importActivityRange || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["max-pages"] || setFlags["max-batches"] ||
			(garmin.ActivityDetailsImportQuery{StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, MaxActivities: *maxItems}).Validate() != nil {
			return errors.New("invalid activity details import arguments")
		}
	} else if *importActivityRange {
		if *importActivities || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *importVO2Max || *transport != "stdio" || setFlags["max-batches"] ||
			(garmin.ActivityRangeImportQuery{StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, MaxPages: *maxPages}).Validate() != nil {
			return errors.New("invalid activity range import arguments")
		}
	} else if *importVO2Max {
		if *importActivities || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *importWeight || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.VO2MaxImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid VO2 max import arguments")
		}
	} else if *importWeight {
		if *importActivities || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *importSpO2 || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.WeightImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid weight import arguments")
		}
	} else if *importSpO2 {
		if *importActivities || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *importHeartRate || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.SpO2ImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid SpO2 import arguments")
		}
	} else if *importHeartRate {
		if *importActivities || *importSleep || *importSummary || *importHRV || *importBodyBattery || *importStress || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.HeartRateImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid heart rate import arguments")
		}
	} else if *importStress {
		if *importActivities || *importSleep || *importSummary || *importHRV || *importBodyBattery || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.StressImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid stress import arguments")
		}
	} else if *importBodyBattery {
		if *importActivities || *importSleep || *importSummary || *importHRV || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.BodyBatteryImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid Body Battery import arguments")
		}
	} else if *importHRV {
		if *importActivities || *importSleep || *importSummary || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.HRVImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid HRV import arguments")
		}
	} else if *importSummary {
		if *importActivities || *importSleep || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.SummaryImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid daily summary import arguments")
		}
	} else if *importSleep {
		if *importActivities || *transport != "stdio" || setFlags["page-size"] || setFlags["max-pages"] ||
			(garmin.SleepImportQuery{StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches}).Validate() != nil {
			return errors.New("invalid sleep import arguments")
		}
	} else if setFlags["max-batches"] {
		return errors.New("max-batches requires a health import mode")
	}
	if *importActivities {
		if *transport != "stdio" || *maxPages < 1 || *maxPages > 20 ||
			(garmin.ActivitySearch{StartDate: *startDate, EndDate: *endDate, Limit: *pageSize}).Validate() != nil {
			return errors.New("invalid activity import arguments")
		}
	} else if !*importSleep && !*importSummary && !*importHRV && !*importBodyBattery && !*importStress && !*importHeartRate && !*importSpO2 && !*importWeight && !*importVO2Max && !*importActivityRange && !*importDetails && !*importWorkouts && !*refreshActivities && !*refreshSleep && !*refreshSummary && !*refreshHRV && !*refreshBodyBattery && !*refreshStress && !*refreshHeartRate && !*refreshSpO2 && !*refreshWeight && !*refreshVO2Max && !*refreshDetails && !*refreshWorkouts {
		invalidImportFlag := false
		flags.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "start-date", "end-date", "page-size", "max-pages":
				invalidImportFlag = true
			}
		})
		if invalidImportFlag {
			return errors.New("import arguments require an activity or health import mode")
		}
	}
	var access *mcpauth.Access
	if *transport == "http" {
		cfg := mcpauth.Config{
			ResourceURL:      os.Getenv("MCP_PUBLIC_URL"),
			IssuerURL:        os.Getenv("MCP_OAUTH_ISSUER"),
			IntrospectionURL: os.Getenv("MCP_OAUTH_INTROSPECTION_URL"),
			ClientID:         os.Getenv("MCP_OAUTH_CLIENT_ID"),
			ClientSecret:     os.Getenv("MCP_OAUTH_CLIENT_SECRET"),
			OwnerSubject:     os.Getenv("MCP_OAUTH_OWNER_SUBJECT"),
		}
		configured := cfg.ResourceURL != "" || cfg.IssuerURL != "" || cfg.IntrospectionURL != "" ||
			cfg.ClientID != "" || cfg.ClientSecret != "" || cfg.OwnerSubject != ""
		if configured {
			var err error
			access, err = mcpauth.New(cfg)
			if err != nil {
				return mcpauth.ErrConfig
			}
			defer access.Close()
		} else if !loopbackAddress(*listen) {
			return errors.New("non-loopback HTTP requires complete private MCP OAuth configuration")
		}
	}
	client, err := garmin.NewClient(garmin.Config{
		APIKey:   os.Getenv("GARMIN_API_KEY"),
		Region:   os.Getenv("GARMIN_REGION"),
		CacheDir: os.Getenv("GARMIN_CACHE_DIR"),
	})
	if err != nil {
		return errors.New("invalid private Garmin configuration or unavailable cache")
	}
	defer client.Close()
	if *refreshWorkouts {
		return runActivityWorkoutsRefresh(ctx, client, garmin.ActivityWorkoutsRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, RefreshIDs: activityRefreshIDs, Revision: *refreshRevision, MaxActivities: *maxItems,
		}, os.Stdout)
	}
	if *refreshDetails {
		return runActivityDetailsRefresh(ctx, client, garmin.ActivityDetailsRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, RefreshIDs: activityRefreshIDs, Revision: *refreshRevision, MaxActivities: *maxItems,
		}, os.Stdout)
	}
	if *refreshVO2Max {
		return runVO2MaxRefresh(ctx, client, garmin.VO2MaxRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshWeight {
		return runWeightRefresh(ctx, client, garmin.WeightRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshSpO2 {
		return runSpO2Refresh(ctx, client, garmin.SpO2RefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshHeartRate {
		return runHeartRateRefresh(ctx, client, garmin.HeartRateRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshStress {
		return runStressRefresh(ctx, client, garmin.StressRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshBodyBattery {
		return runBodyBatteryRefresh(ctx, client, garmin.BodyBatteryRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshHRV {
		return runHRVRefresh(ctx, client, garmin.HRVRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshSummary {
		return runSummaryRefresh(ctx, client, garmin.SummaryRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshSleep {
		return runSleepRefresh(ctx, client, garmin.SleepRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *refreshActivities {
		return runActivityRefresh(ctx, client, garmin.ActivityRefreshQuery{
			StartDate: *startDate, EndDate: *endDate, RefreshStartDate: *refreshStart, RefreshEndDate: *refreshEnd, Revision: *refreshRevision, PageSize: *pageSize, MaxPages: *maxPages,
		}, os.Stdout)
	}
	if *importWorkouts {
		return runActivityWorkoutsImport(ctx, client, garmin.ActivityWorkoutsImportQuery{
			StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, MaxActivities: *maxItems,
		}, os.Stdout)
	}
	if *importDetails {
		return runActivityDetailsImport(ctx, client, garmin.ActivityDetailsImportQuery{
			StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, MaxActivities: *maxItems,
		}, os.Stdout)
	}
	if *importActivityRange {
		return runActivityRangeImport(ctx, client, garmin.ActivityRangeImportQuery{
			StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, MaxPages: *maxPages,
		}, os.Stdout)
	}
	if *importVO2Max {
		return runVO2MaxImport(ctx, client, garmin.VO2MaxImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importWeight {
		return runWeightImport(ctx, client, garmin.WeightImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importSpO2 {
		return runSpO2Import(ctx, client, garmin.SpO2ImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importHeartRate {
		return runHeartRateImport(ctx, client, garmin.HeartRateImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importStress {
		return runStressImport(ctx, client, garmin.StressImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importBodyBattery {
		return runBodyBatteryImport(ctx, client, garmin.BodyBatteryImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importHRV {
		return runHRVImport(ctx, client, garmin.HRVImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importSummary {
		return runSummaryImport(ctx, client, garmin.SummaryImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importSleep {
		return runSleepImport(ctx, client, garmin.SleepImportQuery{
			StartDate: *startDate, EndDate: *endDate, MaxBatches: *maxBatches,
		}, os.Stdout)
	}
	if *importActivities {
		return runActivityImport(ctx, client, garmin.ActivityImportQuery{
			StartDate: *startDate, EndDate: *endDate, PageSize: *pageSize, MaxPages: *maxPages,
		}, os.Stdout)
	}
	server := mcpserver.New(client)
	if *transport == "stdio" {
		if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			return errors.New("MCP STDIO server failed")
		}
		return nil
	}
	var handler http.Handler
	if access != nil {
		// The OAuth wrapper pins Host to the public URL, including when a
		// trusted reverse proxy forwards to a loopback listener.
		streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server },
			&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true,
				DisableLocalhostProtection: true, MaxRequestBodyBytes: 64 << 10})
		handler = access.Handler(streamable)
	} else {
		mux := http.NewServeMux()
		mux.Handle("/mcp", mcpserver.LocalHTTPHandler(server))
		handler = mux
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return errors.New("HTTP listener unavailable")
	}
	httpServer := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 100 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if httpServer.Shutdown(shutdownCtx) != nil {
				httpServer.Close()
			}
		case <-done:
		}
	}()
	if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.New("MCP HTTP server failed")
	}
	return nil
}

type activityImporter interface {
	ImportActivityHistory(context.Context, garmin.ActivityImportQuery) (garmin.ActivityImport, error)
}

func runActivityImport(ctx context.Context, client activityImporter, q garmin.ActivityImportQuery, out io.Writer) error {
	state, err := client.ImportActivityHistory(ctx, q)
	if err != nil {
		switch {
		case errors.Is(err, garmin.ErrInvalidConfig):
			return errors.New("activity import requires GARMIN_CACHE_DIR pointing to a private persistent directory")
		case errors.Is(err, garmin.ErrImportLimit):
			return errors.New("activity import reached a local storage or row limit; committed progress is preserved; import smaller date ranges")
		case errors.Is(err, garmin.ErrImportState):
			return errors.New("activity import checkpoint is invalid; restore a trusted backup or use a new private cache directory")
		}
		return errors.New("activity import failed; committed progress is preserved; verify private cache and retry the same arguments")
	}
	// Print operational progress only, never health measurements or identifiers.
	if json.NewEncoder(out).Encode(struct {
		Count     int  `json:"activity_count"`
		NextStart int  `json:"next_start"`
		Complete  bool `json:"complete"`
	}{len(state.Activities), state.NextStart, state.Complete}) != nil {
		return errors.New("activity import progress output failed")
	}
	return nil
}

func loopbackAddress(value string) bool {
	addr, err := netip.ParseAddrPort(value)
	return err == nil && addr.Addr().IsLoopback()
}
