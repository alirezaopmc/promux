# AGENTS.md

## Project Overview
Promux is a **zero-runtime-dependency** Go CLI tool and background daemon for managing multiple
Antigravity CLI (`agy`) OAuth profiles, Antigravity 2.0 Hub SSH profiles, and automatic quota-aware failover.

- Go: 1.26+
- Build: `make build` (or `CGO_ENABLED=0 go build -o bin/promux ./cmd/promux`)
- Dependencies: Go standard library + `github.com/creack/pty` (Unix PTY runner) + `github.com/spf13/cobra` (CLI parser) + `github.com/fatih/color` + `golang.org/x/term` / `golang.org/x/sys`

## Development Commands
| Task | Command |
|------|---------|
| Build binary | `make build` (or `CGO_ENABLED=0 go build -o bin/promux ./cmd/promux`) |
| Install (local) | `make install` (installs to `~/.local/bin/promux`) |
| Run all tests | `make test` (or `go test -v -race ./...`) |
| Run single test package | `go test -v -race ./pkg/quota/...` |
| Run single test | `go test -v -race ./pkg/quota/... -run TestQuotaClientUserQuotaEnrichment` |
| Type check & vet | `go vet ./...` |
| Format check | `gofmt -l .` |

## Architecture — Module Responsibilities
- `cmd/promux/` — Main binary entrypoint (`main.go`).
- `internal/fsutil/` — Shared atomic file writes/copies (`0700` dirs, `0600` files, `fsync`, temp cleanup).
- `internal/timeutil/` — Shared ISO-8601 / RFC3339 timestamp parsing.
- `pkg/auth/` — Token read/write/refresh/sync (native HTTP OAuth, headless CLI fallback, Hub token translation).
- `pkg/cmd/` — Cobra CLI command tree (`root.go`, `profile.go`, `quota.go`, `prime.go`, `hub.go`, `watch.go`, `run.go`, `tools.go`, `version.go`).
- `pkg/config/` — Configuration constants, paths, and environment variable resolution.
- `pkg/failover/` — Quota-aware / LRU profile rotation engine. Pure business logic.
- `pkg/hub/` — Antigravity 2.0 Hub SSH profile switching and `language_server` daemon lifecycle.
- `pkg/lock/` — Cross-platform advisory file lock (POSIX `flock` + Windows `LockFileEx`, context-aware).
- `pkg/models/` — Data structures (`AccountMeta`, `State`, `QuotaSummary`, `RotationResult`).
- `pkg/quota/` — Cloud Code Assist REST API client, quota calculation, caching, error formatting, and priming.
- `pkg/runner/` — Autonomous interactive PTY/pipe command execution with debounced, ANSI-stripped output scanning.
- `pkg/storage/` — Profile vault I/O with profile-name validation, transactional locking, and atomic file operations.
- `pkg/terminal/` — ANSI-aware table formatting, width calculation, ANSI stripping, and coloring.
- `pkg/watcher/` — Background log-tailing daemon engine with proactive token refresh and auto-priming.

## Constraints — Never Do
- **Never swallow errors silently.** Always log with error context or return wrapped errors.
- **Never write debug/info logs to `os.Stdout`.** Stdout is strictly for user data and JSON; logs/warnings go to `os.Stderr`.
- **Never perform non-atomic file writes on credentials, cache, or state.** Always use `internal/fsutil` atomic helpers (`0700` dirs, `0600` files).
- **Never bypass advisory file locking.** Always use `storage.StorageEngine` or `lock.WithLock` when reading/mutating vault or cache state.
- **Never embed OAuth client secrets in source.** Use `PROMUX_OAUTH_CLIENT_ID` / `PROMUX_OAUTH_CLIENT_SECRET` or `-ldflags`.

## Definition of Done
Before marking any task complete:
1. `go test -v -race ./...` passes (0 race conditions, 0 test failures)
2. `go vet ./...` → 0 errors
3. `gofmt -l .` → empty output
4. `make build` (or `go build ./cmd/promux`) compiles cleanly
5. New code has corresponding unit/integration tests
6. No unhandled errors or missing error returns
