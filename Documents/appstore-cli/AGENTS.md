# AGENTS.md — appstore-cli

Guidance for AI agents (GitHub Copilot, etc.) working in this repository.

---

## Module Map

| Module | Path | Role |
|---|---|---|
| `core` | `github.com/dallaslabs/appctl/core` | Shared API clients, models, config — imported by cli and server |
| `cli` | `github.com/dallaslabs/appctl/cli` | Cobra CLI binary (`appctl`) |
| `server` | `github.com/dallaslabs/appctl/server` | Chi REST + gqlgen GraphQL server (`appctl-server`) |

All three are tied together by `go.work` at the repo root. **Do not import `cli` or `server` from `core`.**

---

## Key Files

| File | Purpose |
|---|---|
| `core/config/config.go` | App registry (aliases → ASC IDs + Play packages) and credential defaults |
| `core/store/models.go` | **Canonical domain models** — add fields here first, then update clients/handlers |
| `core/asc/client.go` | App Store Connect JWT client + core methods |
| `core/asc/iap.go` | ASC in-app purchases |
| `core/asc/subscriptions.go` | ASC subscription groups |
| `core/asc/testflight.go` | TestFlight beta groups + testers |
| `core/asc/reports.go` | ASC sales reports (gzip TSV) |
| `core/asc/users.go` | ASC team users |
| `core/play/client.go` | Play OAuth2 SA client + `ListApps()` via Reporting API |
| `core/play/iap.go` | Play one-time products (`Monetization.Onetimeproducts`) |
| `core/play/subscriptions.go` | Play subscriptions (`Monetization.Subscriptions`) |
| `core/play/reports.go` | GCS pubsite bucket access (earnings, sales, stats CSVs) |
| `core/play/users.go` | Play Console users |
| `core/play/release.go` | Play Edits API releases: upload bundle, promote, rollout (commit only when asked) |
| `core/play/aab.go` | Reads package/versionName/versionCode from an `.aab` base manifest (protobuf) |
| `core/asc/request.go` | Generic JSON:API write helper (`do`) and Apple error parsing |
| `core/asc/builds.go` | Build lookup by version+build number, `WaitForBuild` polling |
| `core/asc/submit.go` | App Store submit flow: read-only `PlanSubmit`, mutating `ExecuteSubmit` |
| `core/apperr/` | Typed errors, exit-code contract, error catalog (`catalog_entries.go`) and `Classify` (raw upstream text to stable code) |
| `core/envelope/envelope.go` | Envelope v2 (the one JSON object printed in `-o json`) |
| `core/journal/` | Append-only publish journal (JSONL, flock, rotation) with `Append`/`Query`/`Export` |
| `core/redact/` | Secret redaction for anything persisted (journal args, notes) |
| `core/telemetry/` | Store-call counter feeding `meta.store_calls` |
| `core/altool/ipainfo.go` | Reads bundle id/version/build from an `.ipa` for the journal |
| `core/altool/altool.go` | `xcrun altool` wrapper for IPA upload/validate (redacted plan, no key output) |
| `server/rest/router.go` | All REST route definitions |
| `server/rest/handlers.go` | REST handler implementations |
| `server/graphql/schema.graphql` | GraphQL schema — source of truth for queryable types |
| `server/graphql/schema.resolvers.go` | GraphQL resolver implementations |
| `cli/cmd/root.go` | Global flags: `--output`, `--server`, `--strict`; central error handling |
| `cli/cmd/execute.go` | The single place that builds the envelope, classifies errors, writes the journal and picks the exit code |
| `cli/cmd/run.go` | Per-run state commands report into (`setMode`, `setApp`, `warn`, `rowOK`/`rowFailed`, `recordUpstream`) |
| `cli/cmd/capabilities_meta.go` | `capSpecs`: per-command facts (mutating, needs --yes, guards, errors). A test fails if a command lacks an entry |
| `cli/cmd/playbooks.go` | Scenario playbooks as data (a test checks every command in them exists) |

---

## Using appctl as an agent

appctl is built to be driven by agents. Always pass `-o json`.

**Contract (envelope v2).** stdout carries exactly one JSON object:
`{schema_version:"2", verdict:"pass|warn|fail", command, mode:"read|dry-run|validate|applied", result, warnings:[{code,message}], error?, meta:{appctl_version,run_id,started_at,duration_ms,host,store_calls}}`.
`result` keeps each command's own shape. `mode` is what the command did, or on failure what it attempted (a failed `upload --yes` is `applied` with verdict `fail`). Any warning makes the verdict `warn`. In table mode the error is printed once on stderr (code, hint, first next action).

