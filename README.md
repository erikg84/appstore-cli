# appstore-cli

Repo for Dallas Labs mobile-app store tooling. Despite the name, this repo holds **two independent tools**:

| Tool | Path | Language | What it is |
|---|---|---|---|
| **appctl** | `Documents/appstore-cli/` | Go | Unified CLI + REST/GraphQL server for Apple App Store Connect and Google Play Console |
| **browser-cli** | `Documents/browser-cli/` | TypeScript | Headless persistent browser runtime for agent-driven web research |

The repo root has no build files of its own — all code lives under `Documents/`.

## Layout

```
appstore-cli/
├── Documents/
│   ├── appstore-cli/        # appctl — Go workspace (go.work)
│   │   ├── core/            # shared module: ASC + Play API clients, models, config
│   │   ├── cli/             # Cobra CLI binary (appctl)
│   │   ├── server/          # Chi REST + gqlgen GraphQL server (appctl-server)
│   │   ├── AGENTS.md        # ← read this before working on appctl
│   │   └── README.md        # full CLI/server reference
│   └── browser-cli/         # browser-cli — Node/TypeScript project
│       ├── src/             # CLI, browser runtime, persistence, extraction
│       ├── docs/            # proposal + phased workplan
│       ├── AGENTS.md        # ← read this before working on browser-cli
│       └── README.md        # commands, output contract, storage layout
├── AGENTS.md                # repo-level agent guidance (this repo)
└── CHANGELOG.md
```

## Where to start

- **appctl**: read `Documents/appstore-cli/AGENTS.md` (module map, credentials, API gotchas, build commands) and `Documents/appstore-cli/README.md` (full CLI reference, REST endpoints, GraphQL examples).
- **browser-cli**: read `Documents/browser-cli/AGENTS.md` and `Documents/browser-cli/README.md`.
- **Repo-level agent rules**: `AGENTS.md` at the root.

## Quick build reference

```bash
# appctl (Go 1.26+; workspace defined by Documents/appstore-cli/go.work)
cd Documents/appstore-cli
go build -C cli    -o appctl        .
go build -C server -o appctl-server .

# browser-cli (Node)
cd Documents/browser-cli
npm install
npx playwright install chromium
npm run build
```