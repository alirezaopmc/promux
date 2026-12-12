# Promux Architecture & Operations Guide

## Filesystem Layout

Promux operates as a non-intrusive filesystem overlay without modifying upstream CLI binaries or intercepting network traffic:

```text
~/.promux/                                     # Override via PROMUX_HOME
└── tools/
    └── agy/
        ├── accounts/
        │   └── <profile>/
        │       └── antigravity-oauth-token    # Mode 0600 (dir 0700)
        ├── cache/
        │   ├── quota.json                     # Cached quota summaries (0600)
        │   └── quota.lock                     # Advisory cache lock (0600)
        ├── state.json                         # Active, HubActive, metadata (0600)
        └── manager.lock                       # Advisory vault lock (0600)

~/.gemini/antigravity-cli/                     # Override via PROMUX_GEMINI_HOME
├── antigravity-oauth-token                    # Live CLI token
├── cli.log                                    # Watched by `promux watch`
├── log/*.log                                  # Top-5 newest session logs watched
└── conversations/, brain/, ...                # Untouched session continuity

~/.gemini/                                     # Override via PROMUX_HUB_GEMINI_DIR
├── jetski-standalone-oauth-token              # Live Antigravity 2.0 Hub SSH token
└── antigravity/daemon/ls_*.json               # Hub language_server descriptors
```

All credential, state, cache, and lock writes use `0700` directories, `0600` files, `fsync`, temporary-file atomic `os.Rename`, and OS-level advisory file locking (`syscall.Flock` on POSIX, `LockFileEx` on Windows).

---

## Weekly Quota Priming

Google Antigravity CLI enforces a **5-hour rolling window** and a **weekly rolling window**. When an account's weekly period elapses, capacity returns to 100%, but Google's backend does not start the next 7-day countdown until the account sends a prompt turn.

`promux prime` (and `promux quota --prime` / `promux watch --auto-prime`) detects accounts with an expired weekly reset or 100% floating weekly quota and executes:

```bash
agy -p ping --disable-slash-commands
```

For inactive standby accounts, `PrimeAccount` acquires `manager.lock`, backs up the active live token, stages the target vault token, runs the minimal turn under a 20-second timeout, copies the renewed token back to the vault (and syncs to the Hub live token if that profile is `hub_active`), and atomically restores the original live token in a `defer` block.

---

## Antigravity 2.0 Hub SSH Integration

Antigravity Hub SSH stores its live OAuth token separately at `~/.gemini/jetski-standalone-oauth-token` (requiring a persistent `writer_id`) and runs `language_server` daemons discovered via `~/.gemini/antigravity/daemon/ls_*.json`.

- `promux hub save <name>` imports the Hub live token into the shared `agy` vault, strips `writer_id`, infers email from `id_token_email`, and marks `hub_active`.
- `promux hub refresh <name>` / `promux hub refresh --all` force-renews saved profiles' OAuth tokens. The Hub active profile's renewed token is written back to the Hub live file with `writer_id` preserved. A revoked refresh token (`invalid_grant`) is recorded as `refresh_revoked_at` on the profile; a successful refresh clears it.
- `promux hub status` lists every saved profile with its access-token expiry, the Hub active marker, and a re-login flag for profiles with a revoked refresh token.
- The watcher (`promux watch`) renews every saved profile whose access token has expired, so standby profiles stay fresh as well as the Hub active one.
- `promux hub switch <name>` / `promux hub next` refreshes expired tokens, preserves `writer_id`, updates `hub_active`, and gracefully restarts Hub `language_server` processes (using a detached helper if invoked inside a target process tree).
- `promux switch <name> --hub` and `promux next --hub` update both CLI and Hub profiles together.

---

## Systemd User Service (`promux watch`)

Create `~/.config/systemd/user/promux.service`:

```ini
[Unit]
Description=Promux Antigravity Quota Failover Daemon
After=network.target

[Service]
Type=simple
ExecStart=%h/.local/bin/promux watch --auto-prime
Restart=always
RestartSec=5
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=default.target
```

Enable and monitor:

```bash
systemctl --user daemon-reload
systemctl --user enable --now promux.service
systemctl --user status promux.service
```
