# Garmin MCP

**Your Garmin data, a self-hosted bridge, and a path to personal insights in ChatGPT.**

Garmin MCP is an independent, MIT-licensed project building a read-only [Model Context Protocol (MCP)](https://modelcontextprotocol.io/) server for the **official Garmin Connect Personal API**. Its goal is to help you explore your own health, sleep, recovery, and training data through ChatGPT while keeping Garmin credentials on your own server.

**Early development:** the internal Go client is implemented and tested against local HTTP fixtures. There is no runnable MCP server, Docker image, or ChatGPT connection yet. This repository is currently suitable for development and review; it is not ready for personal health data or production use.

This project is **not affiliated with, endorsed by, or sponsored by Garmin**. Garmin and related product names belong to their respective owners.

[Features](#features) · [Architecture](#architecture) · [Garmin setup](#garmin-api-configuration) · [Docker](#docker-installation) · [ChatGPT](#connecting-chatgpt) · [Privacy](#privacy) · [License](#license)

## Features

### Available in the Go client

- **Daily health summaries:** selected measurements for steps, calories, heart rate, stress, Body Battery, SpO2, and intensity minutes, when supplied by Garmin.
- **Sleep measurements:** daily sleep and sleep summary ranges of up to 31 inclusive calendar dates, including sleep stages and selected overnight measurements.
- **Automatic token management:** API key exchange, an in-memory bearer token cache, proactive renewal, and one renewal after a rejected token.
- **Bounded upstream requests:** serialized access, timeouts, cancellation, limited retries, and respect for upstream `Retry-After` cooldowns across operations.
- **Minimal data models:** explicit measurement allowlists discard GPS fields, profile identifiers, free text, and unknown fields. Missing measurements remain distinct from measured zero values.
- **Restricted network destinations:** official global and China Personal API hosts only; redirects are refused.

### Planned

| Area | Intended capability |
| --- | --- |
| Data coverage | Dedicated HRV, heart rate, SpO2, Body Battery, weight, VO2 max, and activity endpoints |
| Synchronization | Persistent JSON cache, batched requests, paginated activities, and resumable historical imports |
| Insights | Daily, weekly, monthly, and yearly comparisons through read-only MCP tools |
| MCP transport | STDIO and Streamable HTTP using the official Go MCP SDK |
| Remote access | Authentication compatible with ChatGPT, separate from Garmin credentials |
| Self-hosting | Distroless Docker image, Coolify guidance, and an installation guide |

These are roadmap items, not features available in this revision. No writes to Garmin data, GPS route storage, Garmin account passwords, scraping, or unofficial endpoints are in scope.

## Architecture

The implemented foundation is deliberately small:

```text
Internal Go client
  ├── explicit health and sleep measurement models
  ├── in-memory credentials and token renewal
  └── serialized HTTPS requests → official Garmin Personal API
```

The target architecture adds the MCP and storage layers:

```text
ChatGPT / MCP client
        │
        ▼
Authenticated MCP server [planned]
        │
        ▼
Read-only tools + comparisons [planned]
        │
        ▼
Synchronization + local JSON cache [planned]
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

No key is needed to run the current tests. There is no runtime configuration loader, `.env.example`, or deployment secret interface yet; creating an environment variable will not start or configure a server in this revision.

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

The client exchanges the key for a plain-text bearer token and keeps it in memory. It renews the token automatically; you remain responsible for replacing expired or revoked API keys. The one-second interval is a project default, not a Garmin quota guarantee.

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

## Docker installation

**Not available in this revision.** The repository does not yet contain a Dockerfile, Compose configuration, published container image, or executable server. There is currently no supported `docker run` or `docker compose up` installation path.

The planned distribution is a distroless Go container with a persistent JSON data volume, privately supplied Garmin credentials, and an authenticated MCP endpoint behind HTTPS. Docker and optional Coolify instructions will be added alongside the working deployment artifacts and their validation. Until then, use the local development checks above to evaluate the implemented client.

## Connecting ChatGPT

**Not available in this revision.** There is no MCP endpoint or tool list to add to ChatGPT, and no end-to-end connection has been tested.

The intended connection uses Streamable HTTP over HTTPS, with access restricted to the installation owner. Garmin authentication and MCP authentication are separate: a Garmin Personal API key is not a ChatGPT login credential and must never be entered into a conversation or an MCP connection URL.

Once the authenticated server exists, the connection guide will cover endpoint verification with MCP Inspector, adding the server in ChatGPT, authorization, and a real conversation test. Custom server access depends on account and workspace policies. Consult [OpenAI's current connection documentation](https://developers.openai.com/plugins/deploy/connect-chatgpt) for platform requirements; it is not an installation guide for this unfinished server.

## Limitations

- **Incomplete product:** persistent storage, historical import, analyses, MCP transports, remote authentication, Docker packaging, and ChatGPT integration remain to be built.
- **Local validation only:** no authenticated Garmin test, China-region acceptance test, MCP Inspector session, or real ChatGPT acceptance test has been completed.
- **API-dependent coverage:** Garmin may omit measurements or attributes shown in its app. Device support, available history, and API responses can vary. A complete history is not guaranteed.
- **Rate limits:** Garmin does not publish a fixed numeric quota in its FAQ. Local pacing and retries cannot guarantee uninterrupted access.
- **Bounded reads:** dates use `YYYY-MM-DD`; the implemented sleep range accepts at most 31 inclusive dates per call. Larger imports are not implemented.
- **Personal scope:** this project targets one owner's self-hosted installation, not a shared service for multiple Garmin users.
- **Health context:** wearable measurements and future AI-generated interpretations are informational, not medical diagnosis or treatment advice.

## Security

The current client restricts upstream hosts, refuses redirects, limits response sizes, bounds request time and retries, and returns sanitized errors without upstream bodies, URLs, or credentials. Ordinary Go debug formatting redacts client and configuration credentials. These controls reduce accidental disclosure; they do not make arbitrary logging or an exposed host safe.

- Keep Garmin keys and bearer tokens out of logs, Git, tool arguments, model responses, and screenshots. If a key is exposed, revoke it in Garmin Connect and create a replacement.
- `.env`, `.env.*` (except `.env.example`), `cache/`, `data/`, and `secrets/` are ignored by Git. Ignore rules do not protect files placed elsewhere or data already tracked.
- Keep your host, backups, and eventual storage volumes private. Restrict permissions and use encryption where appropriate.
- Remote authentication has not been implemented. Do not expose a development service containing health data to the internet. Owner authorization and HTTPS must be validated before a remote release.
- For a security report, use a private reporting channel provided by the repository host when available. Avoid public issues containing credentials, health records, or sensitive exploit details.

## Privacy

**Self-hosting gives you control over the server; it does not make third-party processing local.** The current client sends requests directly to Garmin and contains no project telemetry or analytics. It does not persist health data or credentials to disk. Keys and tokens remain in process memory, and the current models exclude GPS coordinates, profile identifiers, free text, and unknown response fields.

When the ChatGPT integration is implemented and used, selected tool results will leave your host and be processed by OpenAI. Your deployment, reverse proxy, backups, and AI provider may each have their own logging and retention behavior. Review those settings and policies before sharing health data; this project does not promise zero retention or exclusion from model training.

Only share measurements needed for your request. Do not add real account exports, health records, routes, or private deployment details to this repository. The tests contain synthetic examples only. Persistent cache retention and deletion controls will be documented when storage is implemented.

## License

Released under the [MIT License](LICENSE). You may use, modify, and redistribute the software subject to its license terms. It is provided without warranty. Garmin services, access rights, and trademarks remain subject to their own terms.
