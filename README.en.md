# Chiron Desktop

<p align="center"><img src="assets/appicon/appicon-256.png" alt="Chiron app icon" width="128" height="128"></p>

[![CI](https://github.com/JulyZ0/chiron-desktop/actions/workflows/ci.yml/badge.svg)](https://github.com/JulyZ0/chiron-desktop/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JulyZ0/chiron-desktop?style=flat-square)](https://github.com/JulyZ0/chiron-desktop/releases)
[![Downloads](https://img.shields.io/github/downloads/JulyZ0/chiron-desktop/total?style=flat-square)](https://github.com/JulyZ0/chiron-desktop/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26.12-00ADD8.svg)](go.mod)
[![Wails](https://img.shields.io/badge/Wails-v3-DF0000.svg)](https://wails.io)

**Let an AI agent work on your machine — with your approval on every step.**

A local-first AI agent workspace for Windows: sandboxed execution, approval gates, checkpoints, and data that never leaves your machine. One pure-Go process; the installer bundles PostgreSQL and Redis, so there is no Python, Node, or database to set up.

[中文](README.md) · [English](README.en.md)

<!-- Record demo.gif before the public launch; shot list in .github/demo-shotlist.md. -->
<p align="center"><img src="docs/assets/demo.gif" alt="Chiron desktop demo: the agent plans a task, a risky action asks for approval, it runs inside the sandbox, and the result is written with a checkpoint" width="880"></p>

## What it solves

- **The agent can actually drive your PC** (read files, run commands, edit code) while running under reduced privileges and protected-path rules, so it cannot touch system directories.
- **Risky actions require approval first.** The dialog shows the full command and its blast radius; you allow once or deny, and everything is audited.
- **Data stays local.** PostgreSQL and Redis run on your machine; no account, no cloud. Provider keys live in your own database.
- **One pure-Go process.** Sandbox, gateway, agent loop, and schema bootstrap all ship in a single exe with a Wails v3 shell.

## Quick start

### Installer (recommended)

1. Download `Chiron-Desktop-Setup-<version>.exe` from [Releases](https://github.com/JulyZ0/chiron-desktop/releases);
2. Walk through the wizard (PostgreSQL / Redis are bundled);
3. Add any OpenAI-compatible API key under **Admin → Providers**, then start chatting.

The UI ships in **简体中文 / English / العربية**.

### Build from source

Requires **Go 1.26.12** (see `go.mod`), **Node 26**, **pnpm 12**, and `wails3`:

```powershell
cd frontend-vue
pnpm install --frozen-lockfile
pnpm run build
cd ..

# wails3 embeds go-task, so no separate task install is needed
wails3 task build:release
```

Packaging the installer needs the Windows PostgreSQL/Redis binaries (not in the repo); `-GoOnly` only affects the packaging self-check:

```powershell
$env:CHIRON_PG_PACK_DIR = '<pginstall dir>'
powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
```

## Verify

```powershell
go build ./... ; go vet ./...
go test ./internal/... ./cmd/... -count=1
go run ./cmd/chiron-check gofmt          # compares via git blobs, so CRLF is not a false alarm
go run ./cmd/chiron-check encoding
go run ./cmd/chiron-check doclinks
```

> Do not use `gofmt -l internal cmd`: the Windows worktree is CRLF and every file would be reported.

## Features

Pure-Go runtime, local-first storage (PostgreSQL for data, Redis for queues and events), a Go agent loop (registry, approvals, compaction, checkpoints, goal continuation, sub-agents), a security boundary (SSRF guards, sandbox allowlists, approvals, protected paths, loopback-only Postgres), observability (`/metrics`, `/v1/admin/metrics/catalogue`), an NSIS installer that bundles PostgreSQL/Redis, and a custom-painted Wails v3 shell (`CHIRON_NATIVE_TITLEBAR=1` falls back to the system title bar). See [docs/architecture.md](docs/architecture.md).

## Switches

| Variable | Effect |
|---|---|
| `CHIRON_ALLOW_NO_ENGINE=1` | Start without an engine (pure-Go mode); engine paths return `503 engine_not_configured` |
| `CHIRON_GO_AGENT_LOOP=1/0` | Override the agent loop switch (on by default) |
| `CHIRON_NATIVE_TITLEBAR=1` | Fall back to the system title bar (escape hatch for the custom window) |
| `CHIRON_SQL_BOOTSTRAP=0` | Disable Go-side automatic schema bootstrap (on by default) |
| `CHIRON_ALLOW_PY_LAUNCHER=0` | Forbid falling back to the Python launcher (allowed by default, with a WARN) |
| `CHIRON_ALLOW_SCHEMA_DRIFT` | Diagnostics: start even when the schema does not match |

## Known limits of bundled Scoop apps

Scoop lives in `<dataDir>\scoop` (read-only share at runtime, packages isolated per workspace):

1. App install scripts (`installer.script`) run as the current user, are restricted to pinned commits of allowlisted buckets, and require manifest preview, confirmation, and audit. The execution tier is reported truthfully: `low_il (isolated)` when available, otherwise a downgrade reason (the `execution` field of `/v1/system/scoop/status` and the admin status bar). Obtaining `low_il` requires `SeIncreaseQuotaPrivilege` (start as administrator) and a writable Scoop directory.
2. Apps that write the registry or install a service cannot be made visible only inside shadow mode; GUI apps are unaffected by PATH isolation.
3. `persist\<app>` is a workspace-shared directory; if data already exists at install time you get a warning, and apps that need isolation should use in-project config or environment variables. Offline installs need `SCOOP_CACHE` or an internal bucket mirror, and version reproducibility depends on the bucket commit pin.

## Architecture

```
chiron-desktop.exe (single Wails v3 process)
├── WebView (go:embed'ed Vue frontend) + custom-painted menu bar
├── Local stack: PostgreSQL + Redis (spawned by Go, ports allocated dynamically)
└── HTTP gateway (in-process, also serves the SPA deep-link fallback)
    ├── Go agent loop → LLM (provider/key from Admin → Providers) → tool execution / approvals / checkpoints
    ├── Schema bootstrap: migrations/sql/*.sql (executed by Go)
    └── Removed Python engine paths return structured errors
```

## Docs

The documentation is currently written in Chinese; see [docs/](docs/) — start with [architecture.md](docs/architecture.md), [development.md](docs/development.md), and [configuration.md](docs/configuration.md). English translations are tracked in [docs/roadmap.md](docs/roadmap.md).

## Contributing

Issues and pull requests are welcome. Read [docs/contributing.md](docs/contributing.md) first; report security issues privately per [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE) © 2026 雅典娜
