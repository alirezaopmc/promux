# Promux

[![CI](https://github.com/alirezaopmc/promux/actions/workflows/ci.yml/badge.svg)](https://github.com/alirezaopmc/promux/actions/workflows/ci.yml)
[![CodeQL](https://github.com/alirezaopmc/promux/actions/workflows/codeql.yml/badge.svg)](https://github.com/alirezaopmc/promux/actions/workflows/codeql.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/alirezaopmc/promux.svg)](https://pkg.go.dev/github.com/alirezaopmc/promux)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Standalone Go CLI profile multiplexer, quota inspector, and autonomous failover daemon for **Google Antigravity CLI (`agy`)** and **Antigravity 2.0 Hub SSH**.

Compiles to a single static binary (~9.2 MiB, zero external runtime dependencies) that manages multiple OAuth accounts under OS-level advisory file locks (`flock` / `LockFileEx`) while leaving upstream session histories and workspaces untouched.

## Features

- **Profile Vault (`save`, `list`, `switch`, `next`, `whoami`, `remove`)**: Atomic credential hot-swapping with `0600` file / `0700` directory permissions and LRU cooldown rotation.
- **Quota Inspection (`quota`)**: Concurrent 5-hour and weekly quota summaries from Cloud Code Assist with TTL caching and `--json` output.
- **Weekly Quota Priming (`prime`)**: Detects floating/reset weekly windows and runs `agy -p ping --disable-slash-commands` under lock to pin the next 7-day countdown.
- **Autonomous PTY Runner (`run`)**: Runs commands inside a PTY/pipe wrapper, detects ANSI-colored quota errors in real time, rotates to a standby profile, and injects `continue`.
- **Background Watcher (`watch`)**: Tails `cli.log` and recent session logs for reactive failover, proactively refreshes expiring tokens, and optionally auto-primes (`--auto-prime`).
- **Hub SSH Sync (`hub`)**: Dedicated Hub token translation (`writer_id` preservation) and `language_server` daemon restarts (`promux hub` or `--hub` on `switch`/`next`).

> **Tool Support:** Currently `agy` is active; `claude`, `codex`, and `cursor` are listed as `planned` in `promux tools`.

## Installation

### Go Install (Go 1.26+)

```bash
go install github.com/alirezaopmc/promux/cmd/promux@latest
```

### Build from Source

```bash
git clone https://github.com/alirezaopmc/promux.git
cd promux
make build    # outputs bin/promux
make install  # installs to ~/.local/bin/promux
```

Prebuilt binaries for Linux, macOS, and Windows are published on [Releases](https://github.com/alirezaopmc/promux/releases).

## Quick Start

```bash
# Save two Antigravity accounts after logging in with `agy`
promux save main --email dev1@example.com
promux save backup --email dev2@example.com

# List profiles and check quotas across all accounts
promux list
promux quota --all

# Run agy with automatic quota failover & continue injection
promux run agy

# Or run the background log watcher with weekly auto-priming
promux watch --auto-prime

# Switch both CLI and Antigravity Hub SSH profiles together
promux switch backup --hub
```

## Command Reference

| Command | Description |
|---|---|
| `promux save <name>` | Save live `agy` credentials to the vault (`--email`, `--project`, `--plan`) |
| `promux list` | List vaulted profiles, status, and `[hub]` marker |
| `promux switch <name>` | Switch active CLI profile (add `--hub`, `--no-restart` for Hub) |
| `promux next` | Rotate LRU standby profile and apply cooldown (`--reason`, `--cooldown`, `--hub`, `--no-restart`) |
| `promux quota [account]` | Inspect 5h/weekly quota (`--all`, `--refresh`, `--prime`, `--account`) |
| `promux prime [account]` | Prime floating/reset weekly quota (`--dry-run`, `--force`) |
| `promux refresh [account]` | Renew OAuth tokens (`--force`, `--json`) |
| `promux run <cmd> [args...]` | Execute command in PTY with auto-failover (`--no-auto-continue`) |
| `promux watch` | Tail logs for quota walls & refresh active tokens (`--auto-prime`) |
| `promux hub <subcommand>` | Hub SSH operations: `save`, `switch`, `next`, `whoami`, `status`, `restart` |
| `promux tools` | Show registered CLI tools and implementation status |
| `promux version` / `--version` | Print CLI version |

Global flags: `--json`, `-v` / `--verbose`, `-t` / `--tool`, `--no-color` (respects `NO_COLOR`).

## OAuth Token Refresh Configuration

Promux does not embed OAuth client secrets in source code. Token renewal works via two tiers:
1. **Tier 1 (Native HTTP):** Set `PROMUX_OAUTH_CLIENT_ID` and `PROMUX_OAUTH_CLIENT_SECRET` (or inject `pkg/config.DefaultOAuthClientID` / `DefaultOAuthClientSecret` via `-ldflags` at build time).
2. **Tier 2 (Headless Fallback):** When Tier 1 credentials are unset or fail (unless `invalid_grant`), Promux falls back to `agy models` under file lock.

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `PROMUX_HOME` | `~/.promux` | Vault root directory (`tools/agy/...`) |
| `PROMUX_GEMINI_HOME` | `~/.gemini/antigravity-cli` | Live `agy` token and log directory |
| `PROMUX_HUB_GEMINI_DIR` | `~/.gemini` | Antigravity Hub root directory |
| `PROMUX_HUB_TOKEN_FILE` | `~/.gemini/jetski-standalone-oauth-token` | Override Hub live token path |
| `PROMUX_HUB_DAEMON_DIR` | `~/.gemini/antigravity/daemon` | Override Hub daemon descriptor directory |
| `PROMUX_CODE_ASSIST_URL` | Auto-detected from `cli.log` | Override Cloud Code Assist endpoint |
| `PROMUX_QUOTA_CACHE_TTL` | `300` | Quota cache TTL in seconds (`0` disables) |
| `PROMUX_HTTP_TIMEOUT` | `5` | HTTP timeout in seconds |
| `PROMUX_OAUTH_CLIENT_ID` | _(unset)_ | OAuth client ID for native token refresh |
| `PROMUX_OAUTH_CLIENT_SECRET` | _(unset)_ | OAuth client secret for native token refresh |
| `PROMUX_OAUTH_TOKEN_URL` | `https://oauth2.googleapis.com/token` | Override OAuth token endpoint |
| `NO_COLOR` | _(unset)_ | Disable ANSI colors |

See [docs/architecture.md](docs/architecture.md) for filesystem layout, priming internals, Hub SSH integration, and systemd setup.

## Development & Verification

```bash
go test -v -race ./...
go vet ./...
gofmt -l .
```

See [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), and [LICENSE](LICENSE).
