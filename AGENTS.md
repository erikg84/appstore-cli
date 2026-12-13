# AGENTS.md — appstore-cli (repo root)

High-signal orientation for agents. The repo root has no code — everything lives under `Documents/`.

## Where the real code is

| Subproject | Code path | Docs to read first |
|---|---|---|
| **appctl** (Go CLI + server) | `Documents/appstore-cli/` | `Documents/appstore-cli/AGENTS.md`, then `Documents/appstore-cli/README.md` |
| **browser-cli** (TypeScript) | `Documents/browser-cli/` | `Documents/browser-cli/AGENTS.md`, then `Documents/browser-cli/README.md` |

Do not duplicate or contradict the nested docs; update them in place.

## appctl essentials

- Go workspace: `Documents/appstore-cli/go.work` ties together three modules — `core`, `cli`, `server` (all `github.com/dallaslabs/appctl/...`, Go 1.26.3). There is **no Makefile**; build with raw `go` from `Documents/appstore-cli/`:

  ```bash
  go build -C cli    -o appctl        .
  go build -C server -o appctl-server .
  ```

- Module rules (from the nested AGENTS.md):
  - `core/store/models.go` holds canonical domain models — add fields there first.
  - Never import `cli` or `server` from `core`.
  - New app = one entry in `core/config/config.go` `Apps` map.
  - New API domain = model → client → CLI cmd → REST handler/route → GraphQL schema + resolver.
- API gotchas live in the nested AGENTS.md (Play `Monetization.*` endpoints, ASC gzip-TSV sales reports, analytics request flows). Read it before touching API code.
- Never hardcode secrets; credentials load from env vars with defaults in `core/config/config.go`.

## browser-cli essentials

- Node/TypeScript project (`package.json` name `browser-cli`). Build/validation (no Makefile):

  ```bash
  npm run typecheck
  npm run build
  npm test
  node dist/index.js --help
  ```

- Hard rules (from the nested AGENTS.md): default execution stays headless; only `login` may open a visible window; no silent mock fallbacks; agent-facing commands return structured output (`ok`, `data`, `meta`, `warnings`, `errors`).
- If you add or materially change a command, update `Documents/browser-cli/README.md` and the help text in `src/index.ts`.

## Git

- Remote: `git@github.com:erikg84/appstore-cli.git`, default branch `main`.
- Pre-built binaries (`Documents/appstore-cli/appctl`, `appctl-server`) are checked in; don't treat them as source.