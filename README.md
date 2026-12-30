# Garmin MCP

**Your Garmin data, a self-hosted bridge, and a path to personal insights in ChatGPT.**

Garmin MCP is an independent, MIT-licensed project building a read-only [Model Context Protocol (MCP)](https://modelcontextprotocol.io/) server for the **official Garmin Connect Personal API**. Its goal is to help you explore your own health, sleep, recovery, and training data through ChatGPT while keeping Garmin credentials on your own server.

**Early development:** the Go client, persistent cache, and runnable MCP server are validated with local synthetic fixtures. STDIO and local Streamable HTTP expose daily health and sleep tools. OAuth resource protection is also tested locally; the private tunnel deployment configuration is prepared for Coolify. Container build, VPS reboot recovery, and a real ChatGPT connection still require acceptance testing.

This project is **not affiliated with, endorsed by, or sponsored by Garmin**. Garmin and related product names belong to their respective owners.

[Features](#features) · [Architecture](#architecture) · [Garmin setup](#garmin-api-configuration) · [Docker](#docker-installation) · [ChatGPT](#connecting-chatgpt) · [Privacy](#privacy) · [License](#license)

## Features

### Available in the Go client

- **Daily health summaries:** selected measurements for steps, calories, heart rate, stress, Body Battery, SpO2, and intensity minutes, when supplied by Garmin.
- **Sleep measurements:** daily sleep and sleep summary ranges of up to 31 inclusive calendar dates, including sleep stages and selected overnight measurements.
- **Body Battery reports:** daily charged and drained amounts for up to 31 inclusive calendar dates from the official reports endpoint.
- **Weight entries:** all weight and selected body composition measurements for up to 364 inclusive local calendar dates; multiple entries per day are preserved.
- **VO2 max summaries:** numerical generic, cycling and rowing measurements over up to 31 inclusive dates (local request limit).
- **Stress summaries:** daily overall stress levels and high, medium, low and rest durations in seconds over up to 28 inclusive calendar dates.
- **Associated workouts:** structured steps and encoded training targets performed during an activity, without user names or notes.
- **Activity types:** supported machine keys and parent relationships from the official system catalogue.
- **Activity details:** selected activity and split measurements by activity ID, with a separate persistent cache.
- **Activity search:** one page of selected training summaries over up to 366 inclusive local dates, with explicit offsets and page sizes.
- **Daily SpO2:** six saturation summary measurements from the dedicated official endpoint, in percent.
- **Daily heart rate:** minimum, maximum, resting rate, trailing seven-day average resting rate and configured high/low thresholds from the dedicated official endpoint.
- **Daily HRV:** selected overnight summary measurements (weekly average, last-night average, highest five-minute average, and numerical baseline) from the official single-date HRV endpoint.
- **Automatic token management:** API key exchange, an in-memory bearer token cache, proactive renewal, and one renewal after a rejected token.
- **Bounded upstream requests:** serialized access, timeouts, cancellation, limited retries, and respect for upstream `Retry-After` cooldowns across operations.
- **Minimal data models:** explicit measurement allowlists discard GPS fields, profile identifiers, free text, and unknown fields. Missing measurements remain distinct from measured zero values.
- **Optional persistent JSON cache:** filtered measurements survive restarts, with separate freshness periods for recent, historical, and missing/empty data. Fresh hits avoid both Garmin data requests and token exchanges.
- **Restricted network destinations:** official global and China Personal API hosts only; redirects are refused.

### Available MCP tools

- `get_daily_summary`: selected health measurements for one date.
- `analyze_daily_activity`: daily steps, configured step-goal completion and calorie breakdown.
- `compare_daily_activity`: signed daily step and calorie changes against an explicit reference date.
- `analyze_weekly_activity`: Monday–Sunday step and calorie totals, averages and measurement coverage.
- `compare_weekly_activity`: weekly step/calorie total and daily-average changes with explicit measurement coverage.
- `analyze_monthly_activity`: calendar-month step/calorie totals, averages and measurement coverage.
- `compare_monthly_activity`: monthly step/calorie total and daily-average changes with explicit measurement coverage.
- `compare_yearly_activity`: calendar-year step/calorie total and daily-average changes with explicit measurement coverage.
- `analyze_yearly_activity`: full calendar-year step/calorie totals, averages and measurement coverage.
- `analyze_sleep_period`: grouped sleep statistics for explicit daily through yearly date ranges.
- `compare_sleep_periods`: sleep-duration, awakening-count and nocturnal-measurement changes between two explicit periods.
- `analyze_health_period`: grouped recovery, cardiovascular, body composition or aerobic fitness measurements.
- `compare_health_periods`: changes in a selected health group between two explicit periods.
- `analyze_sport_period`: recorded activity counts, duration, distance and calories overall and by activity type.
- `compare_sport_periods`: changes in recorded activity volume between two explicit periods.
- `get_daily_sleep`: sleep measurements for one date.
- `get_daily_hrv`: selected HRV summary measurements for one date.
- `get_daily_spo2`: selected blood oxygen saturation measurements for one date.
- `get_daily_heart_rate`: selected heart rate measurements and configured thresholds for one date.
- `get_sleep_summaries`: sleep measurements for 1–31 inclusive calendar dates.
- `get_body_battery_reports`: daily Body Battery charged and drained amounts for 1–31 inclusive calendar dates.
- `get_weight_entries`: weight and selected body composition measurements for 1–364 inclusive calendar dates.
- `get_vo2_max_summaries`: VO2 max measurements by sport group for 1–31 inclusive calendar dates (local limit).
- `get_stress_summaries`: daily stress levels and durations for 1–28 inclusive calendar dates.
- `search_activities`: one page of activity summaries for 1–366 inclusive local calendar dates.
- `get_activity_details`: selected summary and split measurements by positive activity ID.
- `get_activity_types`: supported activity type keys and their optional parents; no arguments.
- `get_activity_workouts`: structured workouts performed during an activity, by positive activity ID.

The daily tools require `{"date":"YYYY-MM-DD"}`. The range tools require `{"start_date":"2026-12-01","end_date":"2026-12-28"}` and return `{start_date, end_date, data: [...]}`. Reversed ranges, invalid dates, and ranges exceeding the tool limit (28 inclusive dates for stress, 31 for sleep/Body Battery/VO2 max, 364 for weight) are rejected before reading data. Split larger periods into separate MCP requests. The local sleep importer below automatically traverses larger periods with durable checkpoints.

All tools return structured JSON and text, reuse the existing client cache, are read-only, and exclude GPS. Calendar dates are passed through without timezone conversion. Missing fields are unavailable rather than zero; absent datasets and failed reads produce MCP tool errors. A successful empty range returns `data: []`; sparse ranges preserve only the returned days without filling gaps. Daily and range reads use separate cache entries; repeated exact ranges reuse their own fresh cache.

`get_daily_hrv` returns `{date, data: {hrvSummary: {...}}}` using Garmin's numerical field names (`weeklyAvg`, `lastNightAvg`, `lastNight5MinHigh`, `baseline`). Measurements are passed through without unit conversion or medical interpretation; the pinned schema does not specify their units. Missing/null summaries are omitted, and a successful empty object remains empty. Individual readings, timestamps, profile identifiers, status and feedback text are excluded from both responses and persisted cache. Garmin's HTTP 204 response is a missing-data tool error, never a zero measurement.

`get_body_battery_reports` returns `{start_date, end_date, data: [{date, charged, drained}]}`. Charged and drained amounts use Garmin's 0–100 Body Battery scale. Raw interval readings, timestamps, descriptors, feedback and activity events are excluded from responses and persisted cache. Optional upstream `chunks` is omitted because only daily totals are retained. This tool does not provide intraday levels or recovery interpretation.

`get_weight_entries` returns `{start_date, end_date, data: [{calendarDate, weight, ...}]}` from the official all-entries endpoint. Weight is in kilograms. BMI, body fat, body water, bone/muscle mass, physique rating, visceral fat, metabolic age and weight delta are retained when present, without conversion or inferred units for fields whose units are unspecified in the schema. Multiple same-day entries retain their order; days without entries are not filled. Epoch dates (`date`), timestamps, identifiers, GPS and unknown fields are excluded from responses and persisted cache.

`get_vo2_max_summaries` returns `{start_date, end_date, data: [{generic, cycling, rowing}]}` from the official daily maxmet endpoint. Each available group contains `calendarDate`, `vo2MaxValue` and `vo2MaxPreciseValue` when supplied. Missing/null groups are omitted, empty groups remain empty, and values are passed through without unit conversion or medical interpretation; the pinned schema does not specify units. All returned nested dates are checked against the request. Sport filtering is omitted to retrieve all available groups. The 31-date bound is local; Garmin's maximum window for this endpoint is undocumented. Identifiers, timestamps, GPS and unknown fields are excluded from responses and persisted cache.

`get_stress_summaries` returns `{start_date, end_date, data: [{calendarDate, values: {...}}]}` from the official daily stress statistics endpoint. Only `overallStressLevel`, `highStressDuration`, `mediumStressDuration`, `lowStressDuration` and `restStressDuration` are retained. Durations are seconds; the overall level is passed through without interpretation or conversion. Unknown metric keys are excluded, including those with numeric values; absent/null values remain unavailable and a measured zero remains zero. Missing/null `values` is omitted, an empty object remains empty, and sparse days are not filled.

`get_daily_spo2` returns `{date, data: {calendarDate, ...}}` from `/wellness-service/wellness/daily/spo2acclimation/{calendarDate}`. Its six optional scalar fields are `averageSpO2`, `lowestSpO2`, `lastSevenDaysAvgSpO2`, `latestSpO2`, `avgSleepSpO2` and `avgTomorrowSleepSpO2`, in percent. Garmin's field names and date are preserved without interpreting the sleep reporting windows. Fractional averages are retained; missing/null measurements differ from zero. Raw individual/hourly readings, monitoring-environment data, descriptors, timestamps, identifiers, GPS and unknown fields are excluded from responses and cache. No medical interpretation is performed.

`get_daily_heart_rate` returns `{date, data: {calendarDate: {localDate}, ...}}` from the official daily heart rate endpoint. Its `calendarDate` follows Garmin's `ConnectDate` object, retaining only `localDate`; the UTC date-time field is excluded. Available scalar fields are `maxHeartRate`, `minHeartRate`, `restingHeartRate`, `lastSevenDaysAvgRestingHeartRate`, `abnormalHrThresholdValue` and `lowAbnormalHrThresholdValue`, in bpm. Thresholds are configured settings, not diagnoses. Raw and flagged readings, descriptors, timestamps, identifiers, GPS and unknown fields are excluded from responses and cache. Missing/null dates and measurements remain unavailable; a successful empty object remains empty.

`search_activities` accepts `{"start_date":"2026-12-01","end_date":"2026-12-31","start":0,"limit":20}`. Dates are required; offset defaults to 0 and page size to 20. Local safeguards allow 1–99 entries per page, 1–366 inclusive dates and offsets through 2147483548; Garmin's maximum page size and date window are undocumented. Results use descending local-start order and exclude child activities. Each exact range/offset/size has its own cache entry. The response includes `start_date`, `end_date`, `start`, `limit`, `data` and, for nonempty pages, `next_start`. Continue until an empty page, including after a short page. `pagination_limit_reached: true` replaces continuation if the offset limit is exhausted. Pagination is not a snapshot; concurrent changes can cause duplicates or omissions. The local activity-history importer described below adds bounded automatic traversal and durable resume; this MCP tool still reads one page per call.

Activity results retain `activityId`, validated `startTimeLocal` (`YYYY-MM-DD HH:mm:ss`, no timezone conversion), type identifiers/keys and selected measurements: distance/elevation in meters, durations in seconds, speed in m/s, calories in kcal, heart rate in bpm, steps, power in watts and training effects as supplied. Missing/null measurements differ from zero. Activity names, descriptions, locations, owner profiles, comments, UTC timestamps, GPS, polylines and unknown fields are excluded from responses and persisted cache. Activity IDs can be passed to `get_activity_details`.

`get_activity_details` accepts `{"activity_id":123}` using an ID from search results and returns `{activity_id, data: {activityId, activityTypeDTO, summaryDTO, splitSummaries}}` with available fields only. This official endpoint has a nested contract distinct from the flat search response: power uses `averagePower` and aerobic training effect uses `trainingEffect`. The numerical allowlist includes distance, durations, elevation gain/loss, speed, energy, heart rate, power, training scores, cadence, steps, repetitions and sets. Units follow Garmin (meters, seconds, m/s, kcal, bpm, watts; running cadence in steps/min, cycling cadence in revolutions/min, swimming cadence in strokes/min); scores are passed through without interpretation or conversion.

Summary and split local times use `YYYY-MM-DDTHH:mm:ss.fraction` with 1–9 fractional digits supported locally, without offsets or timezone conversion. Split type is validated against the pinned enum; up to 1000 split summaries are supported locally, with larger responses rejected rather than truncated. Missing/null measurements remain unavailable, zero remains zero, and empty split arrays are omitted. Returned IDs, when present, must match the requested ID. GPS, routes, profile/device metadata, UUIDs, names, descriptions, locations and UTC times are excluded from both responses and cache. ID-specific entries use the recent TTL (15 minutes by default) regardless of activity age. HTTP 204/null use the missing-data cache; HTTP 404 produces a missing-data tool error and is not cached. Other failures produce sanitized errors.

`get_activity_types` accepts `{}` (or omitted arguments) and returns `{data: [{key, parent?}, ...]}` from `/activity-service/activity/activityTypes/simple`. Garmin's order and parent relationships are preserved; missing/null parents are omitted, missing keys remain unavailable, and a successful empty catalogue returns `data: []`. No numeric type IDs or relationships are inferred. Nonempty machine keys are locally limited to 64 lowercase ASCII letters, digits and underscores, starting with a letter; the response is limited to 1000 entries. Invalid or oversized catalogues are rejected rather than truncated. The separate persistent cache uses the recent TTL (15 minutes by default); missing/empty data use the existing missing-data TTL. GPS, profile information, display names, descriptions and unknown fields are excluded from responses and cache. Unexpected tool arguments are rejected before reading.

`get_activity_workouts` accepts `{"activity_id":123}` and returns `{activity_id, data: [...]}` from `/activity-service/activity/{activityId}/workouts`. It retains workout `index`, `sport`, `multisportSet` and structured `steps` in Garmin's order. Each step may contain `stepIndex`, intensity, duration/target type and values, equipment/exercise codes, exercise weight and display-unit code. Missing/null values remain unavailable; zero is preserved. A successful empty array returns `data: []`; missing/empty step arrays are omitted. Names, notes, creation timestamps, manufacturer, coaching phrases, profiles, GPS and unknown fields are excluded from responses and cache. `exerciseName` is retained as a machine code, not a display name.

Duration and target values retain Garmin's encodings: TIME uses seconds, DISTANCE meters and REPS counts; repeat instructions may use `durationValue` as a step index and `targetValue` as a repeat count or stopping threshold. Heart-rate targets may encode percentage of maximum heart rate or bpm + 100; power targets may encode percentage of FTP or watts + 1000. No conversion, repeat expansion or coaching is performed. `exerciseWeightValue` is kilograms regardless of `weightDisplayUnit`. Local safeguards allow 100 workouts, 1000 total steps, nonnegative int32 indices, `multisportSet` from 0 through 255, and nonempty machine codes up to 64 uppercase ASCII letters/digits/underscores starting with a letter. Oversized or invalid responses are rejected rather than truncated. The separate cache is keyed by activity ID and uses the recent TTL; empty/204/null responses use the missing-data TTL. HTTP 404 becomes a missing-data MCP error and is not cached.

All eight step/calorie analysis and comparison tools first consult local daily-summary archives in the configured private cache, isolated by API key and region. Completed refresh catalogs take precedence over original imports; overlapping checkpoints of the same kind use the newest checkpoint timestamp (then cache key for ties). Partial imports contribute only their committed dates; incomplete refresh catalogs are ignored. Archived missing dates remain unavailable, not zero. Dates without established archive coverage use the ordinary daily-summary cache/API. Archives are historical snapshots without a freshness guarantee or automatic refresh. Discovery scans the local cache once per analyzed period; large cache directories increase local I/O. Existing tool arguments, outputs and ordinary read tools are unchanged.

`analyze_daily_activity` accepts `{"date":"2026-12-29"}` and reads the same filtered daily summary and cache as `get_daily_summary`, using the archive lookup described above. It returns steps, the configured step goal, total/active/basal kcal and descriptive calculations: `step_goal_percent = steps / goal * 100`, `steps_remaining = max(goal - steps, 0)`, `step_goal_met = steps >= goal`, and `active_kilocalories_percent = active / total * 100`. Percentages may exceed 100 and are not rounded or capped. No calorie totals, targets, or missing operands are estimated. A zero step goal makes all goal calculations null; a zero total makes the calorie percentage null. All unavailable values are explicit JSON nulls, distinct from measured zero or false. An absent source (204/null) succeeds with `source_available: false`; a present summary with no measurements has `source_available: true`. Present sources must carry the requested date; negative/nonfinite inputs, invalid dates and failed reads produce sanitized tool errors. This tool describes the requested Garmin calendar date without timezone conversion or medical interpretation.

`compare_daily_activity` accepts `{"baseline_date":"2026-12-28","date":"2026-12-29"}`. It returns `baseline` and `current` daily analyses plus `changes` for steps and total/active/basal kcal. Each change has `absolute = current - baseline` and `percent = absolute / baseline * 100`, without rounding or capping. Missing operands give explicit null changes; a zero baseline or nonrepresentable percentage gives null percent while retaining the absolute change. Zero change means measured equality. Dates may be equal or in either order; equal dates use one read, otherwise at most two reads use the existing daily-summary cache shared with the read and analysis tools. Missing sources remain explicit, failed reads produce sanitized errors, and no partial comparison is returned after a failure. No timezone conversion, calorie estimation or medical interpretation is performed.

`analyze_weekly_activity` accepts `{"date":"2027-01-01"}` for the Monday–Sunday Garmin calendar week containing that date (`2026-12-28` through `2027-01-03` in this example). It returns seven chronological daily analyses, `calendar_days: 7`, `source_days`, and statistics for steps and total/active/basal kcal: `measured_days`, `total` and `daily_average`. Each total covers only measured days and each average divides by that metric's measured days, so partial coverage is explicit. No measurements means null total/average; measured zero counts as data. At most seven daily-summary reads reuse the existing persistent cache, including when a different anchor selects the same week. Failed reads, invalid data and numeric overflow return sanitized errors without partial output. Weeks crossing beyond four-digit calendar years are rejected. No extrapolation or timezone conversion is performed.

`compare_weekly_activity` accepts `{"baseline_date":"2026-12-29","date":"2027-01-06"}`. It returns both Monday–Sunday analyses plus per-metric `total` and `daily_average` changes (`absolute = current - baseline`, `percent = absolute / baseline * 100`). `measured_days_equal` compares coverage counts; it does not imply complete weeks. Totals retain their measured-day coverage without normalization, and averages use each metric's own measured days. Missing operands give null changes; zero reference values or nonrepresentable percentages give null percent while preserving absolute changes. Anchors may be in either order or select the same week. At most fourteen daily reads share the existing cache; same-week anchors use seven reads even without cache. Errors return no partial comparison. No extrapolation or timezone conversion is performed.

`analyze_monthly_activity` accepts `{"date":"2028-02-15"}` for the full containing calendar month (`2028-02-01` through `2028-02-29` in this example). It uses the weekly analysis's statistics contract: chronological daily analyses, `calendar_days`, `source_days`, and per-metric `measured_days`, `total` and `daily_average`. Totals include measured days only and averages divide by each metric's measured days; missing data is null, while measured zero counts as data. The full month is retained even when incomplete or in the future, without extrapolation or truncation to today. At most 31 daily-summary reads reuse the existing persistent cache across tools and month anchors. Failed reads, invalid data and numeric overflow produce sanitized errors without partial results. No timezone conversion is performed.

`compare_monthly_activity` accepts `{"baseline_date":"2027-02-14","date":"2027-03-31"}` and compares the two full calendar months (28–31 days each). It returns both monthly analyses and the same per-metric `total`, `daily_average` and `measured_days_equal` changes as the weekly comparison: `absolute = current - baseline`, `percent = absolute / baseline * 100`. Different month lengths and incomplete coverage are not normalized: totals cover measured days only, and averages divide by each metric's measured days. Check both `calendar_days` and measurement coverage when interpreting a change; equal measured-day counts do not guarantee complete months. Missing operands give explicit null changes; a zero baseline or nonrepresentable percentage gives null percent while preserving the absolute change. Dates may be in either order or select the same month. Both dates are validated before any source access. Up to 62 daily reads use the shared archive/cache lookup; same-month anchors read the month once even without caching. Failed reads, invalid data or overflow return sanitized errors without a partial comparison. No timezone conversion, extrapolation or medical interpretation is performed.

`compare_yearly_activity` accepts `{"baseline_date":"2023-12-31","date":"2024-02-29"}` and compares the full containing calendar years (365 or 366 days). Both yearly analyses use the existing period contract: chronological daily results, `calendar_days`, `source_days`, and per-metric totals, daily averages and measured-day counts. Changes follow the monthly comparison contract, without normalizing different year lengths or incomplete coverage. Missing operands give null changes; a zero baseline or nonrepresentable percentage gives null percent while retaining the absolute change. Four-digit years 0000–9999, leap-century rules, reverse order and same-year anchors are supported. Both dates are validated before source access; same-year anchors read the year once. Up to 732 daily reads reuse the shared archive/cache lookup. For uncovered dates, hundreds of sequential Garmin requests may be needed under the configured pacing and can exceed caller timeouts; import history first for offline comparisons. The tool does not automatically import or refresh archives. Invalid data, aggregate overflow, cancellation or failed reads return sanitized errors without partial results. No extrapolation, timezone conversion or medical interpretation is performed.

`analyze_yearly_activity` accepts `{"date":"2024-02-29"}` and returns the full containing calendar year (365 or 366 days), using the same period calculation and archive/cache lookup as `compare_yearly_activity`. Output includes chronological daily analyses, `calendar_days`, `source_days`, and per-metric `measured_days`, `total` and `daily_average`. Totals cover measured days only; each average divides by that metric's measured days. Unavailable statistics remain explicit nulls, while measured zero counts as data. Years 0000–9999 and Gregorian leap-century rules are supported; the year is never truncated to today. At most 366 daily reads are needed, and other anchors or tools reuse the same daily cache entries. Imported coverage enables offline analysis; uncovered dates may require hundreds of paced API requests and exceed caller timeouts. Archives have no freshness guarantee and are not automatically refreshed. Invalid dates, invalid source data, aggregate overflow, cancellation and failed reads return sanitized errors without partial output. No extrapolation, timezone conversion or medical interpretation is performed.

`analyze_sleep_period` accepts `{"start_date":"2024-02-01","end_date":"2024-02-29"}`. The inclusive range may contain 1–366 dates: select one date for a daily report or explicit week/month/year boundaries. It returns `calendar_days`, `source_days`, chronological `source_dates`, and these grouped statistics:

- `durations_seconds`: `sleep`, `nap`, `deep`, `light`, `rem`, `awake`, `unmeasurable`; each has `measured_days`, an exact integer `total` and `daily_average`.
- `counts.awakenings`: the same count/total/average contract for reported awakenings.
- `measurements`: `average_spo2`, `lowest_spo2`, `respiration`, `heart_rate`, `stress`; each has its own `measured_days` and `daily_average`. SpO2 is percent, respiration breaths/minute, heart rate bpm, and stress is the unconverted Garmin value. `lowest_spo2` averages reported daily minima; it is not a period minimum. Physiological measurements have no summed total.

A present source with no measurements counts toward source coverage only. Missing fields/sources remain unavailable, while measured zero counts as data. Averages divide by each metric's measured dates. Durations and awakening counts must be nonnegative integers; measurements must be nonnegative and finite, and SpO2 must be in 0–100. Negative sentinel values are rejected, not silently reinterpreted. Invalid data, overflow or a failed read returns a sanitized error without a partial report. No missing stages, time in bed, sleep efficiency or medical conclusions are inferred.

`compare_sleep_periods` accepts `{"baseline_start_date":"2024-01-01","baseline_end_date":"2024-01-31","start_date":"2024-02-01","end_date":"2024-02-29"}`. Each period has the same 1–366-date bound and is validated before reads. The response retains both reports and per-metric `changes`: duration/count totals and daily averages, and physiological daily averages only. `absolute = current - baseline`; `percent = absolute / baseline * 100`. Missing operands yield null changes; zero baseline or nonrepresentable percent yields null percent while retaining absolute. `measured_days_equal` compares counts, not completeness. Unequal lengths/coverage are never normalized or extrapolated; reverse order, identical and overlapping periods are supported.

Both sleep tools first read sleep archives in the configured private cache using the same owner/region isolation and snapshot selection as step/calorie analysis: completed refresh catalogs precede committed import dates, then newer checkpoint timestamp and cache key break ties. Archives have no freshness guarantee and incomplete refresh catalogs are ignored. Processed absence is distinct from uncovered dates; refresh gaps do not establish absence. Uncovered contiguous dates use existing exact-range sleep-summary caches/API windows of at most 31 dates. A wholly uncovered year needs twelve requests; fragmented archive gaps can require more. Within a comparison, shared dates (including absences) are read once. Importing sleep history enables offline analysis and comparison after restart, without relying on a fresh ordinary read cache. The tools do not import or refresh archives automatically. Local archive discovery scans the cache per period, and network pacing/caller timeouts still apply. Existing sleep read tools are unchanged.

`analyze_health_period` accepts `{"group":"recovery","start_date":"2024-02-01","end_date":"2024-02-29"}`. Use one inclusive date for a daily report or up to 366 dates for a custom week, month or year. Each dataset returns source dates and a measured-day count and average for each measurement.

| Group | Measurements |
| --- | --- |
| `recovery` | Nightly HRV average and five-minute high, Body Battery charged and drained, overall stress, and stress durations in seconds with measured totals and daily averages |
| `cardiovascular` | Resting, minimum and maximum heart rate in bpm, and daily average and lowest SpO2 in percent |
| `body_composition` | Weight in kilograms, BMI, body fat, body water, bone and muscle mass, visceral fat and metabolic age |
| `aerobic_fitness` | Reported and precise VO2 max values for generic, cycling and rowing, each with separate coverage |

Same-day weight samples are averaged per measurement before averaging across dates. VO2 max retains the first observation per sport and date, including when its measurements are unavailable. Heart rate and SpO2 minima and maxima are averaged from the reported daily values. HRV, VO2 max and other fields without specified units retain Garmin's values.

`analyze_sport_period` uses the same date bounds without a group. It reports active days and distinct activity counts, overall and by Garmin activity type. Duration, distance and calories report measured-activity counts, totals and averages in seconds, meters and kcal. An empty period has zero activities and null volume measurements. The tool uses activity search summaries with multisport child activities excluded. Each activity needs an ID and local start date for deduplication. Conflicting dates for the same ID within a report produce an error. The report omits IDs, start times, free text and GPS.

`compare_health_periods` and `compare_sport_periods` accept the same current bounds plus `baseline_start_date` and `baseline_end_date`. Both periods retain their own coverage. Changes are current minus baseline, with percentages relative to baseline when available and nonzero. Missing measurements stay null and measured zero counts. Totals are compared as recorded for each period, including periods of different lengths. Invalid dates, negative or non-finite analyzed measurements, out-of-range SpO2, overflow and read failures produce errors without a partial report.

The health and sport tools prefer scoped, completed refresh catalogs, then committed import coverage, before reading uncovered dates through the existing caches and API. Archives are snapshots and refreshes retain records absent from later responses. Sport coverage requires a finished import window or a completed refresh over the date. An activity found in an earlier refresh extension outside the current proven windows only establishes that one activity was seen, so analysis fetches that date again. A sport call permits up to 400 search pages across uncovered windows and stops at an empty page for each window. Daily HRV, heart rate and SpO2 each require up to one read per uncovered date. Long or fragmented periods can exceed caller timeouts. Import the relevant history for offline reports. These tools neither start imports nor refresh archives automatically.

### Planned

| Area | Intended capability |
| --- | --- |
| Data coverage | MCP HRV range tools and detailed readings; raw heart rate readings; raw SpO2 readings |
| Synchronization | Refresh of remaining health/detail/workout archives; activity-summary and sleep refresh are available below |
| Remote access | Real-provider and ChatGPT acceptance testing of the implemented OAuth resource server |
| Self-hosting | Distroless Docker image, Coolify guidance, and an installation guide |

These are roadmap items, not features available in this revision. No writes to Garmin data, GPS route storage, Garmin account passwords, scraping, or unofficial endpoints are in scope.

## Architecture

The implemented foundation is deliberately small:

```text
MCP client → STDIO or local Streamable HTTP → read-only daily tools
        │
        ▼
Internal Go client
  ├── explicit health and sleep measurement models
  ├── optional persistent JSON cache
  ├── in-memory credentials and token renewal
  └── serialized HTTPS requests → official Garmin Personal API
```

The target architecture adds the MCP and storage layers:

```text
ChatGPT / MCP client
        │
        ▼
OAuth-protected MCP server [implemented; provider setup required]
        │
        ▼
Read-only tools + comparisons [planned]
        │
        ▼
Synchronization [historical imports and activity refresh implemented]
        │
        ▼
Optional local JSON cache [implemented]
        │
        ▼
Go Garmin client [implemented]
        │ HTTPS
        ▼
Official Garmin Connect Personal API
```

The current module uses only the Go standard library. It has no database, Node.js runtime, Python runtime, or third-party Go dependency. The client under [`internal/garmin/`](internal/garmin/) is internal infrastructure, not a standalone CLI or a public library API.

## Garmin API configuration

The Personal API is intended for individuals accessing their own data for personal, non-commercial use. Review the [official Garmin FAQ](https://developer.garmin.com/gc-developer-program/personal/personal-faq/) and the applicable Garmin terms before using it. The MIT license for this repository does not grant additional rights to Garmin services or data.

### Prepare access

1. Sign in to Garmin Connect Web and open the **Personal API Key** page described in the official FAQ.
2. Create a key, accept the terms, and choose an expiration period.
3. Save the key directly to a private secret store. Garmin displays it only once. Never paste it into a chat, issue, screenshot, or tracked file.
4. Use the region matching your Garmin account: `global` or `china`.

No key is needed to run the current tests. The executable reads `GARMIN_API_KEY`, `GARMIN_REGION`, and `GARMIN_CACHE_DIR` at runtime. For the private Coolify deployment, use the runtime Environment Variables described below; `.env.example` contains empty placeholders only.

### Current developer configuration

The internal client's `Config` type accepts these fields when integrated into Go code:

| Field | Behavior |
| --- | --- |
| `APIKey` | Required Personal API key; supplied privately by the integrating application |
| `Region` | Empty or `global` selects `https://personal.connectapi.garmin.com`; `china` selects `https://personal.connectapi.garmin.cn` |
| `RequestTimeout` | Defaults to 15 seconds |
| `OperationTimeout` | Defaults to 90 seconds, including waits and retries |
| `MinInterval` | Defaults to one second between requests, including authentication |
| `MaxRetries` | Zero selects the default of two additional attempts per request; accepted values are 0–5 |
| `MaxRetryWait` | Defaults to 30 seconds; longer upstream cooldowns are retained for later operations |
| `CacheDir` | Empty disables persistence; a nonempty path enables the [JSON cache](#persistent-json-cache) |
| `CachePolicy` | `RecentTTL`, `HistoryTTL`, and `MissingTTL`; zero fields select the defaults below |

The client exchanges the key for a plain-text bearer token and keeps it in memory. It renews the token automatically; you remain responsible for replacing expired or revoked API keys. The one-second interval is a project default, not a Garmin quota guarantee.

## Persistent JSON cache

Persistence is available through the internal Go client's `Config.CacheDir`, for example `data/cache`. It is disabled by default. The executable exposes this setting as `GARMIN_CACHE_DIR`; the private Compose deployment sets it to `/data/cache` on a named volume. Integrating applications must call `Client.Close()` when finished to release the cache handle and idle HTTP connections.

Use a dedicated directory on a trusted Linux filesystem supporting atomic rename and file/directory synchronization. The directory is created with mode `0700`; an existing directory must have no group or other permissions. Records are written with mode `0600`. The configured directory cannot be a symlink, its parents must be trusted, and subsequent file operations are confined to the opened directory. Unsafe permissions and non-regular record files are rejected.

Each record represents one exact dataset/date-range request. Opaque file names separate credentials and regions without storing API keys or bearer tokens. Only typed, filtered measurements and retrieval metadata are written; raw Garmin response bodies are discarded. Calendar dates, when supplied, must be valid and within the requested period. Requests for the same fresh entry are coalesced within one client.

Default freshness is determined at retrieval time:

| Record | Fresh for |
| --- | --- |
| Request ending on or after seven UTC dates before retrieval, including future dates | 15 minutes |
| Request ending earlier | 30 days |
| Missing data or a successful empty object/array, regardless of period | 5 minutes |

Garmin calendar dates are preserved; UTC is used only for this cache-age policy. `CachePolicy` can override the durations, including for existing records. A missing-data hit continues to return `ErrNoData`; an empty successful range remains an empty successful range. This short retry window lets late data become visible without treating missing measurements as zero.

A fresh cache hit works without contacting Garmin, including after restart. Expired or corrupt records are fetched again. A failed upstream refresh leaves the previous committed record intact and returns the error; stale measurements are not silently substituted. Storage failures are also returned explicitly. Writes use a synchronized temporary file and atomic replacement; abandoned temporary files from interrupted writes are ignored.

The cache currently reuses exact requests only. Overlapping ranges and daily/range requests have separate records; cross-range synchronization remains planned. Activity-history checkpoints are separate durable records, described below. Use one client per owner; separate processes do not coordinate refreshes.

**Freshness is not a retention or deletion policy.** Records remain on disk until removed. Changing a key or region creates a separate namespace and does not erase old records. To clear stored measurements, stop all clients using the directory, remove that cache directory, and recreate it privately or let the next client recreate it. Remove old cache copies from backups separately. The JSON cache is plaintext and relies on the host's filesystem permissions; it is not encrypted or protected against changes by the same OS user. Keep the directory, its parent directories, and backups private and outside tracked files.

## Resumable activity-history import

With `GARMIN_API_KEY` and `GARMIN_CACHE_DIR` configured privately in the environment, run the existing executable in import mode:

```sh
./garmin-mcp -import-activities -start-date=2026-01-01 -end-date=2026-12-31 -page-size=99 -max-pages=5
```

This mode imports activity summaries only and exits without starting MCP. Each run reads at most 1–20 pages (default 5); page size is 1–99 (default 99). Repeat the same dates and page size until stdout reports `complete: true`. The page budget may change between runs. Output contains only `activity_count`, `next_start` and `complete`; health measurements and IDs stay in the private archive. Exit status zero means the bounded batch succeeded, even if `complete` is false. Errors return a nonzero status and preserve committed progress.

The importer follows short pages until an empty/204/null page. Cursor advancement counts raw rows; stored activities are deduplicated by positive activity ID, with the first occurrence retained. Missing IDs fail the page. After every page, the filtered archive and cursor are atomically saved together with owner/region/date/page-size isolation and private permissions. Restart resumes the next uncommitted page; a page already fetched before a failed checkpoint write can be replayed from the ordinary read cache. The internal Go method `Client.ImportActivityHistory` also returns the filtered archive for subsequent processing. Import archives are not yet consumed by MCP analysis tools.

Local limits are 366 inclusive dates, 10,000 raw rows and 4 MiB of checkpoint data per import; exceeding a limit returns an error without advancing that page. Use smaller date ranges when needed. These are local safeguards, not Garmin guarantees. Pagination is not a snapshot: changes at Garmin can cause omissions despite ID deduplication. Prefer settled historical periods. Activity-summary refresh is available below. The multi-window importer below handles larger date ranges. Sleep, daily-summary, HRV, Body Battery, stress, heart rate, SpO2, weight and VO2 max imports are available separately below.

Checkpoints have no TTL, so completed imports perform no network requests on rerun. To deliberately reimport a completed period, use a new private cache directory and retain the old archive until validation. Corrupt checkpoints fail explicitly rather than silently restarting; restore a trusted backup or use a new private directory. Use only one process with the import cache at a time, including during MCP operation; concurrent processes are not coordinated. Archives contain plaintext health data and inherit the cache's retention and host-permission requirements. No GPS, profiles or free text are stored.

## Resumable activity import across date windows

```sh
./garmin-mcp -import-activity-range -start-date=2020-01-01 -end-date=2026-12-31 -page-size=99 -max-pages=5
```

This mode uses the existing private Garmin environment and persistent cache, splitting up to 3,660 inclusive dates into non-overlapping windows of at most 366 dates. Each run reads 1–20 pages in total (default 5), including empty pages used to finish a window. Repeat the same range and page size until `complete: true`; the page budget may change. Short pages continue until an empty/204/null page, then the offset resets for the next window. Empty windows do not stop the whole import. Other import modes, HTTP transport and `-max-batches` cannot be combined with this mode. The original `-import-activities` and its archives remain available separately.

The filtered archive, completed-window date cursor, current offset and total raw-row counter commit atomically after every page, including window transitions. Resume after errors, cancellation or failed storage does not repeat committed pages; an uncommitted cached page can be replayed safely. Positive activity IDs are required and deduplicated across the whole archive, retaining the first occurrence. Global local limits are 10,000 raw rows and 4 MiB per archive; exceeding either preserves the last checkpoint. `Client.ImportActivityRangeHistory` returns the archive to Go callers. Output contains only `activity_count`, `processed_days` (dates in completed windows), `next_start` (current window offset), `raw_rows` and `complete`; no MCP server starts.

The same owner/region/range/page-size isolation, private plaintext storage, no-TTL checkpoints, single-process rule and retention requirements apply. Corrupt checkpoints fail explicitly. Completed imports need no network; use the incremental VO2 max refresh above to update selected dates in a separate catalog. Existing exact-page caching, bounded retries and privacy filtering are reused; GPS, owner profiles and text remain excluded. Pagination is not a Garmin snapshot: source changes may still cause omissions despite ID deduplication. The detail importer below consumes this completed archive. Workout imports are available below; activity-summary refresh is available below.

## Incremental activity refresh

```sh
# Start from the completed activity-range archive for these source dates/page size.
./garmin-mcp -refresh-activities -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -refresh-start-date=2025-01-01 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-pages=5
```

This mode seeds a separate rolling catalog from a completed matching `-import-activity-range` archive. The source dates and page size identify the catalog permanently; the refresh dates select only the 1–366 inclusive dates to recheck. Refresh dates may extend beyond the original end or revisit older periods, but cannot precede the source start or extend the total date bound beyond 3,660 dates. No search is run outside the selected range and no historical archive, detail/workout checkpoint or MCP read is modified. Missing source archives are errors only when creating the catalog; later refreshes use the persisted catalog. Other import modes, HTTP transport, `-max-items` and `-max-batches` cannot be combined with this mode.

Revisions are positive integers. Begin with 1, repeat the same revision and refresh bounds to resume, then increment by exactly one after `complete: true` to start another refresh. A completed current revision returns without network. Older/skipped revisions, changed bounds within a revision and starting another while work is unfinished fail explicitly. Each new revision uses a separate exact-page cache namespace, so ordinary historical caches and earlier revisions cannot hide updates; cached pages of the same revision can still be replayed after a failed write. Each run reads 1–20 pages total (default 5), continuing short pages until empty/204/null. Source ID deduplication is retained; the first occurrence of each ID in a revision wins across pages.

New IDs are appended; changed records replace their entire previous filtered summary, preserving zero separately from missing/null. Identical summaries count as unchanged. IDs absent from a refresh are retained: pagination is not a snapshot and cannot prove deletion. Catalog, revision, page cursor, deduplication state and counters commit atomically after each page. Errors, cancellation or storage limits preserve committed progress. During an unfinished revision the catalog includes the committed subset of updates. `Client.RefreshActivityHistory` returns this catalog to Go callers. Output contains only `revision`, `activity_count`, `added`, `updated`, `unchanged`, `next_start` and `complete`; counters apply to the current revision.

Limits are 10,000 catalog activities, 10,000 raw rows per revision and 4 MiB per checkpoint. The same private permissions, owner/region/source-range/page-size isolation, single-process rule and plaintext retention requirements apply. Catalogs have no TTL; old page-cache files retain the existing retention rules. GPS, routes, profiles, names and free text remain excluded. Choose a recent overlapping range to detect newly recorded activities and corrections; changes outside that range, source deletions and skipped date gaps are not detected automatically. Health/detail/workout archives remain historical snapshots; they are not refreshed by this command.

## Incremental activity details refresh

```sh
# Finish a matching -import-activity-details archive first.
./garmin-mcp -refresh-activity-details -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -activity-ids=123,124 -refresh-revision=1 -max-items=5
```

This mode seeds a separate rolling catalog from a completed matching details import. Source dates and page size identify that archive; they do not restrict the dates of explicitly selected activity IDs. Provide 1–10,000 unique positive int64 IDs, including any new activities to fetch. No activity search or historical pagination runs automatically. Each execution reads 1–20 IDs (default 5); the catalog is limited to 10,000 records and 4 MiB. Other import/refresh modes, HTTP transport, health batch/page budgets and refresh date flags are rejected; no MCP server starts.

Start at revision 1, resume with identical IDs in the same order, then increment by exactly one after completion to refresh a new selection. Each revision has a separate per-ID cache namespace, bypassing fresh ordinary caches while allowing successful uncommitted reads to be replayed after a failed checkpoint write. The original source is unnecessary after catalog creation. New successful details are added, corrections replace the whole filtered detail, and identical details count as unchanged. An existing missing placeholder filled by a successful response counts as updated. HTTP 204/null/404 retains previous details, counts as missing for that revision, and creates no record for a new ID. A 404 may require another request after a failed checkpoint write. Deletions are not inferred.

Catalog, cursor and counters commit atomically after each ID. Errors, cancellation, storage limits and failed writes preserve committed progress; restart resumes without duplicate records or repeated committed IDs. Completed current revisions need no network. Records are sorted by activity ID. Output includes only `revision`, `detail_count` (available catalog details), `added`, `updated`, `unchanged`, `missing_count` (absent reads in this revision), `processed_activities` and `total_activities` (selected IDs). `Client.RefreshActivityDetailsHistory` returns the catalog to Go callers. Missing/null measurements differ from zero; omitted detail fields replace previous values. Existing permissions, owner/region/source isolation, corruption checks, single-process rule, plaintext retention and no-TTL checkpoints apply. Original imports and MCP reads remain unchanged. GPS, profiles, routes, free text and unknown fields stay excluded.

## Resumable activity detail import

```sh
# Finish the source archive first, repeating until complete: true.
./garmin-mcp -import-activity-range -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -max-pages=5
# Then repeat this command until complete: true.
./garmin-mcp -import-activity-details -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -max-items=5
```

This mode requires the same private cache and a completed matching `-import-activity-range` archive (same dates and page size). It never starts or repeats search pagination. On its first run, it freezes the validated unique activity IDs in a separate checkpoint. Each run reads 1–20 details (default 5), reusing the existing detail endpoint, cache and bounded retries. The source may be unavailable after that manifest is saved; resume uses the frozen IDs. The original single-window activity archive is not used as a source. This mode exits without starting MCP and cannot be combined with other import modes, HTTP transport, `-max-pages` or `-max-batches`. `-max-items` is shared by the detail and workout import modes.

Each filtered detail and its cursor commit atomically. Errors, cancellation and storage failures preserve committed progress; an uncommitted cached detail can be replayed without duplicate records. Records retain their source ID even when Garmin omits it from the detail. HTTP 204/null/404 creates an explicit absent record (`data: null`) and advances; other errors stop the run. Missing/null measurements differ from zero. Empty completed sources finish without network. Output contains only `detail_count`, `missing_count`, `processed_activities`, `total_activities` and `complete`. `Client.ImportActivityDetailsHistory` returns the archive to Go callers; existing MCP reads are unchanged.

Local bounds are 10,000 source IDs and 4 MiB per archive. Oversized details cannot advance the cursor; use smaller source date ranges. The same private permissions, owner/region/range/page-size isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt sources/checkpoints and mismatched returned IDs fail explicitly. Completed imports need no network; use the incremental activity details refresh above to update selected IDs in a separate catalog. GPS, routes, profiles, devices, metadata, free text and unknown fields remain excluded. The workout importer below uses the same source independently. Activity-summary refresh is available below; this archive remains a historical snapshot.

## Incremental activity workout refresh

```sh
# Finish a matching -import-activity-workouts archive first.
./garmin-mcp -refresh-activity-workouts -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -activity-ids=123,124 -refresh-revision=1 -max-items=5
```

This mode seeds a separate rolling catalog from a completed matching workout import. Source dates and page size identify that archive; they do not restrict the dates of explicitly selected activity IDs. Provide 1–10,000 unique positive int64 IDs, including new activities if needed. No activity search or historical pagination runs automatically. Each execution reads 1–20 IDs (default 5); the catalog is limited to 10,000 activity records and 4 MiB. The existing bounds of 100 workouts and 1,000 steps per response apply. Other import/refresh modes, HTTP transport, health batch/page budgets and refresh date flags are rejected; no MCP server starts.

Start at revision 1, resume with identical IDs in the same order, then increment by exactly one after completion to refresh a new selection. Each revision has a separate per-ID cache namespace, bypassing fresh ordinary caches while allowing successful uncommitted reads to be replayed after failed writes. The original source is unnecessary after catalog creation. New successful lists are added, corrections replace the entire list, and identical lists count as unchanged. A missing source placeholder filled by a successful response counts as updated. **A successful empty list replaces previous workouts; HTTP 204/null/404 retains them**, counts as missing for that revision, and creates no record for a new ID. A 404 may require another request after a failed checkpoint write. Missing responses do not prove deletion.

Catalog, cursor and counters commit atomically after each ID. Errors, cancellation, storage limits and failed writes preserve committed progress; restart resumes without duplicate records or repeated committed IDs. Completed current revisions need no network. Activity records are sorted by ID; workouts and steps retain their order, including identical workouts and repeated indices. Encoded targets, durations and repeats are not expanded or converted; fractions, null and zero remain distinct. Output contains only `revision`, `workout_count` (retained workouts), `empty_count` (successful empty lists in the catalog), `added`, `updated`, `unchanged` (activity records), `missing_count` (absent reads this revision), `processed_activities` and `total_activities` (selected IDs). `Client.RefreshActivityWorkoutsHistory` returns the catalog to Go callers. Existing permissions, owner/region/source isolation, corruption checks, single-process rule, plaintext retention and no-TTL checkpoints apply. Original imports, details refresh and MCP reads remain unchanged. Names, notes, coaching text, profiles, GPS and unknown fields stay excluded.

## Resumable activity workout import

```sh
# Use the same completed activity-range archive as the detail importer.
./garmin-mcp -import-activity-workouts -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -max-items=5
```

This mode requires a completed matching `-import-activity-range` archive in the same private cache (same dates and page size). It reuses the source-ID loader and freezes a separate manifest before any workout read, without repeating pagination or requiring a detail import. Each run reads workouts for 1–20 activities (default 5); repeat until `complete: true`, changing the budget if needed. Other import modes, HTTP transport, `-max-pages` and `-max-batches` cannot be combined with this mode. No MCP server starts.

Filtered workouts and the activity cursor commit atomically together. Errors, cancellation and failed writes preserve progress; uncommitted cached responses can be replayed without adding duplicate activity records. All workouts and steps within each response retain their original order, including repeated indices; encoded targets, durations and repeats are not expanded or converted. HTTP 204/null/404 is saved as `data: null`, distinct from a successful empty `data: []`. Missing/null numbers differ from zero. Output contains only `workout_count` (total retained workouts), `empty_count` (activities with successful empty lists), `missing_count`, `processed_activities`, `total_activities` and `complete`. `Client.ImportActivityWorkoutsHistory` returns the archive to Go callers; existing MCP reads are unchanged.

The manifest remains sufficient if the source is later unavailable. Local bounds are 10,000 source IDs and 4 MiB per archive; the existing per-response bounds of 100 workouts and 1,000 steps apply. Oversized responses/archives fail without advancing the cursor. The same private permissions, owner/region/range/page-size isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt sources/checkpoints fail explicitly; empty sources and completed imports need no network. Use the incremental activity workout refresh above to update selected IDs in a separate catalog. Names, notes, creation times, manufacturers, coaching text, profiles, GPS and unknown fields remain excluded. Activity-summary refresh is available below; this archive remains a historical snapshot.

## Resumable sleep-history import

With the same private Garmin environment and `GARMIN_CACHE_DIR`, run:

```sh
./garmin-mcp -import-sleep -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
```

This mode exits without starting MCP. It uses the existing grouped sleep endpoint in successive windows of at most 31 inclusive dates. The local archive limit is 3,660 inclusive dates; Garmin's actual historical availability is unknown. Each run processes 1–20 windows (default 5). Repeat the same dates until stdout reports `complete: true`; the batch budget can change. Output contains only `sleep_count`, `processed_days` and `complete`. Exit zero means this batch succeeded, including when more windows remain. Activity pagination flags cannot be combined with sleep mode.

Every successful window atomically commits the filtered archive and processed-date cursor together. Empty/204/null windows advance that cursor without inventing measurements or ending traversal early. Records require a valid date inside their window; repeated dates keep their first occurrence. The archive is sorted by date, with missing/null measurements distinct from zero. `Client.ImportSleepHistory` returns it to integrating Go callers. Archives and ordinary read caches remain separate; MCP analysis tools do not yet consume archives.

The importer reuses existing retry, pacing, private-storage and exact-request-cache policies. Failed or cancelled windows do not advance the committed cursor; restart retries that window, using a fresh ordinary cache entry when available. Checkpoints have no TTL, are isolated by owner/region/date range and reject corruption explicitly. Completed imports make no further requests. Use a new private cache directory to refresh completed history. The 4 MiB archive limit, single-process rule, plaintext storage and retention requirements described for activity imports also apply. Daily-summary imports are also available below; dedicated imports for the remaining health metrics and incremental refresh remain planned.

## Incremental sleep refresh

```sh
# Finish a matching -import-sleep archive first, using the same source dates.
./garmin-mcp -refresh-sleep -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode seeds a separate rolling catalog from a completed matching `-import-sleep` archive in the same private cache. The source dates identify the catalog permanently; refresh dates select only the dates to recheck, in windows of at most 31 inclusive dates. Each run reads 1–20 windows (default 5). The targeted range may revisit historical dates or extend beyond the original end, while remaining within 3,660 inclusive dates from the source start. It cannot precede the source start. The source is unnecessary once the catalog has been created. Original imports, activity refresh and MCP reads are unchanged; no MCP server starts. Other import/refresh modes, HTTP transport and activity pagination/item flags cannot be combined with this mode.

Start at revision 1, repeat the same revision and refresh bounds to resume, and increment by exactly one only after `complete: true`. A completed current revision returns without network. Older/skipped revisions, changed bounds within a revision and starting another before completion fail explicitly. Each new revision has a separate exact-window cache namespace, so older caches cannot hide corrections; a cached window of the same revision can still be replayed after failed storage.

New dates are added, corrected records replace their entire filtered daily measurement, and identical records count as unchanged. Duplicate dates keep their first occurrence per revision. The catalog remains unique and chronological, preserving missing/null measurements separately from zero. Missing dates and empty/204/null windows retain previous records, advance the processed-date cursor and do not stop traversal early; no measurements are invented. Catalog, cursor, deduplication state and counters commit atomically together after every window. Errors, cancellation and failed writes preserve committed progress. During an unfinished revision the catalog contains only its committed updates. Output contains only `revision`, `sleep_count`, `added`, `updated`, `unchanged`, `processed_days` (dates processed in this revision, including absent days) and `complete`. `Client.RefreshSleepHistory` returns the catalog to Go callers.

Local limits are 3,660 dated records and 4 MiB per checkpoint. The same private permissions, owner/region/source-range isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt sources/checkpoints fail explicitly. GPS, identifiers, profiles, timestamps, free text and unknown fields remain excluded. Dates outside the selected range, gaps between refresh ranges and source deletions are not inferred or reconciled automatically. Other health/detail/workout archive refresh remains planned.

## Incremental daily-summary refresh

```sh
# Finish a matching -import-daily-summary archive first.
./garmin-mcp -refresh-daily-summary -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode creates a separate rolling catalog from the completed daily-summary archive with the same source dates and private cache. It rechecks only selected dates using the existing flat daily endpoint, including steps and total/active/BMR calories. Each run processes 1–20 dates (default 5), with a total coverage limit of 3,660 inclusive dates from the source start and 4 MiB per checkpoint. Refresh dates may revisit history or extend past the source end, but cannot precede the source start. The source is unnecessary after catalog creation. Other import/refresh modes, HTTP transport and activity pagination/item flags are rejected; no MCP server starts.

Start at revision 1, resume with identical revision and refresh bounds, then increment by exactly one after completion. Each revision uses a separate daily cache namespace to fetch corrections despite fresh historical caches; same-revision reads can be replayed after a failed write. A completed current revision returns without network. New dates are added, corrections replace entire filtered records, and identical records count as unchanged. Records require the requested calendar date. Empty/204/null responses retain previous records and advance without inventing measurements or stopping early; deletions and changes outside the selected dates are not inferred. Missing/null values remain distinct from zero.

Catalog, cursor and counters commit atomically after each date. Errors, cancellation and failed writes preserve committed progress; restart resumes without duplicate dates. Output contains only `revision`, `summary_count`, `added`, `updated`, `unchanged`, `processed_days` and `complete`. `Client.RefreshDailySummaryHistory` returns the chronological catalog to Go callers. The existing private permissions, owner/region/source-range isolation, corruption checks, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Original archives and MCP reads are preserved. GPS, profiles, identifiers, timestamps, free text and unknown fields remain excluded.

## Resumable daily-summary history import

```sh
./garmin-mcp -import-daily-summary -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
```

With the same private Garmin environment and persistent cache, this mode imports the existing daily summary, including steps, step goals and total/active/BMR calories. Each batch reads one date from the flat daily endpoint; it does not use the distinct grouped V2 schema. Each run processes 1–20 dates (default 5), within an archive of at most 3,660 inclusive dates and 4 MiB. Repeat the same range until `complete: true`; the budget can change. Output contains only `summary_count`, `processed_days` and `complete`, with exit zero for a successful bounded run. Import modes are mutually exclusive; activity pagination flags are rejected.

After each successful date, the filtered archive and cursor are saved atomically together. Dates are unique and chronological; replay of an uncommitted date cannot duplicate a stored record. HTTP 204/null advances the cursor without a fabricated record; missing/null measurements differ from zero. A successful record must carry the requested date. Corrupt checkpoints and date mismatches fail explicitly. The existing exact-request cache, retries and pacing are reused, including replay after interrupted storage. `Client.ImportDailySummaryHistory` returns the filtered archive to Go callers; MCP analysis tools do not yet consume it.

The same owner/region/range isolation, private plaintext storage, single-process rule and retention requirements apply. Checkpoints have no TTL; completed runs make no further requests. Use a new private cache directory to refresh completed history. Garmin's actual historical availability is unknown. GPS, profiles, text and unknown fields remain excluded. HRV imports are available below; dedicated imports for the remaining health metrics are still planned.

## Incremental HRV refresh

```sh
# Finish a matching -import-hrv archive first.
./garmin-mcp -refresh-hrv -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode seeds a separate rolling catalog from a completed matching HRV archive in the same private cache. It rechecks only selected dates through the existing daily HRV endpoint, preserving the numerical summary and baseline without conversion or interpretation. Each run processes 1–20 dates (default 5), within total coverage of 3,660 inclusive dates from the source start and 4 MiB per checkpoint. Refresh dates may revisit history or extend beyond the source end, but cannot precede the source start. The source is unnecessary after catalog creation. Other import/refresh modes, HTTP transport and activity pagination/item flags are rejected; no MCP server starts.

Start at revision 1, resume with identical revision and refresh bounds, and increment by exactly one after completion. Each revision uses its own daily cache namespace, so fresh historical caches cannot hide corrections; reads from the same revision can be replayed after a failed checkpoint write. Completed current revisions return without network. New dates are added, corrections replace the entire filtered summary and baseline, and identical records count as unchanged. `hrvSummary.calendarDate` must match the requested date; absent summaries/dates fail explicitly. HTTP 204/null retains existing records and advances without inventing measurements. Missing/null measurements remain distinct from zero; deletions and changes outside the selected dates are not inferred.

Catalog, cursor and counters commit atomically after each date. Errors, cancellation and failed writes preserve committed progress; restart resumes without duplicate dates. Output contains only `revision`, `hrv_count`, `added`, `updated`, `unchanged`, `processed_days` and `complete`. `Client.RefreshHRVHistory` returns the chronological catalog to Go callers. Existing private permissions, owner/region/source-range isolation, corruption checks, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Original imports and MCP reads remain unchanged. GPS, profiles, individual HRV readings, timestamps, status/feedback and unknown fields remain excluded.

## Resumable HRV history import

```sh
./garmin-mcp -import-hrv -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
```

With the same private Garmin environment and persistent cache, this mode imports the existing daily HRV summary and numerical baseline. It reads 1–20 dates per run (default 5), with local limits of 3,660 inclusive dates and 4 MiB per archive. Repeat the same range until `complete: true`; the budget may change. Output contains only `hrv_count`, `processed_days` and `complete`; exit zero means the bounded run succeeded. This mode exits without starting MCP and cannot be combined with other import modes or activity pagination flags.

A record must contain `hrvSummary.calendarDate` matching the requested date. Absent summaries/dates are rejected, while HTTP 204/null advances the cursor without a fabricated record. Numerical zero differs from missing/null, including within the baseline. Dates are unique and chronological. The existing private cache, bounded retries and pacing are reused; each date atomically commits the archive and cursor, allowing restart and replay without duplicates after a failed write. Corrupt checkpoints fail explicitly. `Client.ImportHRVHistory` returns the filtered archive to Go callers; MCP tools still use their existing reads.

The other imports' owner/region/range isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints also apply. Completed runs need no network; use a new private cache directory to refresh completed history. GPS, profiles, individual HRV readings, timestamps, status/feedback and unknown fields are excluded. No unit conversion or interpretation is added. Garmin's actual historical availability is unknown. To update selected HRV dates, use the incremental refresh above; the original import remains a historical snapshot.

## Incremental Body Battery refresh

```sh
# Finish a matching -import-body-battery archive first.
./garmin-mcp -refresh-body-battery -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode seeds a separate rolling catalog from a completed matching Body Battery archive in the same private cache. It rechecks only selected dates through the existing daily reports endpoint, in windows of at most 31 inclusive dates. Each run processes 1–20 windows (default 5), within total coverage of 3,660 inclusive dates from the source start and 4 MiB per checkpoint. Refresh dates may revisit history or extend beyond the source end, but cannot precede the source start. The source is unnecessary after catalog creation. Other import/refresh modes, HTTP transport and activity pagination/item flags are rejected; no MCP server starts.

Start at revision 1, resume with identical revision and refresh bounds, and increment by exactly one after completion. Each revision has a separate window cache namespace, so fresh historical caches cannot hide corrections; reads from the same revision can be replayed after a failed checkpoint write. Completed current revisions return without network. New dates are added, corrected reports replace their entire filtered charge/drain record, and identical records count as unchanged. Dates must be present and inside the requested window; duplicate dates keep their first occurrence per revision. Missing dates and empty/204/null windows retain existing records and advance without inventing measurements or ending traversal early. Missing/null measurements remain distinct from zero; deletions and changes outside the selected dates are not inferred.

Catalog, cursor, deduplication state and counters commit atomically after each window. Errors, cancellation and failed writes preserve committed progress; restart resumes without duplicate dates. Output contains only `revision`, `body_battery_count`, `added`, `updated`, `unchanged`, `processed_days` and `complete`. `Client.RefreshBodyBatteryHistory` returns the chronological catalog to Go callers. Existing private permissions, owner/region/source-range isolation, corruption checks, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Original imports and MCP reads remain unchanged. GPS, profiles, raw readings, timestamps, feedback, activity events and unknown fields remain excluded.

## Resumable Body Battery history import

```sh
./garmin-mcp -import-body-battery -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
```

With the same private Garmin environment and persistent cache, this mode reads the existing grouped daily-report endpoint in windows of at most 31 inclusive dates. Each run processes 1–20 windows (default 5), with local archive limits of 3,660 dates and 4 MiB. Repeat the same range until `complete: true`; the budget may change. Output contains only `body_battery_count`, `processed_days` and `complete`, with exit zero for a successful bounded run. No MCP server starts; other import modes and activity pagination flags cannot be combined with this mode.

The archive retains only date, daily charged and drained values on Garmin's 0–100 scale. Dates are required, validated inside their window, deduplicated with first occurrence retained and sorted chronologically. Missing/null measurements remain distinct from zero. Empty/204/null windows advance the date cursor without fabricated records or premature completion. Each window atomically commits archive and cursor together; errors or cancellation preserve committed progress, and uncommitted windows can be replayed from the existing read cache without duplicates. `Client.ImportBodyBatteryHistory` returns the archive to Go callers; existing MCP reads are unchanged.

The same private permissions, owner/region/range isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt checkpoints fail explicitly; completed runs need no network. Use the incremental Body Battery refresh above to update selected dates in a separate catalog; this import remains a historical snapshot. GPS, profiles, interval readings, timestamps, feedback/events and unknown fields are excluded. Garmin's actual historical availability is unknown.

## Incremental stress refresh

```sh
# Finish a matching -import-stress archive first.
./garmin-mcp -refresh-stress -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode seeds a separate rolling catalog from a completed matching stress archive in the same private cache. It rechecks selected dates through the existing grouped endpoint in windows of at most 28 inclusive dates. Each run processes 1–20 windows (default 5); total coverage is bounded to 3,660 inclusive dates from the source start and 4 MiB per checkpoint. Refresh dates may revisit history or extend beyond the source end, but cannot precede the source start. The source is unnecessary after catalog creation. Other import/refresh modes, HTTP transport and activity pagination/item flags are rejected; no MCP server starts.

Start at revision 1, resume with identical revision and refresh bounds, and increment by exactly one after completion. Each revision has a separate window cache namespace, so fresh historical caches cannot hide corrections; same-revision reads can be replayed after a failed checkpoint write. Completed current revisions return without network. New dates are added, corrections replace all filtered values, and identical records count as unchanged. Dates must be present and inside their window; duplicates keep their first occurrence per revision. Missing dates and empty/204/null windows retain existing records and advance without inventing measurements or stopping early. Absent/null values, empty values and numerical zero remain distinct; fractional durations in seconds are preserved. Deletions and changes outside the selected dates are not inferred.

Catalog, cursor, deduplication state and counters commit atomically after each window. Errors, cancellation and failed writes preserve committed progress; restart resumes without duplicate dates. Output contains only `revision`, `stress_count`, `added`, `updated`, `unchanged`, `processed_days` and `complete`. `Client.RefreshStressHistory` returns the chronological catalog to Go callers. Existing private permissions, owner/region/source-range isolation, corruption checks, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Original imports and MCP reads remain unchanged. Only the five documented numerical stress metrics are retained; GPS, profiles, raw readings, timestamps, text and unknown metric keys remain excluded.

## Resumable stress history import

```sh
./garmin-mcp -import-stress -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
```

This mode uses the existing grouped stress endpoint in windows of at most 28 inclusive dates. A private persistent cache is required. Each run processes 1–20 windows (default 5), with local limits of 3,660 dates and 4 MiB per archive. Repeat the same range until `complete: true`; the budget may change. Output contains only `stress_count`, `processed_days` and `complete`. This mode exits without starting MCP and cannot be combined with other import modes or activity pagination flags.

Only `calendarDate` and the five documented numerical stress metrics are retained: overall stress level and high, medium, low and rest stress durations (seconds). Dates are required and validated inside each window, deduplicated with the first occurrence retained, and sorted chronologically. Missing/null measurements differ from zero; empty/204/null windows advance without fabricated records or premature completion. Archive and cursor are saved atomically after each window. Restart after errors, cancellation or failed storage preserves committed progress; an uncommitted cached window can be replayed without duplicates. `Client.ImportStressHistory` returns the filtered archive to Go callers; existing MCP reads are unchanged.

The same private permissions, owner/region/range isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt checkpoints fail explicitly; completed runs need no network. Use the incremental stress refresh above to update selected dates in a separate catalog; the original import remains a historical snapshot. GPS, profiles, interval readings, timestamps, text and unknown metric keys are excluded. No interpretation is added; Garmin's actual historical availability is unknown.

## Incremental heart rate refresh

```sh
# Finish a matching -import-heart-rate archive first.
./garmin-mcp -refresh-heart-rate -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode seeds a separate rolling catalog from a completed matching heart rate archive in the same private cache. It rechecks selected dates through the existing daily endpoint, retaining the six numerical fields in bpm. Each run processes 1–20 dates (default 5), within total coverage of 3,660 inclusive dates from the source start and 4 MiB per checkpoint. Refresh dates may revisit history or extend beyond the source end, but cannot precede the source start. The source is unnecessary after catalog creation. Other import/refresh modes, HTTP transport and activity pagination/item flags are rejected; no MCP server starts.

Start at revision 1, resume with identical revision and refresh bounds, and increment by exactly one after completion. Each revision uses a separate daily cache namespace, so fresh historical caches cannot hide corrections; same-revision reads can be replayed after a failed checkpoint write. Completed current revisions return without network. New dates are added, corrections replace the entire filtered record, and identical records count as unchanged. `calendarDate.localDate` must match the requested date; flat, absent or invalid dates are rejected. HTTP 204/null retains existing records and advances without invented measurements. Missing/null measurements remain distinct from zero; deletions and changes outside the selected dates are not inferred.

Catalog, cursor and counters commit atomically after each date. Errors, cancellation and failed writes preserve committed progress; restart resumes without duplicate dates. Output contains only `revision`, `heart_rate_count`, `added`, `updated`, `unchanged`, `processed_days` and `complete`. `Client.RefreshHeartRateHistory` returns the chronological catalog to Go callers. Existing private permissions, owner/region/source-range isolation, corruption checks, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Original imports and MCP reads remain unchanged. GPS, profiles, raw/flagged readings, descriptors, UTC timestamps and unknown fields remain excluded.

## Resumable heart rate history import

```sh
./garmin-mcp -import-heart-rate -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
```

With the same private Garmin environment and persistent cache, this mode imports the existing daily heart rate measurements and configured thresholds in bpm. Each batch reads one date; the budget is 1–20 dates per run (default 5), with local limits of 3,660 inclusive dates and 4 MiB per archive. Repeat the same range until `complete: true`; the budget may change. Output contains only `heart_rate_count`, `processed_days` and `complete`. No MCP server starts; other import modes and activity pagination flags cannot be combined with this mode.

Each record must contain `calendarDate.localDate` matching the requested date; missing dates and flat date strings are rejected. HTTP 204/null advances without a fabricated record, and missing/null measurements differ from zero. Records are unique and chronological. Archive and cursor commit atomically after every successful date, allowing restart after errors or cancellation and replay of an uncommitted cached date after storage failure without duplicates. `Client.ImportHeartRateHistory` returns the filtered archive to Go callers; existing MCP reads are unchanged.

The same private permissions, owner/region/range isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt checkpoints fail explicitly; completed imports need no network. Use the incremental heart rate refresh above to update selected dates in a separate catalog; the original import remains a historical snapshot. GPS, profiles, raw/flagged readings, descriptors, timestamps, UTC date representations and unknown fields remain excluded. Thresholds are passed through without diagnostic interpretation. Garmin's actual historical availability is unknown. Activity-summary refresh is available below; this archive remains a historical snapshot.

## Incremental SpO2 refresh

```sh
# Finish a matching -import-spo2 archive first.
./garmin-mcp -refresh-spo2 -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode seeds a separate rolling catalog from a completed matching SpO2 archive in the same private cache. It rechecks selected dates through the existing daily endpoint, preserving the six saturation measurements in percent, including fractional averages and missing/null values separately from zero. Each run processes 1–20 dates (default 5), within total coverage of 3,660 inclusive dates from the source start and 4 MiB per checkpoint. Dates may revisit history or extend beyond the source end, but cannot precede the source start. The source is unnecessary after catalog creation. Other import/refresh modes, HTTP transport and activity pagination/item flags are rejected; no MCP server starts.

Start at revision 1, resume with identical revision and refresh bounds, then increment by exactly one after completion. Each revision has its own daily cache namespace so historical caches cannot hide corrections; same-revision reads can be replayed after a failed checkpoint write. Completed current revisions need no network. New dates are added, corrections replace the entire filtered record, and identical records count as unchanged. A flat `calendarDate` must match the requested date; absent, nested or invalid dates are rejected. HTTP 204/null retains existing records and advances without invented measurements. Deletions and changes outside the selected dates are not inferred.

Catalog, cursor and counters commit atomically after every date. Errors, cancellation and failed writes preserve committed progress; restart resumes without duplicate dates. Output contains only `revision`, `spo2_count`, `added`, `updated`, `unchanged`, `processed_days` and `complete`. `Client.RefreshSpO2History` returns the chronological catalog to Go callers. Existing private permissions, owner/region/source-range isolation, corruption checks, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Original imports and MCP reads remain unchanged. GPS, profiles, individual/hourly readings, environment data, descriptors, timestamps and unknown fields remain excluded. No conversion or medical interpretation is added.

## Resumable SpO2 history import

```sh
./garmin-mcp -import-spo2 -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
```

With the same private Garmin environment and persistent cache, this mode imports the six existing daily saturation measurements in percent, preserving fractional averages and missing/null values separately from zero. Each batch reads one date; the budget is 1–20 dates per run (default 5), with local limits of 3,660 inclusive dates and 4 MiB per archive. Repeat the same range until `complete: true`; the budget may change. Output contains only `spo2_count`, `processed_days` and `complete`. No MCP server starts; other import modes and activity pagination flags cannot be combined with this mode.

Each record requires a flat `calendarDate` matching the requested date. HTTP 204/null advances without a fabricated record. Dates remain unique and chronological. Archive and cursor commit atomically after each successful date; errors or cancellation preserve committed progress, and an uncommitted cached date can be replayed after storage failure without duplicates. `Client.ImportSpO2History` returns the filtered archive to Go callers; existing MCP reads are unchanged.

The same private permissions, owner/region/range isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt checkpoints fail explicitly; completed imports need no network. Use the incremental SpO2 refresh above to update selected dates in a separate catalog; the original import remains a historical snapshot. GPS, profiles, individual/hourly readings, descriptors, timestamps and unknown fields remain excluded. No conversion or medical interpretation is added; Garmin's actual historical availability is unknown. Activity-summary refresh is available below; this archive remains a historical snapshot.

## Incremental weight refresh

```sh
# Finish a matching -import-weight archive first.
./garmin-mcp -refresh-weight -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode seeds a separate rolling catalog from a completed matching weight archive in the same private cache. It rechecks selected dates in windows of up to 364 inclusive dates. Each run processes 1–20 windows (default 5), within total coverage of 3,660 dates from the source start, 10,000 entries and 4 MiB per checkpoint. Refresh dates may revisit history or extend beyond the source end, but cannot precede the source start. The source is unnecessary after catalog creation. Other import/refresh modes, HTTP transport and activity pagination/item flags are rejected; no MCP server starts.

Start at revision 1, resume with identical revision and refresh bounds, then increment by exactly one after completion. Each revision has its own window cache namespace so historical caches cannot hide corrections; same-revision reads can be replayed after a failed checkpoint write. A returned date replaces its entire group of weigh-ins: all same-day entries, including identical filtered measurements, retain Garmin's order. Dates remain chronological. **There is no retained identity for individual weigh-ins:** changes in group size, values or order count as a date correction. Dates absent from a response, including empty/204/null windows, retain existing entries; complete removal of a date's entries cannot be inferred. Every returned entry requires a valid `calendarDate` inside its requested window. Weight stays in kilograms, composition values retain their original units, and missing/null measurements remain distinct from zero.

Catalog, cursor and counters commit atomically after every window. Errors, cancellation and failed writes preserve committed progress; restart resumes without appending a window twice. Completed current revisions need no network. Output contains only `revision`, `weight_count` (entries), `added`, `updated`, `unchanged` (these three count dates), `processed_days` and `complete`. `Client.RefreshWeightHistory` returns the catalog to Go callers. Existing private permissions, owner/region/source-range isolation, corruption checks, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Original imports and MCP reads remain unchanged. GPS, profiles, identifiers, timestamps, epoch dates and unknown fields remain excluded.

## Resumable weight history import

```sh
./garmin-mcp -import-weight -start-date=2024-01-01 -end-date=2025-12-31 -max-batches=5
```

With the same private Garmin environment and persistent cache, this mode reads the existing weight endpoint in non-overlapping windows of at most 364 inclusive dates. Each run processes 1–20 windows (default 5), with local archive limits of 3,660 dates, 10,000 entries and 4 MiB. Repeat the same range until `complete: true`; the budget may change. Output contains only `weight_count`, `processed_days` and `complete`. No MCP server starts; other import modes and activity pagination flags cannot be combined with this mode.

Weight remains in kilograms and the existing numerical body-composition fields retain Garmin's values without conversion. Each entry must have a `calendarDate` inside its window. Entries are sorted chronologically, preserving Garmin's order within each date. Multiple same-day entries, including identical filtered measurements, are retained: dates and filtered values cannot identify individual weigh-ins. Atomic commits of archive and cursor, together with disjoint windows, prevent retries or restarts from appending a window twice. This does not remove duplicates supplied by Garmin within a response. Empty/204/null windows advance without fabricated measurements or premature completion; missing/null values differ from zero. `Client.ImportWeightHistory` returns the filtered archive to Go callers; existing MCP reads are unchanged.

Errors, cancellation and storage failures preserve committed progress; an uncommitted window can be replayed from the existing read cache. Limits reject the whole window without advancing the cursor. The same private permissions, owner/region/range isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt checkpoints fail explicitly; completed imports need no network. Use the incremental weight refresh above to update selected dates in a separate catalog; the original import remains a historical snapshot. GPS, profiles, identifiers, timestamps, epoch dates and unknown fields remain excluded. Garmin's actual historical availability is unknown. Activity-summary refresh is available below; this archive remains a historical snapshot.

## Incremental VO2 max refresh

```sh
# Finish a matching -import-vo2-max archive first.
./garmin-mcp -refresh-vo2-max -start-date=2024-01-01 -end-date=2024-12-31 -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 -refresh-revision=1 -max-batches=5
```

This mode seeds a separate rolling catalog from a completed matching VO2 max archive in the same private cache. It rechecks selected dates in windows of up to 31 inclusive dates, with 1–20 windows per run (default 5), total coverage of 3,660 dates from the source start and 4 MiB per checkpoint. Dates may revisit history or extend beyond the source end, but cannot precede the source start. The source is unnecessary after catalog creation. Other import/refresh modes, HTTP transport and activity pagination/item flags are rejected; no MCP server starts.

Start at revision 1, resume with identical revision and refresh bounds, then increment by exactly one after completion. Each revision has its own window cache namespace so historical caches cannot hide corrections; same-revision reads can be replayed after a failed checkpoint write. **Identity is date plus sport** (`generic`, `cycling`, `rowing`). New sport measurements are added, corrections replace the whole returned sport group, and identical groups count as unchanged. The first occurrence per date/sport/revision wins. Different sports in an upstream row may have different dates; the catalog regroups them into chronological rows sharing one date. Each present sport requires a valid date inside its requested window; rows without any sport are rejected. Missing sports/dates and empty/204/null windows retain existing measurements. Deletions are not inferred. Fractional values and missing/null versus zero are preserved; the pinned schema does not specify units, so no conversion is applied.

Catalog, cursor, deduplication and counters commit atomically after each window. Errors, cancellation and failed writes preserve committed progress; restart resumes without duplicate date/sport pairs. Completed current revisions need no network. Output contains only `revision`, `vo2_max_count` (date rows), `added`, `updated`, `unchanged` (these three count date/sport pairs), `processed_days` and `complete`. `Client.RefreshVO2MaxHistory` returns the catalog to Go callers. Existing private permissions, owner/region/source-range isolation, corruption checks, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Original imports and MCP reads remain unchanged. GPS, profiles, identifiers, timestamps, raw readings, text and unknown fields remain excluded.

## Resumable VO2 max history import

```sh
./garmin-mcp -import-vo2-max -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
```

With the same private Garmin environment and persistent cache, this mode uses the existing grouped VO2 max endpoint in windows of at most 31 inclusive dates (a local request bound). Each run processes 1–20 windows (default 5), with local archive limits of 3,660 dates and 4 MiB. Repeat the same range until `complete: true`; the budget may change. Output contains only `vo2_max_count` (dates with at least one sport), `processed_days` and `complete`. No MCP server starts; other import modes and activity pagination flags cannot be combined with this mode.

Generic, cycling and rowing groups are retained with their numerical values, without unit conversion or interpretation. Each present group requires a date inside its window; rows without any sport are rejected. Groups with different dates are split into chronological archive rows, each containing only sports measured on that date. Each date/sport pair appears once, with its first occurrence retained even when its values are missing/null. Missing sports remain absent and numerical zero differs from missing/null. Empty/204/null windows advance without fabricated records or premature completion. `Client.ImportVO2MaxHistory` returns the normalized archive to Go callers; existing MCP reads are unchanged.

Archive and cursor commit atomically after each window. Errors, cancellation and failed storage preserve committed progress; uncommitted cached windows can be replayed without duplicates. The same private permissions, owner/region/range isolation, single-process rule, plaintext retention requirements and no-TTL checkpoints apply. Corrupt checkpoints, including rows with inconsistent sport dates, fail explicitly. Completed imports need no network; use the incremental VO2 max refresh above to update selected dates in a separate catalog. GPS, profiles, identifiers, timestamps and unknown fields remain excluded. Garmin's actual historical availability is unknown. Activity-summary refresh is available below; this archive remains a historical snapshot.

## Local development

Use **Go 1.27 or newer**, as declared in [`go.mod`](go.mod). From a local checkout:

```sh
go test ./...
go vet ./...
```

Where CGO and a C compiler are available, also run:

```sh
go test -race ./...
```

Tests use local `httptest` servers, synthetic credentials, and synthetic measurements. They do not read Garmin secrets from the environment or contact Garmin. Passing these checks does not establish real-account or ChatGPT compatibility.

## Running the local MCP server

Build the executable:

```sh
go build -o bin/garmin-mcp ./cmd/garmin-mcp
```

Configure `GARMIN_API_KEY` privately in the launching process environment, using your host's secret management. Never supply it in command arguments, connection URLs, chat, Telegram, or tracked configuration. Optional `GARMIN_REGION` accepts `global` (default) or `china`; `GARMIN_CACHE_DIR` enables the existing persistent cache and must point to a private directory outside Git. No credentials are needed for tests.

STDIO is the default. Configure a local MCP client to launch `bin/garmin-mcp` with the private environment inherited from its host:

```sh
./bin/garmin-mcp
```

For local Streamable HTTP:

```sh
./bin/garmin-mcp -transport=http -listen=127.0.0.1:8080
```

The MCP endpoint is `http://127.0.0.1:8080/mcp`. Without OAuth configuration this mode is stateless and requires a literal loopback IP for the listener; browser requests with a foreign Origin or Host are rejected. Do not expose this unauthenticated HTTP mode publicly. The private deployment below uses supervised STDIO instead of an HTTP listener. STDIO reserves stdout for MCP messages; startup failures go to stderr. SIGINT/SIGTERM stop the server.

## OAuth-protected HTTP

The server can act as an OAuth resource server for a **separate trusted authorization server**. It does not issue tokens, collect login passwords, or implement consent screens. It uses the official MCP SDK bearer middleware, RFC 9728 discovery, and HTTPS RFC 7662 introspection. No additional dependencies are required.

Set all six variables privately on the server. A partial configuration fails startup, including on loopback; absent configuration preserves the local-only mode.

| Variable | Value |
| --- | --- |
| `MCP_PUBLIC_URL` | Exact canonical HTTPS MCP resource, e.g. `https://garmin-mcp.nevivo.ca/mcp`; path must be `/mcp` |
| `MCP_OAUTH_ISSUER` | Exact HTTPS authorization server issuer identifier |
| `MCP_OAUTH_INTROSPECTION_URL` | HTTPS RFC 7662 endpoint on the same origin as the issuer |
| `MCP_OAUTH_CLIENT_ID` | Private resource-server introspection client ID |
| `MCP_OAUTH_CLIENT_SECRET` | Secret for that introspection client; supplied through host secret management |
| `MCP_OAUTH_OWNER_SUBJECT` | Exact stable `sub` of the only owner permitted to read this installation |

These credentials differ from both the Garmin key and ChatGPT's OAuth client. Introspection uses `client_secret_basic`. The provider must return `active: true`, matching `iss` and owner `sub`, an `aud` string or array containing the exact `MCP_PUBLIC_URL`, `token_type: "Bearer"`, future integer `exp`, and a space-separated `scope` including `garmin:read`. A future `nbf` is rejected. Providers omitting these fields need configuration before they can be used.

Every protected request is introspected; tokens are neither cached nor written to disk. Introspection has a five-second timeout, an eight-request concurrency bound, a 64 KiB response limit, and no retries or redirects. Revoked tokens, wrong owners/audiences/issuers, missing scopes, malformed responses, and provider outages fail closed. Remote authentication never forwards the MCP bearer token to Garmin.

The public discovery URLs are `/.well-known/oauth-protected-resource/mcp` and `/.well-known/oauth-protected-resource`. Unauthenticated `/mcp` requests return a `401` discovery challenge. Query-string authentication is rejected; send tokens only in the Authorization header. Unknown Host and foreign Origin values are rejected; forwarded headers cannot change the canonical URL.

With complete OAuth configuration, the listener may bind to a container interface:

```sh
./bin/garmin-mcp -transport=http -listen=0.0.0.0:8080
```

Terminate public HTTPS at a trusted reverse proxy, preserve the public Host, and restrict the backend HTTP port to that proxy on a private network. Do not expose the plaintext backend port. Keep proxy logs free of Authorization headers and request bodies. This revision prepares authenticated transport but does not deploy it.

The identity provider must supply its own OAuth/OIDC discovery and authorization-code flow with PKCE S256, support the resource indicator, and allow ChatGPT client registration or a predefined client. Follow [OpenAI's authentication requirements](https://developers.openai.com/plugins/build/auth) and the [MCP authorization specification](https://modelcontextprotocol.io/specification/latest/basic/authorization). These provider capabilities and the complete ChatGPT linking flow still require real acceptance testing.

## Docker installation

The root [`compose.yaml`](compose.yaml) prepares a private, single-instance Coolify deployment. The [`Dockerfile`](Dockerfile) builds the existing Garmin executable and a local health probe, then installs the **unmodified official OpenAI tunnel-client-runtime v0.0.23** release, verified against fixed SHA-256 checksums for Linux amd64/arm64. The final image is distroless and runs as UID/GID 65532. No credentials are build arguments or image layers; `.dockerignore` allows only required source files into the build context.

```text
ChatGPT → OpenAI tunnel control plane ← outbound HTTPS from tunnel-client
                                                        │ supervised STDIO
                                                        ▼
                                                   Garmin MCP
                                                        │ outbound HTTPS
                                                        ▼
                                               Garmin Personal API
```

There is no public domain, published port, reverse proxy route, HTTP MCP listener, or external OAuth provider in this deployment. Existing local HTTP and optional OAuth modes remain available separately. The health listener binds only to container loopback; it is not an MCP endpoint. The bridge network permits outbound access; do not set it to `internal: true`, which would prevent required egress. Allow DNS and outbound HTTPS to OpenAI and the selected official Garmin API region.

### Coolify configuration (for the orchestrator)

1. Use a Git-based **Docker Compose** application on branch `develop`, base directory `/`, Compose location `/compose.yaml`. No previous tracked Docker/Coolify manifest existed in this repository; existing Go transports and configuration remain unchanged.
2. In that application's **Environment Variables**, configure the values below as **runtime only**, with build-time availability disabled. Enter secrets directly in the private Coolify interface or an authorized secret manager. Never send them through Telegram, chat, screenshots, logs, or Git. Do not print the resolved Compose configuration with real secrets.

| Coolify runtime variable | Exact value and consumer |
| --- | --- |
| `CONTROL_PLANE_TUNNEL_ID` | Existing OpenAI `tunnel_id`; read by the official tunnel runtime. This is an identifier, not a key. |
| `CONTROL_PLANE_API_KEY` | OpenAI **runtime** API key from the personal organization containing that tunnel, restricted to Tunnels **Read + Use**. This is separate from the tunnel ID and Garmin key; no admin/Manage key is needed. |
| `GARMIN_API_KEY` | Owner's official Garmin **Personal API** key; inherited by the supervised Garmin executable. |
| `GARMIN_REGION` | `global` (default) or `china`, matching the Garmin account. |

3. Leave **Domains** empty and add no port mappings or public proxy labels. The manifest explicitly disables Traefik routing. Inspect Coolify's **Show Deployable Compose** before deployment to ensure it has no generated public route or published port. Keep the executable healthcheck from the manifest rather than configuring an HTTP probe to a public domain.
4. Keep exactly **one** runtime per tunnel ID. Stop the old instance before starting a replacement; disable rolling/overlapping updates and preview instances for this resource. This is required by the official client's STDIO session model.
5. Keep the Compose-managed `garmin-cache` named volume mounted at `/data`. The image seeds owner-only `/data/cache` with UID/GID 65532 and mode 0700. Coolify prefixes the actual volume name with its resource identifier. For an existing volume, verify ownership and private permissions before reuse; do not delete or recreate existing health data. Never use `down -v` to restart.
6. Keep `restart: unless-stopped` and `MCP_STDIO_FAILURE_POLICY=exit`: an unexpected STDIO child exit causes the runtime to exit nonzero, allowing Docker to restart the pair. Ensure Docker is enabled at VPS boot. A manually stopped container stays stopped after reboot until explicitly started. Container health status alone does not trigger a Docker restart.

The root `.env.example` is an alternative local configuration template, with all required values blank. Missing/empty values block Compose validation. For a local manifest check use `docker compose config --quiet` from an already privately configured environment; this validates configuration without displaying secrets or starting containers.

### Validation and restart acceptance

The Compose manifest, missing-variable checks, official runtime checksum, local startup with the existing Garmin STDIO executable, and child-failure exit behavior are validated with synthetic credentials only. `/healthz` is a process health check; it does **not** establish a working OpenAI connection. The probe intentionally prints neither response bodies nor credentials.

On the authorized VPS, after the orchestrator builds and deploys, use Coolify's private terminal or equivalent authorized container execution to run:

```sh
/usr/local/bin/tunnel-healthcheck
/usr/local/bin/tunnel-healthcheck -ready
```

The second command checks local `/readyz`; neither probe proves control-plane connectivity. In the synthetic offline test, `/readyz` returned 200 despite an unreachable control plane. A successful read-only MCP call through the already selected ChatGPT tunnel is required to establish integration readiness. During an approved maintenance window, restart the container, then reboot the VPS, and repeat readiness and the MCP call after each. Verify the same volume remains attached and only one runtime is running. Never include tool results containing real health data in public logs or validation reports.

**Pending:** image build/container smoke test and actual reboot/reconnection acceptance require Docker daemon/VPS access. This preparation does not claim the client is installed on the VPS or that an authenticated OpenAI/Garmin request has succeeded.

## Connecting ChatGPT

The owner has already confirmed that the Secure MCP Tunnel exists in the personal OpenAI organization and is selectable in ChatGPT. Do not repeat that availability check. Configure its existing `tunnel_id` and the two private keys in Coolify as above, then use that tunnel connection after runtime readiness and private integration testing. No public MCP URL or external OAuth setup is required for this STDIO deployment.

The tunnel uses outbound HTTPS and forwards selected MCP results through OpenAI. Garmin credentials stay on the host and are used only by the Garmin client; a Garmin Personal API key is never a ChatGPT connection credential. Restrict tunnel access to the owner in OpenAI. Real authenticated Garmin reads and ChatGPT end-to-end acceptance remain untested.

References: [official tunnel end-user guide](https://github.com/openai/tunnel-client/blob/v0.0.23/docs/end-user-guide.md), [pinned release and checksums](https://github.com/openai/tunnel-client/releases/tag/v0.0.23), [STDIO deployment and failure policy](https://github.com/openai/tunnel-client/blob/v0.0.23/docs/configuration.md#stdio-deployment-limits), [Coolify Compose configuration](https://coolify.io/docs/applications/builds/docker-compose).

## Limitations

- **Incomplete product:** refresh of other archive types, analyses, container/VPS acceptance, and ChatGPT integration remain to be completed.
- **Local validation only:** no authenticated Garmin test, China-region acceptance test, MCP Inspector session, or real ChatGPT acceptance test has been completed.
- **API-dependent coverage:** Garmin may omit measurements or attributes shown in its app. Device support, available history, and API responses can vary. A complete history is not guaranteed.
- **Rate limits:** Garmin does not publish a fixed numeric quota in its FAQ. Local pacing and retries cannot guarantee uninterrupted access.
- **Bounded reads:** dates use `YYYY-MM-DD`; the MCP sleep range accepts at most 31 inclusive dates per call; the local sleep importer traverses up to 3,660 dates in 31-date windows. The original activity importer accepts at most 366 inclusive dates; the multi-window importer traverses up to 3,660 dates in windows of 366 dates.
- **Personal scope:** this project targets one owner's self-hosted installation, not a shared service for multiple Garmin users.
- **Health context:** wearable measurements and future AI-generated interpretations are informational, not medical diagnosis or treatment advice.

## Security

The current client restricts upstream hosts, refuses redirects, limits response sizes, bounds request time and retries, and returns sanitized errors without upstream bodies, URLs, or credentials. Ordinary Go debug formatting redacts client and configuration credentials. These controls reduce accidental disclosure; they do not make arbitrary logging or an exposed host safe.

- Keep Garmin keys and bearer tokens out of logs, Git, tool arguments, model responses, and screenshots. If a key is exposed, revoke it in Garmin Connect and create a replacement.
- `.env`, `.env.*` (except `.env.example`), `cache/`, `data/`, and `secrets/` are ignored by Git. Ignore rules do not protect files placed elsewhere or data already tracked.
- Keep your host, backups, and eventual storage volumes private. Restrict permissions and use encryption where appropriate.
- The private tunnel deployment relies on OpenAI tunnel access restricted to the owner and uses STDIO without an external OAuth provider. The separate public HTTP OAuth mode requires complete configuration and a trusted identity provider. Validate real owner access before release.
- For a security report, use a private reporting channel provided by the repository host when available. Avoid public issues containing credentials, health records, or sensitive exploit details.

## Privacy

**Self-hosting gives you control over the server; it does not make third-party processing local.** The Garmin client sends requests directly to Garmin and contains no project telemetry or analytics. When OAuth is enabled, the server also sends incoming MCP access tokens to the configured identity provider for validation; no Garmin keys or health measurements are sent to that provider. Health data is persisted to the optional JSON cache only when `CacheDir` is configured. Keys and tokens remain in process memory, and the current models exclude GPS coordinates, profile identifiers, free text, and unknown response fields.

When the ChatGPT integration is implemented and used, selected tool results will leave your host and be processed by OpenAI. Your deployment, reverse proxy, backups, and AI provider may each have their own logging and retention behavior. Review those settings and policies before sharing health data; this project does not promise zero retention or exclusion from model training.

Only share measurements needed for your request. Do not add real account exports, health records, routes, or private deployment details to this repository. The tests contain synthetic examples only. See [persistent JSON cache](#persistent-json-cache) for freshness, retention, and deletion behavior.

## License

Released under the [MIT License](LICENSE). You may use, modify, and redistribute the software subject to its license terms. It is provided without warranty. Garmin services, access rights, and trademarks remain subject to their own terms.
