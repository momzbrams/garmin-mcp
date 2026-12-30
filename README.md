# Garmin MCP

**Explore your Garmin health, sleep, recovery and training data in ChatGPT.**

Garmin MCP is an independent, MIT-licensed, read-only [Model Context Protocol](https://modelcontextprotocol.io/) server for the official Garmin Connect Personal API. Self-host the Go server, keep Garmin credentials on your host, and connect ChatGPT through an outbound Secure MCP Tunnel. No Garmin password, scraping, Node.js server, Python server or database service is required.

**Stable deployment:** `v0.1.0-stable` is deployed on Coolify with a confirmed working ChatGPT connection. The `develop` branch contains the 28 tools documented here, validated locally with synthetic data. That validation does not mean every newer tool has been exercised against a live Garmin account or deployed to the stable installation.

This project is not affiliated with, endorsed by, or sponsored by Garmin. Garmin and related product names belong to their respective owners.

[Features](#features) · [Docker installation](#docker-installation) · [Connect ChatGPT](#connect-chatgpt) · [MCP tools](#mcp-tools) · [Historical data](#historical-data) · [Limitations](#limitations) · [Privacy](#privacy-and-security)

## Features

- **Health and recovery:** steps, calories, sleep stages and overnight measurements, HRV, Body Battery, stress, heart rate, SpO2, weight/body composition and VO2 max, when supplied by Garmin.
- **Training:** filtered activity search, activity details and splits, activity types, and structured workouts performed during an activity.
- **Analyses and comparisons:** daily, weekly, monthly and yearly steps/calories; explicit periods for sleep, grouped health metrics and sport volume. Reports include measurement coverage and preserve missing values separately from measured zero.
- **Historical continuity:** resumable imports, targeted incremental refreshes, private persistent JSON storage and archive-aware analyses. No automatic full-history import is triggered by an MCP call.
- **Resilient reads:** in-memory token renewal, paced and serialized upstream requests, bounded timeouts/retries, and shared upstream cooldowns after HTTP 429.
- **Self-hosting:** official Go MCP SDK, STDIO and stateless Streamable HTTP, a distroless nonroot container, and a private tunnel with no published port. A separate OAuth-protected HTTP mode is also available.
- **Data minimization:** measurement allowlists exclude GPS coordinates, routes, profile data and free text from MCP results and cache records. Low-level activity tools retain IDs and local activity times needed for subsequent reads; sport analysis reports omit them.

## Architecture

```text
ChatGPT → OpenAI tunnel control plane ← outbound HTTPS from your container
                                                        │
                                             official tunnel-client runtime
                                                        │ supervised STDIO
                                                   Garmin MCP
                                                        │ outbound HTTPS
                                               Garmin Personal API
                                                        │
                                             private local JSON cache
```

The supplied Compose service runs the official tunnel runtime **v0.0.23**, supervising the Garmin executable over STDIO. Garmin credentials are used by the Garmin client; selected tool results travel through OpenAI. The container has a read-only root filesystem, drops Linux capabilities, runs as UID/GID `65532:65532`, and stores cache data in a named volume. The image supports Linux `amd64` and `arm64`; runtime downloads are checksum-verified during the build.

## Garmin API configuration

Obtain a Personal API key through Garmin Connect Web using the [official Garmin instructions](https://developer.garmin.com/gc-developer-program/personal/personal-faq/). Save it privately when displayed and replace it before expiry. The Personal API is intended for access to your own data, rather than a commercial service for multiple users. The repository's MIT license does not extend Garmin service rights.

The executable reads these variables from its environment:

| Variable | Purpose | Default |
| --- | --- | --- |
| `GARMIN_API_KEY` | Required Garmin Personal API key | None |
| `GARMIN_REGION` | `global` or `china`, matching your Garmin account | `global` |
| `GARMIN_CACHE_DIR` | Private persistent cache directory; required for imports and refreshes | Persistence disabled outside Compose |

The global API host is `personal.connectapi.garmin.com`; China uses `personal.connectapi.garmin.cn`. Other upstream hosts and redirects are rejected. API bearer tokens are renewed automatically in memory; expired or revoked API keys still require replacement by the owner.

## Docker installation

These instructions create a **new self-hosted installation** from `develop`. Keep an existing stable deployment separate; do not replace it as part of trying development features.

### 1. Prepare the host and tunnel

Use a Linux host with Docker Engine, the Docker Compose plugin and outbound DNS/HTTPS access to OpenAI and your Garmin API region. A local Go toolchain is unnecessary for the Docker build.

In OpenAI Platform, use an existing tunnel or create one through [Tunnels management](https://platform.openai.com/settings/organization/tunnels), scoped to the organization/workspace used with ChatGPT. The runtime and ChatGPT must reference the same tunnel ID. Supply an OpenAI **runtime** API key restricted to Tunnels **Read + Use**; an admin key is unnecessary for the running service. Availability and permissions depend on your OpenAI account. See the [official tunnel guide](https://github.com/openai/tunnel-client/blob/v0.0.23/docs/end-user-guide.md).

### 2. Configure private runtime values

```sh
git clone --branch develop https://github.com/momzbrams/garmin-mcp.git
cd garmin-mcp
umask 077
cp .env.example .env
chmod 600 .env
```

Open `.env` in a private local editor and fill in the blank values. Do not put secrets in command arguments, chat, screenshots or tracked files.

| Compose variable | Required value |
| --- | --- |
| `CONTROL_PLANE_TUNNEL_ID` | Your OpenAI tunnel ID, not an API key |
| `CONTROL_PLANE_API_KEY` | Runtime key from the OpenAI organization containing the tunnel, with Tunnels Read + Use |
| `GARMIN_API_KEY` | Your Garmin Personal API key, separate from the OpenAI key |
| `GARMIN_REGION` | `global` or `china` |

Compose supplies `GARMIN_CACHE_DIR=/data/cache`, `MCP_COMMAND=/usr/local/bin/garmin-mcp`, `MCP_STDIO_FAILURE_POLICY=exit`, `MCP_OAUTH_DISCOVERY=disabled` and `HEALTH_LISTEN_ADDR=127.0.0.1:8080`. Leave these settings as supplied for the private STDIO tunnel. The binary itself does not load `.env`; Docker Compose loads it for this installation.

### 3. Validate, build and start

```sh
docker compose config --quiet
docker compose build
docker compose up -d
docker compose ps
docker compose exec garmin-tunnel /usr/local/bin/tunnel-healthcheck
docker compose exec garmin-tunnel /usr/local/bin/tunnel-healthcheck -ready
```

`config --quiet` validates without printing resolved secrets. The probes check local `/healthz` and `/readyz`; they do not prove an authenticated OpenAI or Garmin connection. An actual tool call from ChatGPT is the integration check.

Keep **one active runtime per tunnel ID**, including during updates. Overlapping STDIO runtimes can break session routing. No domain, published port, public reverse proxy or external OAuth provider is needed for this Compose setup. Keep the bridge network's outbound connectivity enabled. The loopback health listener is not an MCP endpoint.

### 4. Keep data across restarts

```sh
docker compose restart garmin-tunnel
```

The `garmin-cache` named volume persists `/data`. Its cache directory must remain private and writable by UID/GID `65532:65532`. Preserve it during updates and back it up privately. Avoid `docker compose down -v`, which deletes the volume. `restart: unless-stopped` restarts a failed runtime; a manually stopped container remains stopped. Docker must start at host boot. Health status alone does not restart an unhealthy process.

### Coolify

For a new Coolify installation, use a Git-based [Docker Compose application](https://coolify.io/docs/applications/builds/docker-compose) with base directory `/` and Compose file `/compose.yaml`. Configure the four variables above as private **runtime-only** values, with build-time exposure disabled. Keep Domains empty, retain the executable healthcheck and named volume, and inspect the generated deployment configuration for unwanted public routes or port mappings. Disable overlapping/rolling updates and preview instances for the same tunnel ID. Preserve the current stable application's tag, configuration and volume when preparing a separate development installation.

## Connect ChatGPT

1. Keep your Compose service running and check its local readiness.
2. Open ChatGPT's connector/app settings. Choose **Connection: Tunnel**, then select the tunnel or enter the same tunnel ID configured on your host. Product labels may change; use the [pinned end-user guide](https://github.com/openai/tunnel-client/blob/v0.0.23/docs/end-user-guide.md#connect-chatgpt) for the documented flow.
3. Allow access only to the intended owner. If the tunnel is missing, check its organization/workspace scope and the operator's Tunnels Read + Use permissions.
4. Enable the connection in a conversation and request a read-only result for a date you know contains Garmin data. For example: “Show my steps and calories for December 1, 2024.” Check that ChatGPT actually invokes the tool and receives a result.

Use a short date range first. Keep results private; health data is not suitable for public debugging logs. A Garmin key is never a ChatGPT connection credential. This tunnel flow has been confirmed for the stable deployment; broad live Garmin endpoint coverage and reboot/reconnection acceptance remain unmeasured.

## MCP tools

All **28 tools** are read-only and return structured JSON with a text representation. Dates use `YYYY-MM-DD` and Garmin's calendar dates, without timezone conversion. Invalid arguments are rejected before data reads. Measurements are reported descriptively, without diagnosis or inferred missing values.

### Direct reads — 14 tools

| Tool | Arguments and local bounds |
| --- | --- |
| `get_daily_summary` | `date`; steps, goals, calories and selected wellness measurements |
| `get_daily_sleep` | `date`; sleep stages and selected overnight measurements |
| `get_daily_hrv` | `date`; numerical nightly summary and baseline |
| `get_daily_heart_rate` | `date`; min/max/resting rate and configured thresholds |
| `get_daily_spo2` | `date`; six optional saturation summary measurements |
| `get_sleep_summaries` | `start_date`, `end_date`; 1–31 inclusive dates |
| `get_body_battery_reports` | `start_date`, `end_date`; 1–31 dates; daily charged/drained amounts |
| `get_weight_entries` | `start_date`, `end_date`; 1–364 dates; preserves multiple same-day entries |
| `get_vo2_max_summaries` | `start_date`, `end_date`; 1–31 dates; generic, cycling and rowing groups |
| `get_stress_summaries` | `start_date`, `end_date`; 1–28 dates; levels and measured durations |
| `search_activities` | `start_date`, `end_date`; 1–366 dates; `start` default 0, `limit` default 20, allowed 1–99 |
| `get_activity_details` | Positive `activity_id`; selected summary and split measurements |
| `get_activity_types` | No arguments; machine keys and optional parent relationships |
| `get_activity_workouts` | Positive `activity_id`; structured performed workout steps and encoded targets |

Range tools use inclusive bounds. `search_activities` reads one page per call, excludes multisport child activities and supplies `next_start` for nonempty pages. Continue until an empty page, even after a short page; stop if `pagination_limit_reached` is returned. IDs from search can be used for details/workouts. Pagination is not a snapshot, so concurrent Garmin edits can cause omissions or duplicates.

Source units are preserved: sleep/stress/activity duration in seconds, distance in meters, speed in m/s, calories in kcal, weight in kilograms, heart rate in bpm and SpO2 in percent. Body Battery charge/drain uses Garmin's 0–100 scale. HRV/VO2 max fields without declared source units remain unconverted. Workout targets and repeat instructions retain Garmin's encodings; they are not expanded into a training plan.

A successful empty range returns `data: []`. Missing data and failed direct reads produce tool errors; missing fields are not converted to zero. Direct tools consult their exact-request cache, rather than automatically querying import archives.

### Steps and calories — 8 tools

| Analyze | Compare | Calendar selection |
| --- | --- | --- |
| `analyze_daily_activity` | `compare_daily_activity` | One date |
| `analyze_weekly_activity` | `compare_weekly_activity` | Monday–Sunday containing `date` |
| `analyze_monthly_activity` | `compare_monthly_activity` | Full calendar month containing `date` |
| `analyze_yearly_activity` | `compare_yearly_activity` | Full calendar year containing `date` |

Analysis inputs use `date`; comparisons use `date` and `baseline_date`. Daily analysis includes configured step-goal completion and the active-calorie percentage. Longer periods report step and total/active/basal calorie totals, measured-day averages and coverage. Calendar periods include their full bounds, even when some dates have no data.

### Sleep, grouped health and sport — 6 tools

| Analyze | Compare | Measurements |
| --- | --- | --- |
| `analyze_sleep_period` | `compare_sleep_periods` | Sleep/nap/stage durations, awakenings and selected nocturnal measurements |
| `analyze_health_period` | `compare_health_periods` | One health `group`, as listed below |
| `analyze_sport_period` | `compare_sport_periods` | Unique activity counts, active days, duration, distance and kcal, overall and by activity type |

Each period uses explicit `start_date` and `end_date` spanning **1–366 inclusive dates**. Comparisons additionally require `baseline_start_date` and `baseline_end_date`. This supports daily through yearly periods without changing the lower-level endpoint windows. Health tools require one of these exact group names:

| `group` | Datasets |
| --- | --- |
| `recovery` | HRV, Body Battery charge/drain and stress |
| `cardiovascular` | Heart rate and SpO2 |
| `body_composition` | Weight and related body measurements |
| `aerobic_fitness` | Generic, cycling and rowing VO2 max |

Example arguments for `compare_health_periods` (synthetic dates; no credentials):

```json
{
  "group": "recovery",
  "baseline_start_date": "2024-11-01",
  "baseline_end_date": "2024-11-30",
  "start_date": "2024-12-01",
  "end_date": "2024-12-31"
}
```

Reports retain source dates and per-metric measured-day counts; sport metrics use measured-activity coverage. Weight samples are averaged within each measured date before averaging across dates. VO2 max keeps the first observation per date and sport, with reported and precise values separate. Comparisons read overlapping dates once per dataset per call.

Changes are **current minus baseline**, with percentage change relative to the baseline. Missing operands produce `null`; a zero baseline produces a null percentage. Totals include measured observations only, and averages use each metric's own coverage. Unequal periods and missing dates are not normalized or extrapolated. Review coverage before interpreting a comparison.

## Historical data

### Cache and archive behavior

Set `GARMIN_CACHE_DIR` to enable persistent storage; Compose already does this. The cache is scoped by credentials, region and exact request. Fresh entries work after restart without contacting Garmin. Default freshness is 15 minutes for recent requests, 30 days for historical requests, and 5 minutes for missing/empty data. “Recent” means the request ends on or after seven UTC dates before retrieval. Expired ordinary entries are fetched again; stale results are not substituted after a failed request.

Analyses first consult the matching historical archives. Completed refresh catalogs take precedence over committed import coverage; ties within the same kind use checkpoint time and then key. Uncovered dates fall back to the normal cache/API. Partial imports contribute only committed coverage; incomplete refresh catalogs are ignored. Archives are snapshots with **no TTL or freshness guarantee**. They allow offline analysis when the requested datasets and dates are fully covered; other reads can still require Garmin. Activity analyses consume `-import-activity-range` archives and completed activity refresh catalogs; the original single-window `-import-activities` checkpoints and detail/workout archives are not analysis sources.

The cache directory requires mode `0700`, records use `0600`, and writes use atomic replacement. The configured directory cannot be a symlink; use trusted parent directories and a local filesystem supporting atomic rename and synchronization. Storage is plaintext, with no automatic pruning or deletion. Key/region changes do not erase earlier namespaces. To erase it, stop every client using the directory, remove the intended cache and its backups, then recreate it privately. Never delete a production volume as a restart procedure.

### Run bounded, resumable imports

Import/refresh modes are local CLI operations; no MCP tool starts them. Use **one process at a time per cache**, including the MCP server, because separate processes do not coordinate updates. For a Compose installation, stop the service during an authorized maintenance window, run the one-off command with the same volume, then start the service again:

```sh
docker compose stop garmin-tunnel
docker compose run --rm --no-deps --entrypoint /usr/local/bin/garmin-mcp garmin-tunnel \
  -import-daily-summary -start-date=2024-01-01 -end-date=2024-12-31 -max-batches=5
docker compose start garmin-tunnel
```

Repeat the one-off command during maintenance until its JSON output reports `complete: true`. Exit zero means that bounded batch succeeded, even if the full archive is unfinished. Do not run the default tunnel entrypoint for an import. The one-off command does not connect a second tunnel runtime.

Keep the date range unchanged when resuming any import; only the per-run budget may change. Completed imports make no further network requests. All health imports accept `-start-date`, `-end-date` and `-max-batches` (1–20, default 5). Each archive spans at most 3,660 inclusive dates and 4 MiB; these are local storage safeguards, not promises of Garmin history availability.

| Import flag | Corresponding refresh flag | One batch |
| --- | --- | --- |
| `-import-daily-summary` | `-refresh-daily-summary` | One date |
| `-import-sleep` | `-refresh-sleep` | Up to 31 dates |
| `-import-hrv` | `-refresh-hrv` | One date |
| `-import-body-battery` | `-refresh-body-battery` | Up to 31 dates |
| `-import-stress` | `-refresh-stress` | Up to 28 dates |
| `-import-heart-rate` | `-refresh-heart-rate` | One date |
| `-import-spo2` | `-refresh-spo2` | One date |
| `-import-weight` | `-refresh-weight` | Up to 364 dates |
| `-import-vo2-max` | `-refresh-vo2-max` | Up to 31 dates |

For native CLI use, first [build the binary](#local-development-and-transports) and privately configure its Garmin environment. The following activity import traverses windows of up to 366 dates, with the same 3,660-date overall bound:

```sh
./bin/garmin-mcp -import-activity-range \
  -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -max-pages=5
./bin/garmin-mcp -import-activity-details \
  -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -max-items=5
./bin/garmin-mcp -import-activity-workouts \
  -start-date=2024-01-01 -end-date=2024-12-31 -page-size=99 -max-items=5
```

Finish the range import before running details or workouts. Each mode resumes independently using the same source dates/page size. `-max-pages` and `-max-items` allow 1–20, default 5; page size allows 1–99, default 99. Activity summary archives are bounded to 10,000 raw rows and 4 MiB. The original `-import-activities` mode remains available for one range of up to 366 dates, using `-max-pages` and `-page-size`.

### Refresh selected data

A refresh creates a separate rolling catalog from a **completed matching import**. It preserves the original archive. Source dates identify that catalog; refresh bounds select the dates to reread. For example, after completing the daily-summary import above:

```sh
./bin/garmin-mcp -refresh-daily-summary \
  -start-date=2024-01-01 -end-date=2024-12-31 \
  -refresh-start-date=2024-12-25 -refresh-end-date=2025-01-07 \
  -refresh-revision=1 -max-batches=5
```

Repeat identical source/refresh bounds and revision until completion, then increment the revision by **exactly one** for the next refresh. Refreshes use separate per-revision read caches to retrieve corrections. Completed current revisions make no further network requests. Refresh bounds may revisit history or extend beyond the original end, but cannot precede the source start or extend total coverage past 3,660 dates. Per-run budgets match the import table.

`-refresh-activities` uses a completed activity-range import with the same source dates/page size, `-refresh-start-date`, `-refresh-end-date`, `-refresh-revision` and `-max-pages`. Detail/workout refreshes require their own completed matching detail/workout import and use `-refresh-activity-details` or `-refresh-activity-workouts`, the same source dates/page size, an explicit `-activity-ids` comma-separated list, `-refresh-revision` and `-max-items` instead of refresh date bounds. Keep the ID list and order unchanged when resuming.

Missing rows during refresh retain earlier records; the catalogs cannot prove deletions. Checkpoints commit after bounded reads and preserve completed progress on failure. Corrupt checkpoints fail explicitly: restore a trusted backup or use a new private directory. Import/refresh modes are mutually exclusive and cannot be combined with HTTP transport. Use `./bin/garmin-mcp -help` for the complete CLI flag list.

## Local development and transports

The module requires **Go 1.27 or newer** and pins the official MCP Go SDK at **v1.9.1**. Tests use synthetic fixtures and require no account keys.

```sh
go build -o bin/garmin-mcp ./cmd/garmin-mcp
go test ./...
go vet ./...
```

Privately supply the Garmin environment to the launching process. For a local MCP client that launches a subprocess:

```sh
./bin/garmin-mcp -transport=stdio
```

STDIO reserves stdout for protocol messages. For local stateless Streamable HTTP:

```sh
./bin/garmin-mcp -transport=http -listen=127.0.0.1:8080
```

The MCP endpoint is `http://127.0.0.1:8080/mcp`. Without OAuth, the listener must use a literal loopback IP. Foreign Host/Origin requests are rejected. Keep this unauthenticated listener private. SIGINT/SIGTERM stop the server.

### Optional OAuth-protected HTTP

This is a separate deployment path from the supplied STDIO Compose service. It requires a trusted external OAuth authorization server and HTTPS termination; Garmin MCP is a resource server and does not issue tokens or host login/consent screens. Configure **all six** variables privately; partial configuration fails closed:

| Variable | Value |
| --- | --- |
| `MCP_PUBLIC_URL` | Canonical HTTPS resource URL, e.g. `https://mcp.example.com/mcp`; path must be `/mcp` |
| `MCP_OAUTH_ISSUER` | Exact HTTPS authorization server issuer |
| `MCP_OAUTH_INTROSPECTION_URL` | HTTPS RFC 7662 endpoint on the issuer's origin |
| `MCP_OAUTH_CLIENT_ID` | Resource-server introspection client ID |
| `MCP_OAUTH_CLIENT_SECRET` | Private introspection client secret |
| `MCP_OAUTH_OWNER_SUBJECT` | Exact `sub` of the only permitted owner |

These values are separate from both Garmin credentials and ChatGPT's OAuth client. Introspection uses `client_secret_basic` and must return `active: true`, the matching `iss`/owner `sub`, an `aud` string or array containing the exact resource URL, `token_type: "Bearer"`, future integer `exp`, and scope `garmin:read`. A future `nbf` is rejected. Each protected request is introspected; verification failures and provider outages deny access.

With complete configuration, run:

```sh
./bin/garmin-mcp -transport=http -listen=0.0.0.0:8080
```

Restrict the backend port to a trusted HTTPS reverse proxy and preserve the canonical Host. Discovery is served at `/.well-known/oauth-protected-resource/mcp` and `/.well-known/oauth-protected-resource`. Tokens belong only in the Authorization header. The identity provider must provide the authorization flow and client registration needed by ChatGPT; provider-specific end-to-end linking has not been accepted against a live service. The confirmed stable ChatGPT connection uses Secure MCP Tunnel.

## Validation and limitations

### Validation evidence

- **Live acceptance:** the stable `v0.1.0-stable` Coolify deployment connects successfully to ChatGPT.
- **Local QA on develop:** both Go binaries compiled with CGO disabled. MCP Inspector discovered all 28 tools over STDIO and Streamable HTTP and executed a sport analysis against a synthetic archive on both transports.
- **Synthetic regression/security checks:** token renewal and bounded 429 handling, historical import/resume/refresh, archive-backed offline restart, account/region cache isolation, calendar calculations, missing/zero values, OAuth owner/audience/scope/expiry/revocation, Host/Origin restrictions, 64 KiB HTTP request limits and GPS exclusion. The history secret scan reported no findings at the QA checkpoint.
- **Race detector:** local race checks covered all six Go packages without reported data races. The 44 MCP server tests passed in two bounded groups, including HTTP and subprocess STDIO integration.
- **Configuration:** Compose validation passed with placeholders and retained private networking, volume storage and container hardening. A local health/readiness response is not proof of control-plane connectivity.

### Limitations

- **External coverage:** live Garmin endpoint coverage, China-region behavior, actual provider quotas and available history have not been measured comprehensively. Device and API support determine which measurements exist; a complete account history is not guaranteed.
- **Infrastructure checks:** the latest QA environment could not run a Docker image build or container/VPS restart acceptance because the Docker socket was inaccessible and no authorized VPS session was available. The stable connection does not establish those checks for current `develop`.
- **Long analyses:** uncovered daily summaries, HRV, heart rate and SpO2 can require hundreds of sequential reads. Client defaults pace requests at one second, with 15-second request timeouts, 90-second operation timeouts and two additional retry attempts; these are not an end-to-end report deadline or a quota guarantee. Prefer imports or shorter periods when client timeouts apply. Sport analysis permits at most 400 page reads per call; fragmented archive coverage can add window reads and local discovery scans cache files.
- **Snapshots and cache:** archives have no automatic freshness or pruning; refreshes retain missing earlier rows and cannot prove deletions. Exact-request caches do not merge arbitrary overlapping direct reads. Fully covered analyses can work offline, but this is not a general offline mirror of Garmin Connect.
- **Source semantics:** the daily summary uses Garmin's flat endpoint, not the grouped V2 summary. Measurements, workout encodings and units are not inferred. Invalid dates, negative sentinels, nonfinite values and overflow can cause analyses to fail rather than return partial results.
- **Personal scope:** one owner's self-hosted instance and one active STDIO runtime per tunnel. Separate processes must not share a cache concurrently. This is not a multi-user hosted service.
- **Health context:** descriptive wearable statistics and AI interpretations are informational and are not a substitute for professional care.

## Privacy and security

Self-hosting gives you control over the bridge and its storage. It does not keep ChatGPT processing local: requested tool results leave the host and are processed by OpenAI. Review provider retention settings and your host's logging/backups. The project makes no promise of zero retention or exclusion from model training.

The client sends Garmin requests directly to the official API and contains no project telemetry. It uses filtered models, sanitized errors, restricted upstream destinations, bounded responses and private file permissions. Keys and bearer tokens are not written to the measurement cache. Optional HTTP OAuth sends incoming MCP tokens to the configured identity provider for validation, separately from Garmin requests.

Keep `.env`, cache volumes, backups and credentials private. Git ignore rules exclude local environment files and standard data directories, but cannot protect data stored elsewhere or already tracked. The JSON cache is not encrypted; protect the host and backups accordingly. Avoid logging Authorization headers, request/response bodies or real health data. Revoke exposed credentials through the relevant provider. Use a private repository-host reporting channel for sensitive security issues when available.

## License

Released under the [MIT License](LICENSE). Use, modification and redistribution are permitted under its terms, without warranty. Garmin services, data access and trademarks remain subject to their own terms.
