# Promux Technical Specification

> **Package:** `github.com/alirezaopmc/promux`  
> **Version:** `1.2.1`  
> **Language:** Go `1.26+`  

## 1. Overview

Promux is a zero-runtime-dependency Go CLI and background daemon for managing multiple **Google Antigravity CLI (`agy`)** and **Antigravity 2.0 Hub SSH** OAuth profiles without modifying upstream binaries or disrupting workspace/conversation state.

## 2. Core Design Principles

1. **Zero-Intrusion Overlay**: Upstream binaries are never patched. Promux operates solely on credential files (`~/.gemini/antigravity-cli/antigravity-oauth-token` and `~/.gemini/jetski-standalone-oauth-token`) and tails `agy` logs.
2. **Strict Single-Active Model**: Enforces one `active` CLI profile and one `hub_active` Hub profile in `state.json`, while other vaulted profiles remain `standby`, `cooldown`, or `disabled`.
3. **Resilient Concurrency**: All vault and cache mutations run under OS-level advisory locks (`syscall.Flock` on POSIX, `LockFileEx` on Windows) and write via `internal/fsutil` (`0700` dirs, `0600` files, `fsync`, atomic `os.Rename`).
4. **Strict Input & State Safety**: Profile names are validated against traversal/control characters; corrupt or unreadable `state.json` returns an error instead of resetting state.

## 3. Tool Capabilities

| Tool | Status | Capabilities |
|---|---|---|
| `agy` | `active` | `vault`, `quota`, `prime`, `watch`, `run`, `refresh`, `hub` |
| `claude` | `planned` | _(none yet)_ |
| `codex` | `planned` | _(none yet)_ |
| `cursor` | `planned` | _(none yet)_ |

Invoking an unknown `-t` tool or an unimplemented capability on a planned tool returns exit code 1 with a descriptive error.

## 4. Storage Layout

```text
~/.promux/tools/agy/
├── accounts/<profile>/antigravity-oauth-token   (0600)
├── cache/quota.json                             (0600)
├── cache/quota.lock                             (0600)
├── state.json                                   (0600)
└── manager.lock                                 (0600)
```

## 5. Quota Display & JSON Contracts

- **Overview (`promux quota --all`)**: Renders `PROFILE`, `5H`, and `WK` columns with whole-number percentages (`100%`, `85%`) and compact countdowns (`2h15m`, `3d4h`), omitting `(-)` when no reset timer is present.
- **Detail (`promux quota [account]`)**: Renders 1-decimal percentages (`85.0%`) and `(resets in ...)` or `(-)`.
- **JSON (`--json`)**: Emits structured JSON to `stdout`; all warnings/diagnostics go to `stderr`.

## 6. Package Structure

- `cmd/promux/` — Binary entrypoint
- `internal/fsutil/` — Atomic file writes and copies (`0700`/`0600`)
- `internal/timeutil/` — Shared ISO-8601/RFC3339 timestamp parser
- `pkg/config/` — Paths, constants, and env overrides
- `pkg/models/` — Core data structures (`State`, `AccountMeta`, `QuotaSummary`, `RotationResult`)
- `pkg/lock/` — Cross-platform advisory file lock with context support
- `pkg/storage/` — Transactional profile vault
- `pkg/auth/` — Token parsing, native HTTP OAuth refresh, headless `agy` fallback, Hub sync
- `pkg/quota/` — Cloud Code Assist API client, cache, error formatting, weekly priming
- `pkg/failover/` — LRU standby selection and cooldown rotation
- `pkg/hub/` — Hub SSH switching and `language_server` daemon discovery/restart
- `pkg/runner/` — PTY/pipe wrapper with ANSI-stripped, debounced quota scanner
- `pkg/watcher/` — Log-tailing daemon with proactive refresh and auto-priming
- `pkg/terminal/` — ANSI-aware table renderer and ANSI stripper
- `pkg/cmd/` — Cobra CLI tree
