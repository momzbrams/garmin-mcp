# Garmin MCP

A self-hosted, read-only MCP server project for personal health, sleep, recovery,
and training insights from the **official Garmin Connect Personal API**.

**Development status:** the first Go client milestone is implemented and tested
against local HTTP fixtures. The MCP server, persistent cache, full metric
coverage, Docker/Coolify setup, and ChatGPT connection are upcoming milestones.
There is no runnable MCP server or production deployment yet.

## Requirements and local checks

Use Go 1.27 or newer. The client currently depends only on the Go standard
library; no Node.js or Python runtime, database, or Garmin account is needed to
run the tests.

```sh
go test ./...
go test -race ./...
go vet ./...
```

Tests use synthetic credentials and data with local `httptest` servers. They do
not read secrets from the environment or contact Garmin. This does not replace
authenticated Garmin testing or a real ChatGPT acceptance test.

## Implemented client foundation

The internal Go client supports:

- The official global and China Personal API hosts, with no configurable
  arbitrary upstream URL or redirect following.
- API key exchange for a plain-text bearer token, an in-memory token cache,
  proactive renewal, and one renewal after a rejected bearer token.
- Daily health summaries, daily sleep, and sleep summary ranges containing at
  most 31 inclusive calendar dates.
- Serialized requests, a default one-second interval including authentication,
  finite operation/request timeouts, cancellation, bounded retries, and
  `Retry-After` in seconds or HTTP-date format.
- Preservation of the upstream cooldown across operations, including when the
  requested delay exceeds the retry budget. Garmin does not publish a numeric
  quota; the local interval is a conservative project default.
- Explicit typed measurement allowlists that discard GPS fields, profile
  identifiers, free text, and unknown fields. Missing measurements remain
  distinct from measured zero values.
- Size limits and sanitized errors that omit response bodies, URLs, and
  credentials. Credentials stay in memory and are redacted in ordinary Go debug
  formatting.

The client is internal infrastructure for the upcoming server, not a CLI or a
public library API. Persistent JSON caching, batched synchronization and the
remaining metric endpoints will be added in subsequent milestones.

## Garmin access and privacy

Use a Personal API key created in Garmin Connect Web. No Garmin account password,
scraping, or private Garmin endpoint is used. The official API is intended for
personal, non-commercial access to the owner's own data; each self-hosted
installation will use its owner's credentials. See the
[official Garmin FAQ](https://developer.garmin.com/gc-developer-program/personal/personal-faq/)
and [research notes](RESEARCH.md).

No key is required at this stage. When live validation becomes necessary,
configure the key privately on the host using the documented secret mechanism
provided in that milestone. Never paste it into Telegram, a chat, an issue, or a
tracked file. The planned remote MCP authentication is separate from Garmin
authentication and must be validated with ChatGPT before release.

Local `.env` files, `cache/`, `data/`, and `secrets/` are ignored by Git. Do not
place real health data or credentials elsewhere in the repository.

## Deployment and project continuity

Target deployment: a distroless Docker image behind HTTPS at
`garmin-mcp.nevivo.ca`, managed with Coolify, with installation instructions for
other self-hosters. Docker, Garmin configuration and ChatGPT connection guides
will accompany the corresponding working features.

[PROJECT-BRIEF.md](PROJECT-BRIEF.md) records the scope and constraints.
[PROGRESS.md](PROGRESS.md) records completed milestones and the next step.
Commits, pushes, and deployments are performed by the orchestrator. Production
deployment requires explicit approval.

## License

[MIT](LICENSE). This project is not affiliated with or endorsed by Garmin.