**Exit codes.** 0 ok, 1 generic, 2 usage, 3 not found/unknown app, 4 auth/credentials/permission, 5 precondition refused, 6 upstream/transient (retryable), 7 partial success (verdict `warn`, some rows failed, see `warnings`). `error.exit_code` repeats it.

**Reading errors.** On failure read `error.code` (stable, never reused), `error.hint`, then run `error.next_actions[].command` in order. `error.upstream` holds `store`, `http_status`, `api_codes`, `detail` and extracted `fields` (for `PLAY_WRONG_SIGNING_KEY`: `found_sha1`, `expected_sha1`). `retryable: true` means retry with backoff; otherwise fix the cause first. Unknown text: `appctl errors --match "<text>"`. Full catalog: `appctl errors`, one entry: `appctl errors CODE`.

**Discovery.** `appctl capabilities -o json` lists every command (flags with type/default/required, read-only vs mutating, needs `--yes`, guards, exit codes, result schema, related errors) and scenario playbooks (`--playbook release-android`, `release-ios`, `check-live`, `troubleshoot-upload`, `rejected-app`, `wrong-signing-key`, `locked-keychain`, `rollback-halt-rollout`). Alias: `agent-guide`.

**Safety.** Mutating commands only change a store with `--yes`; without it they are dry runs (exit 0). Add `--strict` to make that a refusal (`REFUSED_NEEDS_YES`, exit 5). Never run mutating commands to explore; use `release status`, `published`, `tracks`, `versions`, `diag`.

**Journal.** Every mutating or validating invocation (upload, promote, rollout, submit, versions delete, builds wait; including failures and dry runs) appends one JSON line to `$APPCTL_HOME/journal.jsonl` (default `~/.local/state/appctl/journal.jsonl`, dir 0700, file 0600, flock, rotated at 10 MiB to `.1`..`.5`). It never stores secrets, key contents or full key paths (basenames only; free-text notes are reduced to a length). Query with `appctl journal [--app --since 7d --store --command --outcome --error-code --limit] -o json`; dump with `appctl journal export`. Journal write failures only add a `JOURNAL_UNAVAILABLE` warning.

**Extending.** New command: add a `capSpecs` entry (the completeness test enforces it), report state through the helpers in `run.go`, return typed errors (`apperr.New/Wrap/Usage`). New failure mode: add a code to `core/apperr/codes.go`, an entry to `catalog_entries.go` (order matters: first match wins) and a classifier case in `apperr_test.go`. Never reuse or rename a code.

---

## Credentials & Environment

Never hardcode secrets. Credentials load from env vars with fallback defaults in `config.go`:

| Env var | Default | Description |
|---|---|---|
| `ASC_KEY_FILE` | `~/Downloads/AuthKey_746FSCD2PK.p8` | ASC ES256 primary key (Admin + Finance) |
| `ASC_KEY_ID` | `746FSCD2PK` | ASC primary key ID |
| `ASC_ISSUER_ID` | `e68d90fb-c9b8-41dd-ad08-947afe7459ae` | ASC issuer ID |
| `ASC_ANALYTICS_KEY_FILE` | `~/Downloads/AuthKey_79PWD5WB3S.p8` | ASC analytics-only key for installs/downloads path |
| `ASC_ANALYTICS_KEY_ID` | `79PWD5WB3S` | ASC analytics key ID |
| `ASC_ANALYTICS_ISSUER_ID` | `ASC_ISSUER_ID` | Optional override for analytics issuer |
| `ASC_VENDOR_ID` | `92547182` | ASC vendor number for sales reports |
| `PLAY_KEY_FILE` | `~/Downloads/play-service-account.json` | GCP service account JSON |
| `PLAY_DEVELOPER_ACCOUNT` | *(not set)* | Play developer account ID (for users API) |

> An older key `A5Q22QH9WG` (`~/Downloads/AuthKey_A5Q22QH9WG.p8`) exists but has **no Finance access**. The active key is `746FSCD2PK`.

---

## Adding a New App

Edit `core/config/config.go`, add an entry to the `Apps` map:

```go
"my-app": {
    Name:        "My App",
    ASCAppID:    "1234567890",
    PlayPackage: "com.example.myapp",
},
```

No other files need changing — the alias propagates automatically to CLI and server.

---

## Adding a New API Domain

1. Add model(s) to `core/store/models.go`
2. Add client method(s) to the relevant `core/asc/*.go` or `core/play/*.go`
3. Add CLI command in `cli/cmd/<domain>.go` and register it in `cli/cmd/root.go`
4. Add REST handler in `server/rest/handlers.go`, route in `server/rest/router.go`
5. Add GraphQL type + field to `server/graphql/schema.graphql`, regenerate, implement resolver

---

## Google Play API Notes

- **`androidpublisher` v3 has no list-all-apps endpoint.** Use `core/play/client.go:ListApps()` which calls `playdeveloperreporting/v1beta1/apps:search`.
- **IAP**: Use `Monetization.Onetimeproducts` — the old `Inappproducts` endpoint returns HTTP 403.
- **Subscriptions**: Use `Monetization.Subscriptions`.
- **GCS reports**: Bucket is `pubsite_prod_5992512819868906729`. Files are UTF-16 LE/BE encoded or plain UTF-8 inside ZIPs. `core/play/reports.go` handles decode automatically.
- **Releases** (`core/play/release.go`): every change happens in one edit that is committed only with `--yes`, otherwise validated then deleted. Staged-rollout updates send the track's other releases back unchanged. Bundles over 16 MB use the library's resumable upload.
- **Scopes needed**: `androidpublisher`, `playdeveloperreporting`, `devstorage.read_only` — all requested in `NewClient()`.

---

## App Store Connect API Notes

- Auth: ES256 JWT, 20-minute expiry. Regenerated per request in `core/asc/client.go`.
- Pagination: Use `?limit=200` where possible. `dataItems()` helper in `client.go` handles the `data[]` wrapper.
- Sales reports: require `Accept: application/a-gzip` (NOT `application/json`). Returns gzip-compressed TSV. `core/asc/reports.go` decompresses and parses. Vendor number `92547182` is the default in config — no need to pass `--vendor` from CLI.
- Finance access requires the `746FSCD2PK` key — the older `A5Q22QH9WG` key will 403 on `/v1/salesReports` and `/v1/financeReports`.
- Analytics installs/downloads flow uses app-scoped requests: `GET /v1/apps/{id}/analyticsReportRequests` and `POST /v1/analyticsReportRequests`.
- The global collection endpoint `GET /v1/analyticsReportRequests` is forbidden (`GET_COLLECTION` not allowed).
- **Submitting**: `core/asc/submit.go`. Only `PREPARE_FOR_SUBMISSION` versions are touched; reviewSubmissions (create, add item, `submitted:true`) replace the old appStoreVersionSubmissions. Plan code must stay GET-only.
- iOS analytics requires one-time `ONGOING` request setup per app; until Apple generates instances, installs can return `no analytics instances found`.

---

## Build & Test

```bash
# Build everything
cd ~/Documents/appstore-cli
go build -C cli    -o appctl        .
go build -C server -o appctl-server .

# Install globally
sudo cp appctl appctl-server /usr/local/bin/

# Run server locally
ASC_KEY_FILE=~/Downloads/AuthKey_746FSCD2PK.p8 \
ASC_ANALYTICS_KEY_FILE=~/Downloads/AuthKey_79PWD5WB3S.p8 \
PLAY_KEY_FILE=~/Downloads/play-service-account.json \
./appctl-server --port 8080

# Tests (run in each module: core, cli, server)
(cd core && go vet ./... && go test ./...)
(cd cli && go vet ./... && go test ./...)

# Smoke test
curl http://localhost:8080/health
curl http://localhost:8080/api/v1/apps
appctl apps
appctl reviews venus --store both
appctl reports play files --category earnings
appctl reports sales --date 2025-12
```

---

## GCS Bucket Layout

```
gs://pubsite_prod_5992512819868906729/
├── earnings/          earnings_YYYYMM_*.zip  (per-transaction, UTF-16 CSV in ZIP)
├── sales/             salesreport_YYYYMM.zip (order-level, UTF-16 CSV in ZIP)
├── reviews/           reviews_{package}_{YYYYMM}.csv
├── stats/
│   ├── crashes/       crashes_{package}_{YYYYMM}_{dimension}.csv
│   └── installs/      installs_{package}_{YYYYMM}_{dimension}.csv
└── acquisition/
    ├── buyers_7d/
    └── retained_installers/
```
